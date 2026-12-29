package chat

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// What the ids in a text stand for (docs/chat-reference.md "Links and previews"): posts, board tasks,
// channels and agents. Each kind is an entry in chatRefKinds, found by how its ids begin.
// What the caller may not see is answered like what is not there.

const (
	chatRefsMax     = 100
	chatRefsFindMax = 20
	chatRefText     = 300 // runes
)

// chatRefHead is what every answer has.
type chatRefHead struct {
	Kind string `json:"kind,omitempty"`
	ID   string `json:"id"`
	// Hidden: there is no such thing, or the caller may not see it.
	Hidden bool `json:"hidden,omitempty"`
	// Gone is "deleted" for what the caller could see.
	Gone string `json:"gone,omitempty"`
}

type chatRefChannel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

type chatRefPost struct {
	chatRefHead
	Channel    chatRefChannel `json:"channel"`
	Thread     string         `json:"thread,omitempty"`
	Seq        int64          `json:"seq"`
	Author     string         `json:"author"`
	AuthorName string         `json:"author_name,omitempty"`
	Outside    bool           `json:"outside,omitempty"`
	CreatedAt  string         `json:"created_at"`
	Title      string         `json:"title,omitempty"`
	// Name is that of the thread that it starts.
	Name    string `json:"name,omitempty"`
	Text    string `json:"text"`
	Replies int    `json:"replies"`
	Done    bool   `json:"done,omitempty"`
	// File is its first picture.
	File *core.DashboardHumanMessageAttachment `json:"file,omitempty"`
}

// chatTaskJSON is a board task as the chat shows it.
type chatTaskJSON struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Title string `json:"title"`
	Stage string `json:"stage"`
	// StageName is the board's word for where it stands: Next, In progress, In review, Done.
	StageName string           `json:"stage_name"`
	Status    string           `json:"status"`
	Blocked   string           `json:"blocked,omitempty"` // why
	Archived  bool             `json:"archived,omitempty"`
	Assignee  *chatParticipant `json:"assignee,omitempty"`
	PR        *chatTaskPR      `json:"pr,omitempty"`
	// prs are all its pull requests, for its threads.
	prs []string
}

type chatTaskPR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state,omitempty"`
}

type chatRefTask struct {
	Kind string `json:"kind"`
	chatTaskJSON
	Brief string `json:"brief,omitempty"`
}

type chatRefChannelThing struct {
	chatRefHead
	Name     string `json:"name"`
	Address  string `json:"address"`
	Group    string `json:"group,omitempty"`
	Private  bool   `json:"private,omitempty"`
	Archived bool   `json:"archived,omitempty"`
}

type chatRefAgent struct {
	chatRefHead
	Name    string `json:"name"`
	Online  bool   `json:"online,omitempty"`
	Retired bool   `json:"retired,omitempty"`
}

// chatRefKind finds things of one kind by their ids. It leaves out what the caller may not
// see and what is not there.
type chatRefKind struct {
	id   *regexp.Regexp
	find func(r *http.Request, by chatseam.Caller, ids []string) (map[string]any, error)
}

var chatRefKinds = []chatRefKind{
	{regexp.MustCompile(`^po_[0-9a-f]{12,}$`), chatRefPosts},
	{regexp.MustCompile(`^tk_[0-9a-f]{8,}$`), chatRefTasks},
	{regexp.MustCompile(`^ch_[0-9a-f]{8,}$`), chatRefChannels},
	{regexp.MustCompile(`^agt_[0-9a-f]{8,32}$`), chatRefAgents},
}

// handleChatRefs says what the ids in ?ids= are, or with ?find= which tasks and threads have
// these words in their title or first post, the newest first; with &kind=task tasks only.
func handleChatRefs(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	q := r.URL.Query()
	if q.Has("find") {
		things, err := chatRefsFind(r, by, q.Get("find"), q.Get("kind"), q.Get("limit"))
		if err != nil {
			writeChatError(w, err)
			return
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{"things": things})
		return
	}
	var ids []string
	for id := range strings.SplitSeq(q.Get("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > chatRefsMax {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "ids: 1 to "+strconv.Itoa(chatRefsMax)+" of them, or find: words")
		return
	}
	refs, err := chatRefs(r, by, ids)
	if err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"refs": refs})
}

