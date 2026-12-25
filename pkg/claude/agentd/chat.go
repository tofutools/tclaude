package agentd

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The chat's routes (docs/chat.md), all behind features.chat.

const (
	chatPageDefault = 30
	chatPageMax     = 200
)

func registerChatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/chat/channels", chatRoute(handleChatChannels))
	mux.HandleFunc("POST /v1/chat/channels", chatRoute(handleChatChannelCreate))
	mux.HandleFunc("PATCH /v1/chat/channels", chatRoute(handleChatChannelEdit))
	mux.HandleFunc("GET /v1/chat/history", chatRoute(handleChatHistory))
	mux.HandleFunc("POST /v1/chat/posts", chatRoute(handleChatPost))
}

type chatChannelJSON struct {
	ID string `json:"id"`
	// Address is what a command takes for the channel: ch:group/name, or its
	// id when it is archived.
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Group   string `json:"group,omitempty"`
	Name    string `json:"name"`
	Descr   string `json:"description,omitempty"`
	Private bool   `json:"private"`
	// ReadOnly: the channel or its group is archived, or its group deleted.
	ReadOnly     bool   `json:"read_only"`
	ArchivedAt   string `json:"archived_at,omitempty"`
	GroupDeleted bool   `json:"group_deleted,omitempty"`
	CreatedBy    string `json:"created_by,omitempty"`
	CreatedAt    string `json:"created_at"`
	LastSeq      int64  `json:"last_seq"`
	Version      int64  `json:"version"`
}

func chatChannelView(c *db.ChatChannel) chatChannelJSON {
	return chatChannelJSON{ID: c.ID, Address: chatAddress(c), Kind: c.Kind, Group: c.GroupName, Name: c.Name, Descr: c.Descr,
		Private: c.Private, ReadOnly: c.ReadOnly(), ArchivedAt: rfc3339(c.ArchivedAt), GroupDeleted: c.GroupDeleted(),
		CreatedBy: c.CreatedBy, CreatedAt: rfc3339(c.CreatedAt), LastSeq: c.LastSeq, Version: c.Version}
}

type chatPostJSON struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	Seq       int64  `json:"seq"`
	Thread    string `json:"thread,omitempty"`
	// Author is an agent id or "operator".
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	Body       string `json:"body"`
	// Source is set for an automatic notice: the part of tclaude it is from.
	Source    string `json:"source,omitempty"`
	CreatedAt string `json:"created_at"`
	EditedAt  string `json:"edited_at,omitempty"`
	DeletedAt string `json:"deleted_at,omitempty"`
	Version   int64  `json:"version"`
	Replies   int    `json:"replies,omitempty"`
}

func chatPostView(p *db.ChatPost, thread db.ChatThread) chatPostJSON {
	return chatPostJSON{ID: p.ID, ChannelID: p.ChannelID, Seq: p.Seq, Thread: p.RootID, Author: p.Author, AuthorName: p.AuthorName,
		Body: p.Body, Source: p.Source, CreatedAt: rfc3339(p.CreatedAt), EditedAt: rfc3339(p.EditedAt),
		DeletedAt: rfc3339(p.DeletedAt), Version: p.Version, Replies: thread.Replies}
}

// writeChatError answers a failed store call or lookup.
func writeChatError(w http.ResponseWriter, err error) {
	var ref *chatRefError
	var invalid *db.ChatInvalidError
	var limit *db.ChatLimitError
	switch {
	case errors.As(err, &ref):
		writeError(w, ref.status, ref.code, ref.message)
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
	case errors.As(err, &limit):
		writeError(w, http.StatusConflict, "channel_limit", err.Error())
	case errors.Is(err, db.ErrChatReadOnly):
		writeError(w, http.StatusConflict, "read_only", err.Error())
	case errors.Is(err, db.ErrChatNameTaken):
		writeError(w, http.StatusConflict, "exists", err.Error())
	case errors.Is(err, db.ErrChatKeyConflict):
		writeError(w, http.StatusConflict, "key_conflict", err.Error())
	case errors.Is(err, db.ErrChatChannelNotFound), errors.Is(err, db.ErrChatPostNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "io", err.Error())
	}
}

func readChatBody(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return false
	}
	return true
}

