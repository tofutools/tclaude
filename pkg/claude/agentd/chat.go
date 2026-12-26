package agentd

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The chat's routes (docs/chat.md), all behind features.chat.

const (
	chatPageDefault = 30
	chatPageMax     = 200
	// chatBodyMaxBytes is well over a post of the greatest length in JSON.
	chatBodyMaxBytes = 1 << 20
)

// chatRoutes are served to agents and the CLI on the daemon's socket, and to
// the operator's dashboard.
var chatRoutes = []struct {
	pattern string
	handler func(http.ResponseWriter, *http.Request, chatCaller)
}{
	{"GET /v1/chat/channels", handleChatChannels},
	{"POST /v1/chat/channels", handleChatChannelCreate},
	{"PATCH /v1/chat/channels", handleChatChannelEdit},
	{"GET /v1/chat/members", handleChatMembers},
	{"POST /v1/chat/members", handleChatInvite},
	{"DELETE /v1/chat/members", handleChatRemoveMember},
	{"GET /v1/chat/history", handleChatHistory},
	{"POST /v1/chat/posts", handleChatPost},
	{"PATCH /v1/chat/posts", handleChatPostEdit},
	{"DELETE /v1/chat/posts", handleChatPostDelete},
	{"GET /v1/chat/posts/{post}/files", handleChatFiles},
	{"GET /v1/chat/posts/{post}/files/{file}", handleChatFile},
	{"GET /v1/chat/threads", handleChatThread},
	{"PATCH /v1/chat/threads", handleChatThreadState},
	{"GET /v1/chat/waiting", handleChatWaiting},
	{"POST /v1/chat/read", handleChatRead},
	{"GET /v1/chat/unread", handleChatUnread},
	{"POST /v1/chat/wakes", handleChatWakes},
	{"GET /v1/chat/mailboxes", handleChatMailboxes},
	{"GET /v1/chat/search", handleChatSearch},
}

func registerChatRoutes(mux *http.ServeMux) {
	for _, route := range chatRoutes {
		mux.HandleFunc(route.pattern, chatRoute(route.handler))
	}
}

func registerDashboardChatRoutes(mux *http.ServeMux) {
	for _, route := range chatRoutes {
		mux.HandleFunc(route.pattern, dashboardProcessRoute(chatRoute(route.handler)))
	}
}

type chatChannelJSON struct {
	ID string `json:"id"`
	// Address is what a command takes for the channel: ch:group/name, or its
	// id when it is archived. A direct message is dm:<who>, or its id for the
	// operator when it is between two agents.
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
	// Along says, in the operator's lists and pages, that they are not in the
	// channel: "direct" between two agents, "private", or "left".
	Along string `json:"along,omitempty"`
	// ReadSeq and Unread are in the operator's lists and pages.
	ReadSeq *int64          `json:"read_seq,omitempty"`
	Unread  *chatUnreadJSON `json:"unread,omitempty"`
}

func chatChannelView(c *db.ChatChannel, by chatCaller) chatChannelJSON {
	var members []db.ChatMember
	if c.Kind == db.ChatDirect {
		// A failed read leaves the id, which is an address too.
		members, _ = db.ListChatMembers(c.ID)
	}
	return chatChannelViewWith(c, by, members, chatParticipantName)
}

// chatChannelViewWith is chatChannelView with a direct channel's members, and what
// gives their names, for a list of many.
func chatChannelViewWith(c *db.ChatChannel, by chatCaller, members []db.ChatMember, name func(id string) string) chatChannelJSON {
	out := chatChannelJSON{ID: c.ID, Address: chatAddress(c), Kind: c.Kind, Group: c.GroupName, Name: c.Name, Descr: c.Descr,
		Private: c.Private, ReadOnly: c.ReadOnly(), ArchivedAt: rfc3339(c.ArchivedAt), GroupDeleted: c.GroupDeleted(),
		CreatedBy: c.CreatedBy, CreatedAt: rfc3339(c.CreatedAt), LastSeq: c.LastSeq, Version: c.Version}
	if c.Kind != db.ChatDirect {
		return out
	}
	out.Name = chatDirectName(members, by, name)
	if other := chatOther(members, by.ID); other != "" {
		out.Address = "dm:" + other
	}
	return out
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
	// Title is the subject of a message between agents, AlsoTo who else got
	// it. Earlier: it went to an earlier generation of the agent. Cut: it is
	// longer than a post can be, and whole only in the mailbox.
	Title   string            `json:"title,omitempty"`
	AlsoTo  []chatParticipant `json:"also_to,omitempty"`
	Earlier bool              `json:"earlier_generation,omitempty"`
	Cut     bool              `json:"cut,omitempty"`
	// Source is set for an automatic notice: the part of tclaude it is from.
	Source    string `json:"source,omitempty"`
	CreatedAt string `json:"created_at"`
	EditedAt  string `json:"edited_at,omitempty"`
	DeletedAt string `json:"deleted_at,omitempty"`
	Version   int64  `json:"version"`
	// Mentions are the participants it names, as they were called then, with
	// the id "channel" for everybody.
	Mentions []chatParticipant                  `json:"mentions,omitempty"`
	Files    []*dashboardHumanMessageAttachment `json:"files,omitempty"`
	// State is the thread's that starts at this post, when it has one.
	State *chatThreadJSON `json:"state,omitempty"`
}