// chatRefs returns what each id is for the caller.
func chatRefs(r *http.Request, by chatseam.Caller, ids []string) (map[string]any, error) {
	out := make(map[string]any, len(ids))
	for _, id := range ids {
		out[id] = chatRefHead{ID: id, Hidden: true}
	}
	for _, kind := range chatRefKinds {
		var its []string
		for _, id := range ids {
			if kind.id.MatchString(id) {
				its = append(its, id)
			}
		}
		if len(its) == 0 {
			continue
		}
		found, err := kind.find(r, by, its)
		if err != nil {
			return nil, err
		}
		for id, thing := range found {
			out[id] = thing
		}
	}
	return out, nil
}

func chatRefPosts(r *http.Request, by chatseam.Caller, ids []string) (map[string]any, error) {
	posts, err := db.FindChatPosts(ids)
	if err != nil {
		return nil, err
	}
	return chatRefPostViews(r, by, posts)
}

func chatRefPostViews(r *http.Request, by chatseam.Caller, posts []*db.ChatPost) (map[string]any, error) {
	channels, err := chatRefReadable(r, by, posts)
	if err != nil {
		return nil, err
	}
	// Of a copy: the caller goes on with its own.
	posts = slices.DeleteFunc(slices.Clone(posts), func(p *db.ChatPost) bool { return channels[p.ChannelID] == nil })
	views, err := chatPostViews(by, posts)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, v := range views {
		head := chatRefHead{Kind: "post", ID: v.ID}
		v = chatShort(by, v, 0)
		if v.DeletedAt != "" {
			head.Gone = "deleted"
			out[v.ID] = head
			continue
		}
		c := channels[v.ChannelID]
		thing := chatRefPost{chatRefHead: head, Channel: chatRefChannel{ID: c.ID, Name: c.Name, Address: c.Address}, Thread: v.Thread, Seq: v.Seq,
			Author: v.Author, AuthorName: v.AuthorName, Outside: v.Outside, CreatedAt: v.CreatedAt, Title: v.Title, Text: chatRefShort(v.Body)}
		if v.State != nil {
			thing.Name, thing.Replies, thing.Done = v.State.Name, v.State.Replies, v.State.Done
		}
		for _, f := range v.Files {
			if strings.HasPrefix(f.ContentType, "image/") {
				thing.File = f
				break
			}
		}
		out[v.ID] = thing
	}
	return out, nil
}

// chatRefReadable returns the posts' channels that the caller can read, by id.
func chatRefReadable(r *http.Request, by chatseam.Caller, posts []*db.ChatPost) (map[string]*chatChannelJSON, error) {
	out := map[string]*chatChannelJSON{}
	for _, p := range posts {
		if _, asked := out[p.ChannelID]; asked {
			continue
		}
		out[p.ChannelID] = nil
		c, err := db.GetChatChannel(p.ChannelID)
		if err != nil {
			return nil, err
		}
		if ok, err := chatReads(r, by, c); err != nil {
			return nil, err
		} else if ok {
			out[p.ChannelID] = new(chatChannelView(c, by))
		}
	}
	return out, nil
}

func chatRefShort(text string) string {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > chatRefText {
		return strings.TrimSpace(string(r[:chatRefText])) + "…"
	}
	return text
}

func chatRefTasks(r *http.Request, by chatseam.Caller, ids []string) (map[string]any, error) {
	tasks, err := db.FindGroupTasks(ids)
	if err != nil {
		return nil, err
	}
	views, err := chatTaskViews(r, by, tasks)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, t := range tasks {
		if v, ok := views[t.ID]; ok {
			out[t.ID] = chatRefTask{Kind: "task", chatTaskJSON: v, Brief: chatRefShort(chatShort(by, chatPostJSON{Body: t.Body}, 0).Body)}
		}
	}
	return out, nil
}

