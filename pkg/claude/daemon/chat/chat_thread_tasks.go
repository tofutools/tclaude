package chat

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Board tasks on threads (db/chat_thread_tasks.go). A thread shows each as its board has it
// now. Who may not read that board learns only that there is one.

// chatThreadTaskViews shows the tasks of the threads that begin at the posts, by post: a
// chatTaskJSON, or a chatRefHead for one that is hidden or gone.
func chatThreadTaskViews(by chatseam.Caller, posts []*db.ChatPost) (map[string][]any, error) {
	var roots []string
	for _, p := range posts {
		if p.RootID == "" {
			roots = append(roots, p.ID)
		}
	}
	linked, err := db.ChatThreadTasks(roots)
	if err != nil || len(linked) == 0 {
		return nil, err
	}
	var ids []string
	for _, its := range linked {
		ids = append(ids, its...)
	}
	tasks, err := db.FindGroupTasks(ids)
	if err != nil {
		return nil, err
	}
	there := map[string]bool{}
	for _, t := range tasks {
		there[t.ID] = true
	}
	views, err := chatTaskViews(chatRequestOf(by), by, tasks)
	if err != nil {
		return nil, err
	}
	out := map[string][]any{}
	for root, its := range linked {
		for _, id := range its {
			if v, ok := views[id]; ok {
				out[root] = append(out[root], v)
			} else if there[id] {
				out[root] = append(out[root], chatRefHead{ID: id, Hidden: true})
			} else {
				out[root] = append(out[root], chatRefHead{ID: id, Gone: "deleted"})
			}
		}
	}
	return out, nil
}

// chatRequestOf is a request of the caller's own, for what it may read.
func chatRequestOf(by chatseam.Caller) *http.Request {
	if !by.Agent() {
		return nil
	}
	return need.Who.AskAs(by.Conv)
}