func chatMentionViews(mentions []db.ChatMention) []chatParticipant {
	out := []chatParticipant{}
	for _, m := range mentions {
		if m.Name == "" {
			m.Name = chatParticipantName(m.Participant)
		}
		out = append(out, chatParticipant{ID: m.Participant, Name: m.Name})
	}
	return out
}

func chatPostViews(posts []*db.ChatPost) ([]chatPostJSON, error) {
	threads, err := db.ChatThreadsOf(posts)
	if err != nil {
		return nil, err
	}
	mentions, err := db.ChatMentionsOf(posts)
	if err != nil {
		return nil, err
	}
	files, err := db.ChatFilesOf(posts)
	if err != nil {
		return nil, err
	}
	out := make([]chatPostJSON, 0, len(posts))
	for _, p := range posts {
		view := chatPostJSON{ID: p.ID, ChannelID: p.ChannelID, Seq: p.Seq, Thread: p.RootID, Author: p.Author, AuthorName: p.AuthorName,
			Body: p.Body, Source: p.Source, CreatedAt: rfc3339(p.CreatedAt), EditedAt: rfc3339(p.EditedAt),
			DeletedAt: rfc3339(p.DeletedAt), Version: p.Version, Mentions: chatMentionViews(mentions[p.ID]),
			Files: chatFileViews(files[p.ID])}
		// A post from before it was left out.
		if p.Author != db.ChatOperator && agent.PassesForOperator(p.AuthorName) {
			view.AuthorName = ""
		}
		view.Title, view.Earlier, view.Cut = p.Title, p.Mail.Earlier, p.Mail.Cut
		for _, id := range p.Mail.AlsoTo {
			view.AlsoTo = append(view.AlsoTo, chatParticipant{ID: id, Name: chatParticipantName(id)})
		}
		if t, ok := threads[p.ID]; ok {
			view.State = new(chatThreadView(t))
		}
		out = append(out, view)
	}
	return out, nil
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
	case errors.Is(err, db.ErrChatAgentAway):
		writeError(w, http.StatusConflict, "away", err.Error())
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
	return decodeChatBody(w, http.MaxBytesReader(w, r.Body, chatBodyMaxBytes), into)
}

