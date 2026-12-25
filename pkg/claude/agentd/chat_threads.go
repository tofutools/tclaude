package agentd

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Posting, threads, and changes to a post (docs/chat.md). A thread is
// addressed by the id of any post in it; its own id is its first post's.

type chatThreadJSON struct {
	Thread  string `json:"thread"`
	Replies int    `json:"replies"`
	LastSeq int64  `json:"last_seq,omitempty"`
	Done    bool   `json:"done"`
	// WaitsFor was asked and has not answered.
	WaitsFor  *chatParticipant `json:"waits_for,omitempty"`
	UpdatedBy string           `json:"updated_by,omitempty"`
	UpdatedAt string           `json:"updated_at,omitempty"`
	Version   int64            `json:"version,omitempty"`
}

func chatThreadView(t db.ChatThread) chatThreadJSON {
	out := chatThreadJSON{Thread: t.RootID, Replies: t.Replies, LastSeq: t.LastSeq, Done: t.Done, UpdatedBy: t.UpdatedBy,
		UpdatedAt: rfc3339(t.UpdatedAt), Version: t.Version}
	if t.WaitsFor != "" {
		out.WaitsFor = &chatParticipant{ID: t.WaitsFor, Name: chatParticipantName(t.WaitsFor)}
	}
	return out
}

func chatNoPost(id string) error {
	return &chatRefError{status: http.StatusNotFound, code: "not_found", message: "no post " + id + " that you can read"}
}

// resolveChatPost finds a post by its id, in a channel that the caller can
// read.
func resolveChatPost(r *http.Request, by chatCaller, id string) (*db.ChatPost, *db.ChatChannel, error) {
	if !db.IsChatPostID(id) {
		return nil, nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "which post? Give its id (po_…), as chat history shows it"}
	}
	p, err := db.GetChatPost(id)
	if err == db.ErrChatPostNotFound {
		return nil, nil, chatNoPost(id)
	} else if err != nil {
		return nil, nil, err
	}
	c, err := db.GetChatChannel(p.ChannelID)
	if err != nil {
		return nil, nil, err
	}
	if ok, err := chatReads(r, by, c); err != nil {
		return nil, nil, err
	} else if !ok {
		return nil, nil, chatNoPost(id)
	}
	return p, c, nil
}

// chatMentions resolves whom the caller's post names, if it can be a post.
func chatMentions(r *http.Request, by chatCaller, body string, c *db.ChatChannel) (named, unresolved []string, err error) {
	if err := db.CheckChatBody(body); err != nil {
		return nil, nil, err
	}
	return resolveChatMentions(body, c, func() bool {
		return by.operator() || silentAgentAllows(r, by.Conv, PermChatMentionAll, chatContext(c))
	})
}

func auditChat(r *http.Request, c *db.ChatChannel) {
	setAuditGroup(r, c.GroupName)
	setAuditTargetLabel(r, chatAddress(c))
}

// handleChatPost adds a post or a reply. The author is the caller, whatever
// the body says.
func handleChatPost(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		// Channel may be left out with Thread.
		Channel string `json:"channel"`
		Thread  string `json:"thread"`
		Body    string `json:"body"`
		Key     string `json:"key"`
		// Ask names the participant that the thread waits for from now on.
		Ask  string `json:"ask"`
		Done bool   `json:"done"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	var c *db.ChatChannel
	var err error
	if body.Channel != "" || body.Thread == "" {
		if c, err = resolveChatChannel(r, by, body.Channel, false); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if body.Thread != "" {
		_, in, err := resolveChatPost(r, by, body.Thread)
		if err != nil {
			writeChatError(w, err)
			return
		}
		if c != nil && c.ID != in.ID {
			writeError(w, http.StatusBadRequest, "invalid_arg", "the thread "+body.Thread+" is not in "+body.Channel)
			return
		}
		c = in
	}
	auditChat(r, c)
	// The store refuses a new post in a read-only channel, but still answers
	// the retry of one from before.
	if !c.ReadOnly() && !requireChatPost(w, r, by, c) {
		return
	}
	// A retry only asks for the post from before, whoever has left since.
	retry, err := db.ChatKeyUsed(c.ID, by.ID, body.Key)
	if err != nil {
		writeChatError(w, err)
		return
	}
	var named, unresolved []string
	if !retry {
		if named, unresolved, err = chatMentions(r, by, body.Body, c); err != nil {
			writeChatError(w, err)
			return
		}
	}
	ask := ""
	if body.Ask != "" && !retry {
		if ask, err = resolveChatParticipant(body.Ask, c); err != nil {
			writeChatError(w, err)
			return
		}
	}
	name := db.ChatOperator
	if !by.operator() {
		name = chatAgentName(by.Conv)
	}
	p, created, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, ReplyTo: body.Thread, Author: by.ID, AuthorName: name,
		Body: body.Body, Key: body.Key, Mentions: named, WaitsFor: ask, AskedAs: body.Ask, Done: body.Done})
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatPosted(w, c, p, unresolved, map[string]any{"created": created})
}

// writeChatPosted answers a post or an edit, with whom it names. It leaves out
// the text, which the sender has: answers are kept for retries.
func writeChatPosted(w http.ResponseWriter, c *db.ChatChannel, p *db.ChatPost, unresolved []string, out map[string]any) {
	mentions, err := db.ChatMentionsOf([]*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	named := []chatParticipant{}
	for _, id := range mentions[p.ID] {
		named = append(named, chatParticipant{ID: id, Name: chatParticipantName(id)})
	}
	out["id"], out["seq"], out["thread"], out["channel_id"], out["address"] = p.ID, p.Seq, p.Thread(), c.ID, chatAddress(c)
	out["mentioned"] = named
	if len(unresolved) > 0 {
		out["unresolved"] = unresolved
	}
	writeJSON(w, http.StatusOK, out)
}

// handleChatPostEdit changes the text of the caller's own post.
func handleChatPostEdit(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Post string `json:"post"`
		Body string `json:"body"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	p, c, err := resolveChatPost(r, by, body.Post)
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if p.Author != by.ID || p.Source != "" {
		writeError(w, http.StatusForbidden, "auth", "only its author can change a post, and nobody an automatic notice")
		return
	}
	if !requireChatPost(w, r, by, c) {
		return
	}
	named, unresolved, err := chatMentions(r, by, body.Body, c)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if p, err = db.EditChatPost(p.ID, body.Body, named); err != nil {
		writeChatError(w, err)
		return
	}
	writeChatPosted(w, c, p, unresolved, map[string]any{})
}