// handleChatChannels lists the channels that the caller can read, all of them
// or those in ?group=. ?archived=1 adds archived ones, and for the
// operator what is kept of deleted groups.
func handleChatChannels(w http.ResponseWriter, r *http.Request, by chatCaller) {
	archived := r.URL.Query().Get("archived") == "1"
	var groups []*db.AgentGroup
	var err error
	name := r.URL.Query().Get("group")
	if name != "" {
		g, err := db.GetAgentGroupByName(name)
		if err != nil {
			writeChatError(w, err)
			return
		}
		if g != nil {
			groups = append(groups, g)
		}
	} else if groups, err = chatListedGroups(r, by); err != nil {
		writeChatError(w, err)
		return
	}
	out := []chatChannelJSON{}
	for _, g := range groups {
		if g.IsArchived() && !archived {
			continue
		}
		channels, err := chatGroupChannels(g.ID, archived)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, c := range channels {
			if ok, err := chatReads(r, by, c); err != nil {
				writeChatError(w, err)
				return
			} else if ok {
				out = append(out, chatChannelView(c))
			}
		}
	}
	if name != "" && len(out) == 0 && (!by.operator() || len(groups) == 0) {
		writeError(w, http.StatusNotFound, "not_found", "no group "+name+" with a channel that you can read")
		return
	}
	if archived && by.operator() && name == "" {
		kept, err := db.ListChatDeletedGroupChannels()
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, c := range kept {
			out = append(out, chatChannelView(c))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

func handleChatChannelCreate(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Group string `json:"group"`
		Name  string `json:"name"`
		Descr string `json:"description"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	var g *db.AgentGroup
	if body.Group == "" {
		groups, err := chatOwnGroups(by)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, own := range groups {
			if own.IsArchived() {
				continue
			}
			if g != nil {
				writeError(w, http.StatusBadRequest, "ambiguous", "in which group? Name it with --group, or as ch:group/name")
				return
			}
			g = own
		}
	} else {
		var err error
		if g, err = db.GetAgentGroupByName(body.Group); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if g == nil {
		writeError(w, http.StatusNotFound, "not_found", "no such group")
		return
	}
	setAuditGroup(r, g.Name)
	if !by.operator() {
		if refuseChatSudoElsewhere(w, r, by, PermChatChannelsCreate, ActionContext{Group: g.Name, structuralGroup: g.Name}) {
			return
		}
		if _, ok := requireGroupPermission(w, r, PermChatChannelsCreate, g); !ok {
			return
		}
	}
	if !requireGroupActive(w, g) {
		return
	}
	cfg, _ := config.Load()
	c, err := db.CreateChatChannel(db.NewChatChannel{GroupID: g.ID, Name: body.Name, Descr: body.Descr, CreatedBy: by.ID,
		Limit: cfg.ChatMaxChannels()})
	if err != nil {
		writeChatError(w, err)
		return
	}
	setAuditTargetLabel(r, chatAddress(c))
	writeJSON(w, http.StatusOK, chatChannelView(c))
}

// handleChatChannelEdit renames, describes, archives or unarchives a channel.
func handleChatChannelEdit(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Channel  string  `json:"channel"`
		Name     *string `json:"name"`
		Descr    *string `json:"description"`
		Archived *bool   `json:"archived"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	edits := body.Name != nil || body.Descr != nil
	if edits == (body.Archived != nil) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "send a name or a description, or archived")
		return
	}
	c, err := resolveChatChannel(r, by, body.Channel, body.Archived != nil && !*body.Archived)
	if err != nil {
		writeChatError(w, err)
		return
	}
	setAuditGroup(r, c.GroupName)
	setAuditTargetLabel(r, chatAddress(c))
	if !requireChatManage(w, r, by, c) {
		return
	}
	if edits {
		c, err = db.EditChatChannel(c.ID, body.Name, body.Descr)
	} else {
		cfg, _ := config.Load()
		c, err = db.SetChatChannelArchived(c.ID, *body.Archived, cfg.ChatMaxChannels())
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatChannelView(c))
}

// handleChatHistory serves a page of a channel's posts, the oldest first.
func handleChatHistory(w http.ResponseWriter, r *http.Request, by chatCaller) {
	q := r.URL.Query()
	page := db.ChatPostPage{Limit: chatPageDefault, Notices: db.ChatNotices(q.Get("notices"))}
	number := func(name string, into *int64) bool {
		if !q.Has(name) {
			return true
		}
		n, err := strconv.ParseInt(q.Get(name), 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid_arg", name+" is a post's number")
			return false
		}
		*into = n
		return true
	}
	limit := int64(page.Limit)
	if !number("limit", &limit) || !number("before", &page.Before) || !number("after", &page.After) {
		return
	}
	if page.Forward = q.Has("after"); page.Forward && q.Has("before") {
		writeError(w, http.StatusBadRequest, "invalid_arg", "give before or after, not both")
		return
	}
	page.Limit = int(min(max(limit, 1), chatPageMax))
	c, err := resolveChatChannel(r, by, q.Get("channel"), false)
	if err != nil {
		writeChatError(w, err)
		return
	}
	// One more than asked for tells whether there is another page.
	size := page.Limit
	page.Limit++
	posts, err := db.ListChatPosts(c.ID, page)
	if err != nil {
		writeChatError(w, err)
		return
	}
	more := len(posts) > size
	if more && page.Forward {
		posts = posts[:size]
	} else if more {
		posts = posts[1:]
	}
	threads, err := db.ChatThreadsOf(posts)
	if err != nil {
		writeChatError(w, err)
		return
	}
	out := make([]chatPostJSON, 0, len(posts))
	for _, p := range posts {
		out = append(out, chatPostView(p, threads[p.ID]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": chatChannelView(c), "posts": out, "more": more})
}

// handleChatPost adds a post. The author is the caller, whatever the body says.
func handleChatPost(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Channel string `json:"channel"`
		Body    string `json:"body"`
		Key     string `json:"key"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	c, err := resolveChatChannel(r, by, body.Channel, false)
	if err != nil {
		writeChatError(w, err)
		return
	}
	setAuditGroup(r, c.GroupName)
	setAuditTargetLabel(r, chatAddress(c))
	// The store refuses a new post in a read-only channel, but still answers
	// the retry of one from before.
	if !c.ReadOnly() && !requireChatPost(w, r, by, c) {
		return
	}
	name := db.ChatOperator
	if !by.operator() {
		name = convDisplayTitle(by.Conv)
	}
	p, created, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: by.ID, AuthorName: name, Body: body.Body, Key: body.Key})
	if err != nil {
		writeChatError(w, err)
		return
	}
	// Not the text, which the sender has: answers are kept for retries.
	writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "seq": p.Seq, "channel_id": c.ID, "address": chatAddress(c), "created": created})
}