func decodeChatBody(w http.ResponseWriter, body io.Reader, into any) bool {
	dec := json.NewDecoder(body)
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
	// What the operator is not in is left out unless they ask for it.
	along := by.operator() && r.URL.Query().Get("along") == "1"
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
				out = append(out, chatChannelView(c, by))
			}
		}
	}
	if name != "" && len(out) == 0 && (!by.operator() || len(groups) == 0) {
		writeError(w, http.StatusNotFound, "not_found", "no group "+name+" with a channel that you can read")
		return
	}
	if name == "" {
		// Direct messages: the caller's own, and when the operator reads along
		// also those between agents.
		direct, err := db.ListChatChannelsOf(by.ID, true)
		if along {
			direct, err = db.ListChatDirectChannels()
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		whose := by.ID
		if along {
			whose = ""
		}
		members, err := db.ListChatDirectMembers(whose)
		if err != nil {
			writeChatError(w, err)
			return
		}
		names := map[string]string{}
		nameOf := func(id string) string {
			if _, ok := names[id]; !ok {
				names[id] = chatParticipantName(id)
			}
			return names[id]
		}
		for _, c := range direct {
			if ok, err := chatReads(r, by, c); err != nil {
				writeChatError(w, err)
				return
			} else if ok {
				out = append(out, chatChannelViewWith(c, by, members[c.ID], nameOf))
			}
		}
	}
	if archived && by.operator() && name == "" {
		kept, err := db.ListChatDeletedGroupChannels()
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, c := range kept {
			out = append(out, chatChannelView(c, by))
		}
	}
	if err := addChatUnread(by, "", out); err != nil {
		writeChatError(w, err)
		return
	}
	if !along {
		out = slices.DeleteFunc(out, func(c chatChannelJSON) bool { return c.Along != "" })
	}
	if r.URL.Query().Get("unread") == "1" {
		out = slices.DeleteFunc(out, func(c chatChannelJSON) bool { return c.Unread == nil })
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

func handleChatChannelCreate(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Group string `json:"group"`
		Name  string `json:"name"`
		Descr string `json:"description"`
		// Private: only those who are invited can read it.
		Private bool `json:"private"`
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
		if _, ok := requireGroupPermission(w, r, PermChatChannelsCreate, g); !ok {
			return
		}
	}
	if !requireGroupActive(w, g) {
		return
	}
	in := by.operator()
	if !in {
		var err error
		if in, err = chatInGroup(by, g.ID); err != nil {
			writeChatError(w, err)
			return
		}
	}
	cfg, _ := config.Load()
	c, err := db.CreateChatChannel(db.NewChatChannel{GroupID: g.ID, Name: body.Name, Descr: body.Descr, Private: body.Private, CreatedBy: by.ID, Guest: !in,
		Limit: cfg.ChatMaxChannels()})
	if err != nil {
		writeChatError(w, err)
		return
	}
	setAuditTargetLabel(r, chatAddress(c))
	writeJSON(w, http.StatusOK, chatChannelView(c, by))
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
	if c.Kind == db.ChatDirect {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a direct message has no name and is not archived")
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
	writeJSON(w, http.StatusOK, chatChannelView(c, by))
}

// chatPageOf reads a page's query: limit, before, after and notices.
func chatPageOf(w http.ResponseWriter, r *http.Request) (db.ChatPostPage, bool) {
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
		return page, false
	}
	if page.Forward = q.Has("after"); page.Forward && q.Has("before") {
		writeError(w, http.StatusBadRequest, "invalid_arg", "give before or after, not both")
		return page, false
	}
	page.Limit = int(min(max(limit, 1), chatPageMax))
	return page, true
}

// chatPage lists one page with list, and whether there is another.
func chatPage(page db.ChatPostPage, list func(db.ChatPostPage) ([]*db.ChatPost, error)) (posts []chatPostJSON, more bool, err error) {
	// One more than asked for tells.
	size := page.Limit
	page.Limit++
	found, err := list(page)
	if err != nil {
		return nil, false, err
	}
	if more = len(found) > size; more && page.Forward {
		found = found[:size]
	} else if more {
		found = found[1:]
	}
	posts, err = chatPostViews(found)
	return posts, more, err
}

// chatPageAnswer answers with a page of the channel's own posts, or with
// rootID of that thread's replies, under name. With changed_after= the page is
// what changed after that version.
func chatPageAnswer(w http.ResponseWriter, r *http.Request, by chatCaller, c *db.ChatChannel, rootID, name string, out map[string]any) {
	page, ok := chatPageOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var posts []chatPostJSON
	var more bool
	var err error
	if q.Has("changed_after") {
		after, badErr := strconv.ParseInt(q.Get("changed_after"), 10, 64)
		if badErr != nil || after < 0 || q.Has("before") || q.Has("after") || q.Has("notices") {
			writeError(w, http.StatusBadRequest, "invalid_arg", "changed_after is a channel's version, without before, after or notices")
			return
		}
		var found []*db.ChatPost
		var next int64
		if found, next, more, err = db.ListChatChanges(c, rootID, after, page.Limit); err == nil {
			out["next_changed_after"] = next
			posts, err = chatPostViews(found)
		}
	} else {
		posts, more, err = chatPage(page, func(p db.ChatPostPage) ([]*db.ChatPost, error) {
			if rootID != "" {
				return db.ListChatReplies(rootID, p)
			}
			return db.ListChatPosts(c.ID, p)
		})
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	if err := markChatPageRead(by, c, rootID, page, q.Has("changed_after"), posts); err != nil {
		writeChatError(w, err)
		return
	}
	view, err := chatChannelWithUnread(c, by)
	if err != nil {
		writeChatError(w, err)
		return
	}
	out["channel"], out[name], out["more"] = view, posts, more
	writeJSON(w, http.StatusOK, out)
}

// handleChatHistory serves a page of a channel's posts, the oldest first.
func handleChatHistory(w http.ResponseWriter, r *http.Request, by chatCaller) {
	c, err := resolveChatChannel(r, by, r.URL.Query().Get("channel"), false)
	if err != nil {
		writeChatError(w, err)
		return
	}
	chatPageAnswer(w, r, by, c, "", "posts", map[string]any{})
}
