package chat

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// What linked machines tell the operator of: in Waiting for you, in the number on the Chat tab and
// as a push. As for an agent (chat_notices_there.go), the posts stay there and are read when they
// are shown.

const (
	// chatWaitingTherePage is how many are given at once.
	chatWaitingTherePage = 50
	// chatWaitingThereReads is how many posts one request reads at each machine, which lets this
	// one read 120 a minute in all.
	chatWaitingThereReads = 20
	// chatWaitingThereBody is how much of a post the list has, in characters.
	chatWaitingThereBody = 4000
	// chatReadPostsMost is how many posts can be marked as shown at once.
	chatReadPostsMost = 500
)

// chatWaitingThereJSON is a post on another machine that is for the operator.
type chatWaitingThereJSON struct {
	// Why is "asked", "named" or "thread", an answer in a thread that they wrote in.
	Why string `json:"why"`
	// Confirm: it proposes the thread as done, and the operator confirms.
	Confirm bool   `json:"confirm,omitempty"`
	Machine string `json:"machine"`
	// Instance is its id, which stays when it is called something else.
	Instance string `json:"instance"`
	Group    string `json:"group,omitempty"`
	// ChannelID, Thread and Post are with the machine. Channel is the address, for showing.
	ChannelID string `json:"channel_id"`
	Channel   string `json:"channel"`
	Thread    string `json:"thread"`
	Post      string `json:"post"`
	// Link is the page's address of the thread.
	Link      string `json:"link"`
	CreatedAt string `json:"created_at"`
	// Muted: the operator muted the thread, the channel or the machine.
	Muted bool `json:"muted"`
	// MutedUntil is when that is over, when it ends by itself.
	MutedUntil string `json:"muted_until,omitempty"`
	// AuthorName and Body are there when the post was read within the last minute.
	AuthorName string `json:"author_name,omitempty"`
	Body       string `json:"body,omitempty"`
	LeftOut    int    `json:"left_out,omitempty"`
	// Problem and Code say why it could not be read.
	Problem string `json:"problem,omitempty"`
	Code    string `json:"code,omitempty"`
}

// chatOperatorTexts are the posts that were read for the operator, by the notice's id.
var chatOperatorTexts = struct {
	sync.Mutex
	texts map[int64]*core.ChatThereText
}{texts: map[int64]*core.ChatThereText{}}

// chatNoticesForOperator are the notices whose post the operator may read now, questions first and
// then the newest first. It asks no other machine.
func chatNoticesForOperator() ([]db.ChatNoticeThere, error) {
	if !core.ChatMachinesOn() {
		return nil, nil
	}
	all, err := db.ChatNoticesForOperator()
	if err != nil {
		return nil, err
	}
	reads := map[[2]string]bool{}
	for _, n := range all {
		key := [2]string{n.Peer, n.Group}
		if _, known := reads[key]; !known {
			if reads[key], err = chatNoticeReadable(n, ""); err != nil {
				return nil, err
			}
		}
	}
	return slices.DeleteFunc(all, func(n db.ChatNoticeThere) bool { return !reads[[2]string{n.Peer, n.Group}] }), nil
}

// chatOperatorNotice is a notice with what was read of its post within the last minute.
func chatOperatorNotice(n db.ChatNoticeThere) *chatThereNotice {
	out := &chatThereNotice{ChatNoticeThere: n, ref: n.Peer, text: &core.ChatThereText{}}
	if peer, err := db.GetFederationPeer(n.Peer); err == nil && peer != nil {
		out.ref = core.ChatMachineRef(peer)
	}
	chatOperatorTexts.Lock()
	defer chatOperatorTexts.Unlock()
	if text := chatOperatorTexts.texts[n.ID]; text != nil && core.NoticeNow().Sub(text.At) < chatThereFresh {
		out.text = text
	}
	return out
}

// known: the machine gave the post.
func (n *chatThereNotice) known() bool { return n.text.Address != "" }

func (n *chatThereNotice) link() string {
	return "/chat/elsewhere/" + url.PathEscape(n.Thread+"~"+n.Channel+"@"+n.ref)
}

func (n *chatThereNotice) waiting() chatWaitingThereJSON {
	out := chatWaitingThereJSON{Why: n.Why, Confirm: n.Confirm, Machine: n.ref, Instance: n.Peer, ChannelID: n.Channel + "@" + n.ref, Channel: n.address(), Thread: n.thread(), Post: n.Post + "@" + n.ref,
		Link: n.link(), CreatedAt: core.Rfc3339(n.CreatedAt)}
	switch {
	case n.known():
		out.Group, out.AuthorName, out.Body, out.LeftOut = n.text.Group, n.author(), n.text.Begin, n.text.LeftOut
	case n.text.Silent:
		out.Problem, out.Code = n.ref+" doesn't answer", "peer_unreachable"
	case n.text.Refused:
		out.Problem, out.Code = cmp.Or(n.text.Problem, n.ref+" doesn't give the post"), cmp.Or(n.text.Code, "not_found")
	}
	return out
}

