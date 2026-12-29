package chat

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// What was muted until a time and is back (db/chat_mutes_over.go): one message for all of it, at the
// top of Waiting for you, until the operator has seen it, and one push.

// chatBackMost is how many the message shows.
const chatBackMost = 8

type chatBackJSON struct {
	ID int64 `json:"id"`
	// One of Thread, Group and Machine, or the channel ChannelID alone.
	Thread    string `json:"thread,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	Group     string `json:"group,omitempty"`
	Machine   string `json:"machine,omitempty"`
	// Channel is its address.
	Channel string `json:"channel,omitempty"`
	// Name is what the thread is called, and First its first post.
	Name  string        `json:"name,omitempty"`
	First *chatPostJSON `json:"first,omitempty"`
	// New is how much came that the operator has not read, left out when that is not known: what
	// is on another machine is counted there. Questions wait for them.
	New       *int   `json:"new,omitempty"`
	Questions int    `json:"questions,omitempty"`
	Ended     string `json:"ended"`
}

func chatBackView(by chatseam.Caller, m db.ChatMuteOver, there chatBackThere) (out chatBackJSON, err error) {
	out = chatBackJSON{ID: m.ID, Ended: core.Rfc3339(m.Ended)}
	if m.There.Peer != "" {
		ref, questions, err := there.of(m.There)
		if err != nil {
			return out, err
		}
		out.Questions = questions
		if m.There.Channel == "" {
			out.Machine = ref
			return out, nil
		}
		out.ChannelID, out.Channel = m.There.Channel+"@"+ref, m.There.Address+"@"+ref
		if m.There.Thread != "" {
			out.Thread = m.There.Thread + "@" + ref
		}
		return out, nil
	}
	posts, questions, err := m.CameWhileMuted()
	if err != nil {
		return out, err
	}
	out.New, out.Questions, out.Group = &posts, questions, m.Mute.GroupName
	if m.Mute.GroupID != 0 {
		return out, nil
	}
	c, err := db.GetChatChannel(m.Mute.ChannelID)
	if err != nil {
		return out, err
	}
	out.ChannelID, out.Channel, out.Thread, out.Group = c.ID, chatChannelView(c, by).Address, m.Mute.RootID, ""
	if m.Mute.RootID == "" {
		return out, nil
	}
	p, err := db.GetChatPost(m.Mute.RootID)
	if err != nil {
		return out, err
	}
	views, err := chatPostViews(by, []*db.ChatPost{p})
	if err != nil {
		return out, err
	}
	first := chatShort(by, views[0], chatThreadListLast)
	out.First = &first
	if first.State != nil {
		out.Name = first.State.Name
	}
	return out, nil
}

// chatBackThere knows what linked machines told the operator of, and asks none.
type chatBackThere struct{ notices []db.ChatNoticeThere }

func readChatBackThere() (chatBackThere, error) {
	notices, err := chatNoticesForOperator()
	return chatBackThere{notices: notices}, err
}

func (b chatBackThere) of(m db.ChatMuteThere) (ref string, questions int, err error) {
	peer, err := db.GetFederationPeer(m.Peer)
	if err != nil {
		return "", 0, err
	}
	if ref = m.Peer; peer != nil {
		ref = core.ChatMachineRef(peer)
	}
	for _, n := range b.notices {
		if n.Why == db.ChatWakeAsked && m.Covers(n.Peer, n.Channel, n.Thread) {
			questions++
		}
	}
	return ref, questions, nil
}

// chatCameMutedThere: n came while something there was muted that is back now, so that the message
// has it.
func chatCameMutedThere(n db.ChatNoticeThere, came time.Time) bool {
	over, _, err := db.ListChatMutesOver(-1)
	if err != nil {
		slog.Warn("push: what was muted and is back", "err", err)
	}
	return slices.ContainsFunc(over, func(m db.ChatMuteOver) bool {
		return m.There.Peer != "" && m.Ended.After(came) && m.There.Covers(n.Peer, n.Channel, n.Thread)
	})
}

// addChatBack puts the message into what waits for the operator.
func addChatBack(by chatseam.Caller, answer map[string]any) error {
	over, total, err := db.ListChatMutesOver(chatBackMost)
	if err != nil {
		return err
	}
	rows := []chatBackJSON{}
	var last int64
	if total > 0 {
		there, err := readChatBackThere()
		if err != nil {
			return err
		}
		for _, m := range over {
			row, err := chatBackView(by, m, there)
			if err != nil {
				return err
			}
			rows, last = append(rows, row), max(last, m.ID)
		}
	}
	answer["back"], answer["back_more"], answer["back_last"] = rows, total-len(rows), last
	return nil
}

// handleChatBackSeen takes one off the message, or with all everything that it had: up_to is what
// it gave as back_last, so that what comes back meanwhile stays.
func handleChatBackSeen(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		ID   int64 `json:"id"`
		UpTo int64 `json:"up_to"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if !by.Operator() {
		core.WriteError(w, http.StatusForbidden, "auth", "only the operator mutes")
		return
	}
	if (body.ID > 0) == (body.UpTo > 0) {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send id or up_to")
		return
	}
	changed, err := db.DropChatMutesOver(max(body.ID, body.UpTo), body.UpTo > 0)
	if err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"changed": changed})
}

// chatIsBack: there is such a message.
func chatIsBack() bool {
	_, total, err := db.ListChatMutesOver(1)
	if err != nil {
		slog.Debug("snapshot: what was muted and is back could not be read", "error", err)
	}
	return total > 0
}

// tellChatBack makes the one push for what is back since the last time. It names no thread and
// gives no text, as the other pushes of the chat.
func tellChatBack() {
	if cfg, err := config.Load(); err != nil || !cfg.ChatEnabled() {
		return
	}
	over, err := db.TakeChatMutesOver()
	if err == nil && len(over) > 0 {
		err = pushChatBack(over)
	}
	if err != nil {
		slog.Warn("push: what was muted and is back", "err", err)
	}
}

func pushChatBack(over []db.ChatMuteOver) error {
	there, err := readChatBackThere()
	if err != nil {
		return err
	}
	threads, posts, questions, known, places := 0, 0, 0, true, map[string]bool{}
	for _, m := range over {
		row, err := chatBackView(chatseam.TheOperator(), m, there)
		if err != nil {
			return err
		}
		if row.Thread != "" {
			threads++
		}
		if known = known && row.New != nil; row.New != nil {
			posts += *row.New
		}
		questions += row.Questions
		switch {
		case row.Channel != "":
			places[strings.Replace(row.Channel, "ch:", "# ", 1)] = true
		default:
			places[row.Group+row.Machine] = true
		}
	}
	what := "What you muted is back"
	switch {
	case len(over) == 1 && threads == 1:
		what = "A thread that you muted is back"
	case len(over) == threads:
		what = fmt.Sprintf("%d threads that you muted are back", threads)
	case len(over) > 1:
		what = fmt.Sprintf("%d things that you muted are back", len(over))
	}
	var says []string
	if len(places) == 1 {
		for place := range places {
			says = append(says, place)
		}
	}
	if posts > 0 {
		says = append(says, fmt.Sprintf("%d new", posts))
	} else if known && questions == 0 {
		says = append(says, "nothing new")
	}
	if questions == 1 {
		says = append(says, "1 question to you")
	} else if questions > 1 {
		says = append(says, fmt.Sprintf("%d questions to you", questions))
	}
	// Not one push with those that came back a little earlier.
	notify.SendChatPost(fmt.Sprintf("back:%d", over[len(over)-1].ID), what, strings.Join(says, " · "), "/chat/waiting")
	return nil
}