// chatTaskViews shows the tasks on boards that the caller reads, by id.
func chatTaskViews(r *http.Request, by chatseam.Caller, tasks []*db.GroupTask) (map[string]chatTaskJSON, error) {
	out := map[string]chatTaskJSON{}
	if cfg, _ := config.Load(); !cfg.TaskboardEnabled() {
		return out, nil
	}
	boards := map[int64][]*db.GroupTask{}
	for _, t := range tasks {
		boards[t.GroupID] = append(boards[t.GroupID], t)
	}
	for id, its := range boards {
		g, err := db.GetAgentGroupByID(id)
		if err != nil {
			return nil, err
		}
		if g == nil || !chatReadsBoard(r, by, g) {
			continue
		}
		views, err := need.Boards.Tasks(r, g.Name, its)
		if err != nil {
			return nil, err
		}
		columns, err := core.TaskboardColumnViews(g)
		if err != nil {
			return nil, err
		}
		for _, v := range views {
			out[v.ID] = chatTaskView(v, columns)
		}
	}
	return out, nil
}

func chatReadsBoard(r *http.Request, by chatseam.Caller, g *db.AgentGroup) bool {
	if from, ok := db.ParseChatElsewhere(by.ID); ok && by.OperatorElsewhere() {
		// Not for its agents: whether one may read a board, their machine asks at the board's routes.
		return need.Boards.MachineSees(from.Machine, g.ID)
	}
	return by.Operator() || by.Agent() && need.Boards.Reads(r, by.Conv, g)
}

func chatTaskView(v core.TaskboardTaskView, columns []core.TaskboardColumnView) chatTaskJSON {
	t := chatTaskJSON{ID: v.ID, Group: v.Group, Title: v.Title, Stage: v.Stage, Status: v.Status, Archived: v.ArchivedAt != ""}
	switch {
	case v.Status == db.GroupTaskDone:
		t.StageName = "Done"
	case v.Status == db.GroupTaskDropped:
		t.StageName = "Dropped"
	case v.Column != "":
		t.StageName = v.Column
		for _, c := range columns {
			if c.Slug == v.Column {
				t.StageName = c.Label
			}
		}
	case v.StartedAt != "" && v.Assignee != nil:
		t.StageName = "In progress"
	case v.Stage == db.GroupTaskStageBacklog:
		t.StageName = "Backlog"
	case v.Stage == db.GroupTaskStageNext:
		t.StageName = "Next"
	default:
		t.StageName = "Idea"
	}
	if v.Status == db.GroupTaskBlocked {
		t.Blocked = v.BlockReason
	}
	if v.Assignee != nil {
		t.Assignee = &chatParticipant{ID: v.Assignee.AgentID, Name: v.Assignee.Name}
	}
	for _, ref := range v.Refs {
		if ref.PR == nil {
			continue
		}
		if t.PR == nil {
			t.PR = &chatTaskPR{Number: ref.PR.Number, URL: ref.URL, State: ref.PR.State}
		}
		t.prs = append(t.prs, ref.URL)
	}
	return t
}