// readChatNoticesForOperator reads the posts that were not asked for within the last minute, or
// whose machine was silent then, side by side for the machines and at most chatWaitingThereReads of each. A machine that is silent is not
// asked for the rest. What needs nothing of the operator any more is dropped.
func readChatNoticesForOperator(caller context.Context, notices []db.ChatNoticeThere) {
	ctx, cancel := context.WithTimeout(caller, chatNoticeReadWait)
	defer cancel()
	byPeer := map[string][]db.ChatNoticeThere{}
	for _, n := range notices {
		text := chatOperatorNotice(n).text
		if len(byPeer[n.Peer]) < chatWaitingThereReads && (text.At.IsZero() || text.Silent) {
			byPeer[n.Peer] = append(byPeer[n.Peer], n)
		}
	}
	var wg sync.WaitGroup
	for _, mine := range byPeer {
		wg.Go(func() {
			silent := false
			for _, n := range mine {
				text := &core.ChatThereText{Silent: true}
				if !silent {
					var gone bool
					var err error
					if text, gone, err = readChatNoticeThere(ctx, n); err != nil {
						slog.Warn("chat: a post on another machine could not be read for the operator", "machine", n.Peer, "error", err)
						continue
					} else if gone {
						continue
					}
					silent = text.Silent
				}
				if text.Ended || text.Deleted {
					if _, err := db.DropOperatorChatNotices(n.Peer, []string{n.Post}, true); err != nil {
						slog.Warn("chat: a notice for the operator could not be dropped", "error", err)
					}
					continue
				}
				if caller.Err() != nil {
					return // whoever asked is gone, and the machine may be fine
				}
				if body := []rune(text.Begin); len(body) > chatWaitingThereBody {
					text.Begin = string(body[:chatWaitingThereBody])
					text.LeftOut += len(body) - chatWaitingThereBody
				}
				text.Body, text.At = "", core.NoticeNow()
				chatOperatorTexts.Lock()
				chatOperatorTexts.texts[n.ID] = text
				chatOperatorTexts.Unlock()
			}
		})
	}
	wg.Wait()
	if len(byPeer) > 0 {
		// Also when nobody asks for the list again.
		core.NoticeAfter(chatThereFresh, func() { forgetChatOperatorTextsBut(func(int64) bool { return true }) })
	}
}

// forgetChatOperatorTexts drops those whose notice is not among those that the operator can read
// now, and what is old.
func forgetChatOperatorTexts(notices []db.ChatNoticeThere) {
	forgetChatOperatorTextsBut(func(id int64) bool {
		return slices.ContainsFunc(notices, func(n db.ChatNoticeThere) bool { return n.ID == id })
	})
}

func forgetChatOperatorTextsBut(keep func(id int64) bool) {
	chatOperatorTexts.Lock()
	defer chatOperatorTexts.Unlock()
	for id, text := range chatOperatorTexts.texts {
		if core.NoticeNow().Sub(text.At) >= chatThereFresh || !keep(id) {
			delete(chatOperatorTexts.texts, id)
		}
	}
}

// chatWaitingAfter is the place of a notice in the list: questions are 0, the rest 1.
func chatWaitingAfter(n db.ChatNoticeThere) (kind, id int64) {
	if n.Why == db.ChatWakeAsked {
		return 0, n.ID
	}
	return 1, n.ID
}

// addChatWaitingThere puts the posts on other machines that are for the operator into the answer,
// ?there_after= the ones behind a place that an earlier answer gave. With read, those that are
// given are read there first.
func addChatWaitingThere(r *http.Request, answer map[string]any, read bool) error {
	page := func() (out []db.ChatNoticeThere, more int, err error) {
		all, err := chatNoticesForOperator()
		if err != nil {
			return nil, 0, err
		}
		forgetChatOperatorTexts(all)
		if after := r.URL.Query().Get("there_after"); after != "" {
			var kind, id int64
			if n, err := fmt.Sscanf(after, "%d.%d", &kind, &id); n != 2 || err != nil {
				return nil, 0, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "there_after is what an answer gave as there_next"}
			}
			all = slices.DeleteFunc(all, func(n db.ChatNoticeThere) bool {
				k, i := chatWaitingAfter(n)
				return k < kind || k == kind && i >= id
			})
		}
		most := min(len(all), chatWaitingTherePage)
		return all[:most], len(all) - most, nil
	}
	notices, more, err := page()
	if err != nil {
		return err
	}
	if read && len(notices) > 0 {
		readChatNoticesForOperator(r.Context(), notices)
		// Some may be over by what their machine said.
		if notices, more, err = page(); err != nil {
			return err
		}
	}
	out := make([]chatWaitingThereJSON, 0, len(notices))
	mutes, err := readChatMutesThere()
	if err != nil {
		return err
	}
	for _, n := range notices {
		one := chatOperatorNotice(n).waiting()
		one.Muted, one.MutedUntil = mutes.covers(n), core.Rfc3339(mutes.until(n))
		out = append(out, one)
	}
	answer["there"], answer["there_more"] = out, more
	if more > 0 {
		kind, id := chatWaitingAfter(notices[len(notices)-1])
		answer["there_next"] = fmt.Sprintf("%d.%d", kind, id)
	}
	return nil
}

