package chat

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/emoji"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Reactions to posts (docs/chat-reference.md). Whoever can post there can react, for themselves only.

type chatReactionJSON struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
	// Who are all of them, the first one first, as they were called then.
	Who []chatParticipant `json:"who"`
}

func chatReactionViews(list []db.ChatReaction) []chatReactionJSON {
	var out []chatReactionJSON
	for _, r := range list {
		out = append(out, chatReactionJSON{Emoji: r.Emoji, Count: len(r.Who), Who: chatMentionViews(r.Who)})
	}
	return out
}

func handleChatEmojis(w http.ResponseWriter, _ *http.Request, _ chatseam.Caller) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(emoji.JSON)
}

func handleChatReactionAdd(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		// Post is its id, or the number of a message that told the caller of it.
		Post string `json:"post"`
		// Emoji is one, or its name.
		Emoji string `json:"emoji"`
	}
	if readChatBody(w, r, &body) && !chatReactThere(w, r, by, body.Post, body.Emoji, true) {
		setChatReaction(w, r, by, body.Post, body.Emoji, true)
	}
}

func handleChatReactionRemove(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	post, name := r.URL.Query().Get("post"), r.URL.Query().Get("emoji")
	if !chatReactThere(w, r, by, post, name, false) {
		setChatReaction(w, r, by, post, name, false)
	}
}

// chatPostRefThere is ref, or the post on another machine when ref is the number of the message that
// told the caller of it.
func chatPostRefThere(by chatseam.Caller, ref string) string {
	n, err := strconv.ParseInt(strings.TrimPrefix(ref, "#"), 10, 64)
	if err != nil || !by.Agent() {
		return ref
	}
	m, err := db.GetAgentMessage(n)
	if err != nil || m == nil || !need.Mail.IsRecipient(by.Conv, m) {
		return ref
	}
	if told := chatThereNoticeOf(m); told != nil {
		return told.Post + "@" + told.ref
	}
	return ref
}

// chatReactThere sends a reaction to a post on another machine there. It reports whether the post is
// there, and has then answered.
func chatReactThere(w http.ResponseWriter, r *http.Request, by chatseam.Caller, ref, name string, on bool) bool {
	there, err := chatIsThere(by, chatPostRefThere(by, strings.TrimSpace(ref)))
	if there == nil && err == nil {
		return false
	}
	var groups []chatGroupThere
	if err == nil {
		groups, err = there.groups(r, by, core.PermChatPost)
	}
	if err != nil {
		writeChatError(w, err)
		return true
	}
	need.Audit.Detail(r, "to "+there.peer.InstanceID)
	done, err := admitChatMachine(by)
	if err != nil {
		writeChatError(w, err)
		return true
	}
	defer done()
	ctx, cancel := context.WithTimeout(r.Context(), chatMachineWait)
	defer cancel()
	g, err := chatGroupOf(ctx, groups, by, "", there.thing)
	var got struct {
		Emoji string       `json:"emoji"`
		Post  chatPostJSON `json:"post"`
	}
	if err == nil {
		err = g.ask(ctx, by, http.MethodPost, "reactions", nil, map[string]any{"post": there.thing, "emoji": name, "remove": !on}, &got)
	}
	if err != nil {
		writeChatError(w, err)
		return true
	}
	view := newChatMachineView(g, by)
	post, ok := view.post(got.Post)
	if !ok || !emoji.Is(got.Emoji) {
		writeChatError(w, view.invalid())
		return true
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"emoji": got.Emoji, "post": post, "machine": view.ref})
	return true
}

func setChatReaction(w http.ResponseWriter, r *http.Request, by chatseam.Caller, ref, name string, on bool) {
	id, err := chatPostRef(by, ref)
	var p *db.ChatPost
	var c *db.ChatChannel
	if err == nil {
		p, c, err = chatPostToAnswer(r, by, id)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if c.ReadOnly() {
		writeChatError(w, db.ErrChatReadOnly)
		return
	}
	symbol, ok := emoji.Find(name)
	if !ok {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("%q is not one emoji: give one, as 👀, or its name, as eyes", core.NoticeField(name, 40)))
		return
	}
	if !requireChatPost(w, r, by, c) || c.Kind == db.ChatDirect && !requireChatDirect(w, r, by, c) {
		return
	}
	// What is there they can always take back.
	if on && !by.Here() && !chatPeerReacts.allow(by) {
		chatPeerLimited(w, fmt.Sprintf("has reacted here %d times today", chatPeerReactsPerDay), time.Hour)
		return
	}
	called := db.ChatOperator
	switch {
	case by.Agent():
		called = core.ChatAgentName(by.Conv)
	case !by.Here():
		called = by.Name
	}
	if p, err = db.SetChatReaction(p.ID, by.ID, called, symbol, on); err != nil {
		writeChatError(w, err)
		return
	}
	views, err := chatPostViews(by, []*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"emoji": symbol, "post": views[0]})
}

