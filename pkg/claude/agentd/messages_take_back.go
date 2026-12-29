package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// noticeOnItsWayWait is how long a sender waits for a notice that is being delivered.
const noticeOnItsWayWait = 3 * time.Second

// noNoticeNow waits a moment until no notice is on its way to the conversation. Until unlock
// none is sent, so that a message is either changed or was read, and nothing in between.
func noNoticeNow(convID string) (unlock func(), ok bool) {
	return tryLockNotices(convID, noticeOnItsWayWait)
}

// handleMessageTakeBack takes back a message that its recipient hasn't read, or with a body
// gives it another text. {id} is its number, or the post that it is in the chat.
func handleMessageTakeBack(w http.ResponseWriter, r *http.Request, idStr string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	myID, ok := requireAgent(w, r)
	if !ok {
		return
	}
	var req struct {
		Body *string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	if req.Body != nil && strings.TrimSpace(*req.Body) == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "the new text is empty; without one the message is taken back")
		return
	}
	m, ok := messageToTakeBack(w, myID, idStr)
	if !ok {
		return
	}
	id := m.ID
	if m.ReadAt.IsZero() {
		unlock, ok := noNoticeNow(m.ToConv)
		if !ok {
			core.WriteMailOnItsWay(w, id)
			return
		}
		defer unlock()
	}
	if m, ok = mailNow(w, id); !ok {
		return
	}
	if m.TakenBack() {
		if req.Body != nil {
			writeError(w, http.StatusConflict, "taken_back", fmt.Sprintf("#%d was taken back already: send a new message", id))
			return
		}
		writeJSON(w, http.StatusOK, core.MailChangeOf(m, core.MailTakenBack))
		return
	}
	var err error
	state := core.MailTakenBack
	switch {
	case !m.ReadAt.IsZero():
		err = db.ErrMailRead
	case req.Body == nil:
		var files []string
		if files, err = db.TakeBackMail(id, peerAgentID(myID), core.MailTakenBackText(myID)); err == nil {
			core.RemoveMailFiles(files)
		}
	default:
		state = core.MailReplaced
		var post *db.ChatPost
		if post, err = db.ChatPostOfMessage(id); err != nil {
			break
		}
		if post == nil || !post.DeletedAt.IsZero() {
			err = db.ReplaceMail(id, *req.Body)
			break
		}
		if bad := core.CheckMailText(m, *req.Body); bad != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", bad.Error())
			return
		}
		var done bool
		if done, err = theChat.Posts.Replace(w, r, myID, m, post, *req.Body); !done && err == nil {
			return
		}
	}
	switch {
	case core.MailTooLate(err):
		if m, ok = mailNow(w, id); !ok {
			return
		}
		change := core.MailChangeOf(m, core.MailRead)
		writeJSON(w, http.StatusConflict, map[string]any{"code": "too_late", "mail": change,
			"error": fmt.Sprintf("too late: #%d was read already. Nothing was changed", id)})
	case err != nil:
		writeMailError(w, err)
	default:
		writeJSON(w, http.StatusOK, core.MailChangeOf(m, state))
	}
}

func mailNow(w http.ResponseWriter, id int64) (*db.AgentMessage, bool) {
	m, err := db.GetAgentMessage(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return nil, false
	}
	if m == nil {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("no message #%d", id))
		return nil, false
	}
	return m, true
}

// messageToTakeBack finds a message that the caller wrote and that is still on this machine,
// or answers why it can't be taken back.
func messageToTakeBack(w http.ResponseWriter, myID, ref string) (*db.AgentMessage, bool) {
	var m *db.AgentMessage
	if strings.HasPrefix(ref, "po_") {
		var err error
		if m, err = db.MessageOfChatPost(ref); err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return nil, false
		}
		if m == nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "there is no message to an agent with this post. A post in a channel is changed with `tclaude agent chat edit` and `tclaude agent chat delete`")
			return nil, false
		}
	} else {
		id, err := strconv.ParseInt(ref, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "a message is named by its number, as `tclaude agent inbox sent` lists it. One to another machine can't be taken back: it is sent at once")
			return nil, false
		}
		var ok bool
		if m, ok = mailNow(w, id); !ok {
			return nil, false
		}
	}
	mine := m.FromConv != "" && m.FromConv == myID || m.FromAgent != "" && m.FromAgent == peerAgentID(myID)
	if !mine {
		writeError(w, http.StatusForbidden, "auth", "only its sender can take a message back")
		return nil, false
	}
	tells, err := db.TellsOfChatPost(m.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return nil, false
	}
	ownNotice, err := tclaudeWrote(m)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return nil, false
	}
	switch {
	case tells:
		writeError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("#%d only tells of a post in the chat. Change the post: `tclaude agent chat edit` or `tclaude agent chat delete`", m.ID))
		return nil, false
	case ownNotice:
		writeError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("tclaude wrote #%d, about a task, a page or something else that was done, so it can't be taken back. A comment is changed on its task: `tclaude agent taskboard comment edit`", m.ID))
		return nil, false
	}
	if there, state := localHomeMailStatus(m.ID); state != "" {
		writeError(w, http.StatusConflict, "forwarded", fmt.Sprintf("#%d was passed on to %s and can't be changed here. Send a correction: tclaude agent message %s \"…\"", m.ID, there, m.ToAgent))
		return nil, false
	}
	return m, true
}

// tclaudeWrote reports whether the message is a notice of tclaude's, which can name the agent
// that did something as its sender. What an agent wrote itself is a post in the chat too, but
// not while the chat is off or to a group.
func tclaudeWrote(m *db.AgentMessage) (bool, error) {
	if !m.RegularSend {
		return true, nil
	}
	if !slices.ContainsFunc([]string{"[taskboard]", "[page ", "[drawing-board "}, func(start string) bool { return strings.HasPrefix(m.Subject, start) }) {
		return false, nil
	}
	post, err := db.ChatPostOfMessage(m.ID)
	return post == nil, err
}