// addThere counts them in what is new for the operator, of what is muted the questions alone, and
// of what is muted until a time nothing. No machine is asked.
func (c *chatNewsJSON) addThere() {
	notices, err := chatNoticesForOperator()
	if err != nil {
		slog.Debug("snapshot: counting what waits on other machines failed", "error", err)
		return
	}
	// The snapshot is asked for all the time, so that a text goes as soon as a link is closed.
	forgetChatOperatorTexts(notices)
	mutes, err := readChatMutesThere()
	if err != nil {
		slog.Debug("snapshot: reading what is muted on other machines failed", "error", err)
		return
	}
	refs := map[string]string{}
	for _, n := range notices {
		if n.Why != db.ChatWakeAsked && mutes.covers(n) || !mutes.until(n).IsZero() {
			continue
		}
		if refs[n.Peer] == "" {
			refs[n.Peer] = chatOperatorNotice(n).ref
		}
		if c.There == nil {
			c.There = map[string]int{}
		}
		c.There[n.Channel+"@"+refs[n.Peer]]++
		c.ForYou++
	}
}

// dropChatPostsThere takes the notices about these posts away from the operator, of questions only
// with asked. For a refusal it has written the answer.
func dropChatPostsThere(w http.ResponseWriter, by chatseam.Caller, posts []string, asked bool) (dropped int, ok bool) {
	if !by.Operator() {
		core.WriteError(w, http.StatusForbidden, "auth", "only the operator has such a list; an agent has its mailbox")
		return 0, false
	}
	if len(posts) > chatReadPostsMost {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("send %d posts at most", chatReadPostsMost))
		return 0, false
	}
	byPeer := map[string][]string{}
	for _, ref := range posts {
		there, err := chatIsThere(by, ref)
		if err != nil {
			writeChatError(w, err)
			return 0, false
		}
		if there == nil || !db.IsChatPostID(there.thing) {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", proto.StripControls(ref)+" is no post on another machine")
			return 0, false
		}
		byPeer[there.peer.InstanceID] = append(byPeer[there.peer.InstanceID], there.thing)
	}
	for peer, ids := range byPeer {
		n, err := db.DropOperatorChatNotices(peer, ids, asked)
		if err != nil {
			writeChatError(w, err)
			return 0, false
		}
		dropped += n
	}
	return dropped, true
}

// handleChatWaitingDrop takes a post on another machine out of the operator's list. The other
// machine is not told: a question stays open there.
func handleChatWaitingDrop(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		Post string `json:"post"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if n, ok := dropChatPostsThere(w, by, []string{body.Post}, true); ok {
		core.WriteJSON(w, http.StatusOK, map[string]any{"changed": n > 0})
	}
}

// pushChatNoticesThere sends the pushes for posts on other machines that the operator did not see
// by now. They are read first, for who wrote them and whether they still need something.
func pushChatNoticesThere(due []db.ChatNoticeThere) {
	mine := func() []db.ChatNoticeThere {
		all, err := chatNoticesForOperator()
		if err != nil {
			slog.Warn("push: posts on other machines", "err", err)
		}
		mutes, err := readChatMutesThere()
		if err != nil {
			slog.Warn("push: what is muted on other machines", "err", err)
			return nil
		}
		forgetChatOperatorTexts(all)
		return slices.DeleteFunc(all, func(n db.ChatNoticeThere) bool {
			return mutes.covers(n) || !slices.ContainsFunc(due, func(d db.ChatNoticeThere) bool { return d.Peer == n.Peer && d.Post == n.Post })
		})
	}
	readChatNoticesForOperator(context.Background(), mine())
	for _, one := range mine() {
		n := chatOperatorNotice(one)
		what := " answered in your thread"
		switch {
		case n.Confirm:
			what = " thinks a thread is done: you confirm"
		case n.Why == db.ChatWakeAsked:
			what = " asks you"
		case n.Why == db.ChatWakeNamed:
			what = " named you"
		}
		// By machine: which channel it is, and how many there are, is only what that one says.
		notify.SendChatPost("there@"+n.Peer, n.author()+what, n.address(), n.link())
	}
}