// handleChatPostDelete empties a post: the caller's own, or for the operator
// any.
func handleChatPostDelete(w http.ResponseWriter, r *http.Request, by chatCaller) {
	p, c, err := resolveChatPost(r, by, r.URL.Query().Get("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if !by.operator() {
		if p.Author != by.ID {
			writeError(w, http.StatusForbidden, "auth", "only its author and the operator can delete a post")
			return
		}
		if !requireChatPost(w, r, by, c) {
			return
		}
	}
	if p, err = db.DeleteChatPost(p.ID, by.ID); err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "seq": p.Seq, "deleted_at": rfc3339(p.DeletedAt)})
}

// handleChatThread serves a thread's first post and a page of its replies.
func handleChatThread(w http.ResponseWriter, r *http.Request, by chatCaller) {
	page, ok := chatPageOf(w, r)
	if !ok {
		return
	}
	p, c, err := resolveChatPost(r, by, r.URL.Query().Get("post"))
	if err == nil && p.RootID != "" {
		p, err = db.GetChatPost(p.RootID)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	first, err := chatPostViews([]*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	replies, more, err := chatPage(page, func(pg db.ChatPostPage) ([]*db.ChatPost, error) { return db.ListChatReplies(p.ID, pg) })
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": chatChannelView(c), "first": first[0], "replies": replies, "more": more})
}

// handleChatThreadState marks a thread done or opens it again. Whoever can
// post in the channel can.
func handleChatThreadState(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Thread string `json:"thread"`
		Done   *bool  `json:"done"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if body.Done == nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "send done, true or false")
		return
	}
	p, c, err := resolveChatPost(r, by, body.Thread)
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if !requireChatPost(w, r, by, c) {
		return
	}
	t, err := db.SetChatThreadDone(p.ID, by.ID, *body.Done)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatThreadView(t))
}

// handleChatWaiting lists the open threads that wait for somebody, in the
// channels that the caller can read: ?on= a participant, ?channel= one
// channel. Read-only channels are left out, since nobody can answer there.
func handleChatWaiting(w http.ResponseWriter, r *http.Request, by chatCaller) {
	q := r.URL.Query()
	var only *db.ChatChannel
	var err error
	if q.Has("channel") {
		if only, err = resolveChatChannel(r, by, q.Get("channel"), false); err != nil {
			writeChatError(w, err)
			return
		}
	}
	threads, err := db.ListChatWaiting("")
	if err != nil {
		writeChatError(w, err)
		return
	}
	on := chatFold(q.Get("on"))
	channels, names := map[string]*db.ChatChannel{}, map[string]string{}
	type waiting struct {
		chatThreadJSON
		Channel chatChannelJSON `json:"channel"`
		First   chatPostJSON    `json:"first"`
	}
	out, more := []waiting{}, false
	for _, t := range threads {
		if only != nil && t.ChannelID != only.ID {
			continue
		}
		c, seen := channels[t.ChannelID]
		if !seen {
			if c, err = db.GetChatChannel(t.ChannelID); err != nil {
				writeChatError(w, err)
				return
			}
			if ok, err := chatReads(r, by, c); err != nil {
				writeChatError(w, err)
				return
			} else if !ok || c.ReadOnly() {
				c = nil
			}
			channels[t.ChannelID] = c
		}
		if c == nil {
			continue
		}
		if names[t.WaitsFor] == "" {
			names[t.WaitsFor] = chatFold(chatParticipantName(t.WaitsFor))
		}
		if on != "" && on != t.WaitsFor && on != names[t.WaitsFor] && (on != "me" || t.WaitsFor != by.ID) {
			continue
		}
		if more = len(out) == chatPageMax; more {
			break
		}
		p, err := db.GetChatPost(t.RootID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		first, err := chatPostViews([]*db.ChatPost{p})
		if err != nil {
			writeChatError(w, err)
			return
		}
		out = append(out, waiting{chatThreadView(t), chatChannelView(c), first[0]})
	}
	writeJSON(w, http.StatusOK, map[string]any{"waiting": out, "more": more})
}