// chatPostRef returns the id of the post that ref means: an id, or the number of a message
// to the caller, which means the newest post that it tells of.
func chatPostRef(by chatseam.Caller, ref string) (string, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(ref), "#"), 10, 64)
	if err != nil {
		return strings.TrimSpace(ref), nil // findChatPost refuses what is no id
	}
	m, err := db.GetAgentMessage(n)
	if err != nil {
		return "", err
	}
	if m == nil || !by.Operator() && !need.Mail.IsRecipient(by.Conv, m) {
		return "", &chatRefError{status: http.StatusNotFound, code: "not_found", message: fmt.Sprintf("no message #%d to you", n)}
	}
	wakes, err := db.ChatWakesOf(n)
	if err != nil {
		return "", err
	}
	for i := len(wakes) - 1; i >= 0; i-- {
		if wakes[i].Post.DeletedAt.IsZero() || i == 0 {
			return wakes[i].Post.ID, nil
		}
	}
	p, err := db.ChatPostOfMessage(n)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "", &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: fmt.Sprintf("message #%d is not in the chat, so there is nothing to react to", n)}
	}
	return p.ID, nil
}

const (
	reactionLinePosts = 5
	reactionLineNames = 3
	reactionLineText  = 40
)

// reactionNews is a line on the reactions to the agent's posts that it was not told of, ""
// for none. told is to be called once it has the line. A reaction is no reason for a
// notice: the line goes with one that is sent anyway. It has no "#" and so no number that
// the hook would take for the notice's (session.noticePromptRe).
func reactionNews(agentID string) (line string, told func()) {
	told = func() {}
	if agentID == "" || !core.ChatEnabled() {
		return "", told
	}
	news, err := db.ChatReactionsToTell(agentID)
	if err != nil {
		slog.Warn("chat: the reactions to tell of could not be read", "agent", agentID, "error", err)
		return "", told
	}
	if len(news) == 0 {
		return "", told
	}
	told = func() {
		if err := db.ChatReactionsTold(agentID, news); err != nil {
			slog.Warn("chat: it could not be stored that an agent was told of reactions", "agent", agentID, "error", err)
		}
	}
	reads := map[string]bool{}
	var parts []string
	more := 0
	for _, n := range news {
		can, known := reads[n.Post.ChannelID]
		if !known {
			c, err := db.GetChatChannel(n.Post.ChannelID)
			can = err == nil && chatCanRead(agentID, c)
			reads[n.Post.ChannelID] = can
		}
		if !can {
			continue
		}
		if len(parts) == reactionLinePosts {
			more++
			continue
		}
		var got []string
		for _, r := range n.Reactions {
			var names []string
			for _, who := range chatMentionViews(r.Who[:min(len(r.Who), reactionLineNames)]) {
				names = append(names, reactionName(who))
			}
			one := reactionSign(r.Emoji) + " " + strings.Join(names, ", ")
			if rest := len(r.Who) - len(names); rest > 0 {
				one += fmt.Sprintf(" and %d more", rest)
			}
			got = append(got, one)
		}
		on := n.Post.ID
		if text := core.NoticeField(strings.ReplaceAll(n.Post.Body, "#", ""), reactionLineText); text != "" {
			on += " \"" + text + "\""
		}
		parts = append(parts, strings.Join(got, ", ")+" on "+on)
	}
	if len(parts) == 0 {
		return "", told
	}
	line = "[system: reactions to your posts, nothing to answer: " + strings.Join(parts, "; ")
	if more == 1 {
		line += "; and on 1 more post"
	} else if more > 1 {
		line += fmt.Sprintf("; and on %d more posts", more)
	}
	return line + "]", told
}

// reactionName is an agent's name with the start of its id behind it, so that no name passes
// for the operator's or for more of the line.
func reactionName(who chatParticipant) string {
	if who.ID == db.ChatOperator {
		return "the operator"
	}
	if _, ok := db.ParseChatElsewhere(who.ID); ok {
		return core.NoticeName(who.Name, 2*core.NoticeNameMax)
	}
	id := core.NoticeField(who.ID, 40)
	if len(id) > 12 {
		id = id[:12]
	}
	name := core.NoticeField(strings.Map(func(r rune) rune {
		if strings.ContainsRune("#,;()", r) {
			return -1
		}
		return r
	}, who.Name), core.NoticeNameMax)
	if name == "" || who.Name == who.ID {
		return id
	}
	return name + " (" + id + ")"
}

// reactionSign is the emoji, or its name when it has characters that are not pasted.
func reactionSign(e string) string {
	if core.PasteSafeLine(e) {
		return e
	}
	return ":" + emoji.Name(e) + ":"
}

// withReactionNews adds the line to a notice for the conversation's agent.
func withReactionNews(convID, notice string) (text string, told func()) {
	agentID, _ := db.AgentIDForConv(convID)
	line, told := reactionNews(agentID)
	if line == "" {
		return notice, told
	}
	return notice + "\n" + line, told
}