// changeChatThreadTask links a board task to a thread, or takes it off. The caller can post
// in the channel. To link one it also reads the task's board.
func changeChatThreadTask(w http.ResponseWriter, r *http.Request, by chatseam.Caller, p *db.ChatPost, task string, on bool) {
	noTask := func() {
		core.WriteError(w, http.StatusNotFound, "not_found", "no such task "+core.GuideText(task, 40)+", or you cannot read its board")
	}
	task = strings.TrimSpace(task)
	if !db.IsGroupTaskID(task) {
		noTask()
		return
	}
	if on {
		tasks, err := db.FindGroupTasks([]string{task})
		if err == nil {
			var views map[string]chatTaskJSON
			if views, err = chatTaskViews(r, by, tasks); err == nil && len(views) == 0 {
				noTask()
				return
			}
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
	}
	if on {
		need.Audit.Detail(r, "linked "+task)
	} else {
		need.Audit.Detail(r, "unlinked "+task)
	}
	if _, err := db.SetChatThreadTask(p.ID, task, by.ID, on); err != nil {
		writeChatError(w, err)
		return
	}
	writeChatThreadState(w, by, p.Thread())
}

// writeChatThreadState answers with the state of the thread that begins at root.
func writeChatThreadState(w http.ResponseWriter, by chatseam.Caller, root string) {
	view, err := chatThreadState(by, root)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatThreadPosted(w, view, nil)
}

// chatThreadPosted is the post that changed a thread's state.
type chatThreadPosted struct {
	ID      string `json:"id"`
	Seq     int64  `json:"seq"`
	Address string `json:"address"`
	Channel string `json:"channel_name"`
	Kind    string `json:"kind"`
	Waking  string `json:"waking,omitempty"`
}

// writeChatThreadPosted answers with the state, and with the post that changed it, nil for none.
func writeChatThreadPosted(w http.ResponseWriter, view *chatThreadJSON, posted *chatThreadPosted) {
	core.WriteJSON(w, http.StatusOK, struct {
		*chatThreadJSON
		Posted *chatThreadPosted `json:"posted,omitempty"`
	}{view, posted})
}

// chatThreadState is the state of the thread that begins at root, with all that is linked to it.
func chatThreadState(by chatseam.Caller, root string) (*chatThreadJSON, error) {
	first, err := db.GetChatPost(root)
	if err != nil {
		return nil, err
	}
	threads, err := db.ChatThreadsOf([]*db.ChatPost{first})
	if err != nil {
		return nil, err
	}
	t, ok := threads[root]
	if !ok {
		t = db.ChatThread{RootID: root, ChannelID: first.ChannelID}
	}
	view := chatThreadView(t)
	tasks, err := chatThreadTaskViews(by, []*db.ChatPost{first})
	if err != nil {
		return nil, err
	}
	view.Tasks = tasks[root]
	prs, err := chatThreadPRViews(by, []string{root}, tasks)
	view.PRs = prs[root]
	if !by.Here() {
		view.forElsewhere()
	}
	return &view, err
}

// taskboardChatCaller is who asks for a board as the chat knows them, false for whom the chat
// is not: another node, or while it is off.
func taskboardChatCaller(r *http.Request) (chatseam.Caller, bool) {
	if cfg, _ := config.Load(); !cfg.ChatEnabled() {
		return chatseam.Caller{}, false
	}
	by, err := need.Who.CallerOf(r)
	return by, err == nil && by.Here()
}

// stampTaskThreads adds the threads that each task is on, those that the caller can read. A
// board without them is as good, so a failure is logged only.
func stampTaskThreads(r *http.Request, views []core.TaskboardTaskView) {
	by, ok := taskboardChatCaller(r)
	if !ok || len(views) == 0 {
		return
	}
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.ID)
	}
	linked, err := db.GroupTaskThreads(ids)
	if err != nil || len(linked) == 0 {
		if err != nil {
			slog.Warn("taskboard: the tasks' chat threads could not be read", "error", err)
		}
		return
	}
	var roots []string
	for _, its := range linked {
		roots = append(roots, its...)
	}
	posts, err := db.FindChatPosts(roots)
	if err != nil {
		slog.Warn("taskboard: the tasks' chat threads could not be read", "error", err)
		return
	}
	shown, err := chatRefPostViews(r, by, posts)
	if err != nil {
		slog.Warn("taskboard: the tasks' chat threads could not be read", "error", err)
		return
	}
	channels := map[string]string{}
	for _, p := range posts {
		channels[p.ID] = p.ChannelID
	}
	for i := range views {
		for _, root := range linked[views[i].ID] {
			switch t := shown[root].(type) {
			case chatRefPost:
				title := t.Name
				if title == "" {
					title, _, _ = strings.Cut(t.Text, "\n")
				}
				views[i].Threads = append(views[i].Threads, core.TaskboardThreadView{ID: root, Channel: t.Channel.ID, ChannelName: t.Channel.Address, Title: title, Outside: t.Outside && t.Name == "", Done: t.Done})
			case chatRefHead:
				views[i].Threads = append(views[i].Threads, core.TaskboardThreadView{ID: root, Channel: channels[root], Gone: t.Gone})
			}
		}
	}
}

// taskboardNewTaskThread checks the thread that a new task is to be on, before the task is
// made. It answers what is wrong itself.
func taskboardNewTaskThread(w http.ResponseWriter, r *http.Request, thread string) (by chatseam.Caller, post *db.ChatPost, ok bool) {
	by, ok = taskboardChatCaller(r)
	if !ok {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "thread is for a board and a chat on this machine, and the chat must be on")
		return by, nil, false
	}
	post, c, err := resolveChatPost(r, by, thread)
	if err != nil {
		writeChatError(w, err)
		return by, nil, false
	}
	if c.ReadOnly() {
		writeChatError(w, db.ErrChatReadOnly)
		return by, nil, false
	}
	has, err := db.ChatThreadTasks([]string{post.Thread()})
	if err != nil {
		writeChatError(w, err)
		return by, nil, false
	}
	if len(has[post.Thread()]) >= db.ChatThreadTasksMax {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("a thread has at most %d tasks", db.ChatThreadTasksMax))
		return by, nil, false
	}
	return by, post, requireChatPost(w, r, by, c) && requireChatThreadChange(w, r, by, c, post)
}