func chatRefChannels(r *http.Request, by chatseam.Caller, ids []string) (map[string]any, error) {
	out := map[string]any{}
	for _, id := range ids {
		c, err := db.GetChatChannel(id)
		if errors.Is(err, db.ErrChatChannelNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if ok, err := chatReads(r, by, c); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		v := chatChannelView(c, by)
		out[id] = chatRefChannelThing{chatRefHead: chatRefHead{Kind: "channel", ID: c.ID}, Name: v.Name, Address: v.Address, Group: v.Group,
			Private: v.Private, Archived: v.ReadOnly}
	}
	return out, nil
}

// chatRefAgents finds agents by their whole id, or by the beginning of it when only one that
// the caller sees has it.
func chatRefAgents(r *http.Request, by chatseam.Caller, ids []string) (map[string]any, error) {
	names, err := db.ListAgentNames()
	if err != nil {
		return nil, err
	}
	groups, err := chatSearchGroups(r, by)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	several := map[string]bool{}
	alive := sync.OnceValue(func() map[string]struct{} { // once for all of them
		names, _ := session.LiveTmuxSessions() // without them nobody is shown as online
		return names
	})
	for _, a := range names {
		for _, id := range ids {
			if !strings.HasPrefix(a.AgentID, id) || !chatSeesAgent(by, a, groups[a.ConvID]) {
				continue
			}
			if _, had := out[id]; had {
				several[id] = true
			}
			out[id] = chatRefAgent{chatRefHead: chatRefHead{Kind: "agent", ID: a.AgentID}, Name: core.ChatParticipantName(a.AgentID),
				Online: !a.Retired && core.IsConvOnlineIn(a.ConvID, alive()), Retired: a.Retired}
		}
	}
	for id := range several {
		delete(out, id)
	}
	return out, nil
}

// chatRefsFind finds tasks by their title, and threads by their name or first post, for a writer who
// wants to link one.
func chatRefsFind(r *http.Request, by chatseam.Caller, text, kind, limit string) ([]any, error) {
	if kind != "" && kind != "task" {
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "kind is task, or left out"}
	}
	n := 8
	if limit != "" {
		var err error
		if n, err = strconv.Atoi(limit); err != nil || n < 1 || n > chatRefsFindMax {
			return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "limit must be between 1 and " + strconv.Itoa(chatRefsFindMax)}
		}
	}
	if len(text) > chatSearchText {
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "search for less: " + strconv.Itoa(chatSearchText) + " bytes at most"}
	}
	type found struct {
		at    time.Time
		thing any
	}
	var all []found
	words := strings.Fields(chatFold(text))
	tasks, err := chatFindTasks(r, by, words, n)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	shown, err := chatRefTasks(r, by, ids)
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		if thing := shown[t.ID]; thing != nil {
			all = append(all, found{t.UpdatedAt, thing})
		}
	}

	in := db.ChatSearch{Text: text, First: true, Limit: n}
	if ok, _ := db.ChatSearchable(text); kind == "" && (ok || len(words) == 0) {
		if !by.Operator() {
			readable, err := chatSearchChannels(r, by)
			if err != nil {
				return nil, err
			}
			in.Channels = []string{}
			for _, c := range readable {
				in.Channels = append(in.Channels, c.ID)
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), chatSearchTimeout)
		defer cancel()
		hits, _, err := db.SearchChatPosts(ctx, in)
		if err != nil {
			return nil, err
		}
		var posts []*db.ChatPost
		for _, h := range hits {
			posts = append(posts, h.Post)
		}
		views, err := chatRefPostViews(r, by, posts)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if thing := views[h.Post.ID]; thing != nil {
				all = append(all, found{h.Post.CreatedAt, thing})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b found) int { return b.at.Compare(a.at) })
	things := []any{}
	for _, f := range all[:min(n, len(all))] {
		things = append(things, f.thing)
	}
	return things, nil
}

// chatFindTasks returns the n tasks that changed last of those that have all the words in
// their title, on the boards that the caller reads. Archived ones are left out.
func chatFindTasks(r *http.Request, by chatseam.Caller, words []string, n int) ([]*db.GroupTask, error) {
	if cfg, _ := config.Load(); !cfg.TaskboardEnabled() {
		return nil, nil
	}
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil, err
	}
	var boards []int64
	for _, g := range groups {
		if chatReadsBoard(r, by, g) {
			boards = append(boards, g.ID)
		}
	}
	titles, err := db.GroupTaskTitles(boards)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, t := range titles {
		title := chatFold(t.Title)
		if !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(title, word) }) {
			if ids = append(ids, t.ID); len(ids) == n {
				break
			}
		}
	}
	return db.FindGroupTasks(ids)
}
