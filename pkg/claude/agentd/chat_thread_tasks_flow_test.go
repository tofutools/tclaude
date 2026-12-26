package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// threadTasks are the tasks of the thread that begins with that post, as conv sees them.
func (h *chatFlow) threadTasks(conv, thread string) []chatRefSeen {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		First struct{ State struct{ Tasks []chatRefSeen } }
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.First.State.Tasks
}

// Scenario: a task is made out of a thread and another linked to it. The thread shows both as
// the board has them, without a post and without waking anybody; the task shows the thread.
func TestChatThreadTasks_BothWays(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "please move the button\nit is on the wrong side")
	made := h.boardTask(map[string]any{"title": "Move the button", "stage": "next", "thread": first.ID})
	other := h.boardTask(map[string]any{"title": "Tell the docs"})
	link := func(conv string, body map[string]any) int {
		body["thread"] = first.ID
		return h.call(conv, http.MethodPatch, "/v1/chat/threads", body).Code
	}
	version := func() int64 {
		c, err := db.GetChatChannel(mustChatPost(t, first.ID).ChannelID)
		require.NoError(t, err)
		return c.Version
	}
	before, mails := version(), len(inboxOf(t, chatAnn))
	require.Equal(t, http.StatusOK, link(chatBob, map[string]any{"link_task": other}))
	assert.Greater(t, version(), before, "open pages read the post again")
	before = version()
	require.Equal(t, http.StatusOK, link(chatBob, map[string]any{"link_task": other}))
	assert.Equal(t, before, version(), "it has it already")

	names := func(tasks []chatRefSeen) (out []string) {
		for _, k := range tasks {
			out = append(out, k.Title+": "+k.StageName)
		}
		return out
	}
	assert.Equal(t, []string{"Move the button: Next", "Tell the docs: Idea"}, names(h.threadTasks(chatAnn, first.ID)))
	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/taskboard/tasks/"+made+"/status", map[string]any{"status": "done"}).Code)
	assert.Equal(t, []string{"Move the button: Done", "Tell the docs: Idea"}, names(h.threadTasks("", first.ID)))
	assert.Len(t, inboxOf(t, chatAnn), mails)
	assert.Empty(t, h.waiting("", ""))
	assert.Equal(t, "open", h.state(first.ID))

	for _, conv := range []string{"", chatBob} {
		rec := h.call(conv, http.MethodGet, "/v1/taskboard/tasks/"+made, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var task struct {
			Threads []struct {
				ID, Title   string
				ChannelName string `json:"channel_name"`
			}
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &task))
		require.Len(t, task.Threads, 1)
		assert.Equal(t, []string{first.ID, "please move the button", "ch:alpha/main"}, []string{task.Threads[0].ID, task.Threads[0].Title, task.Threads[0].ChannelName})
	}

	out, errs, rc := h.cli(chatBob, "thread", first.ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "2 tasks, 1 done")
	assert.Contains(t, out, "Tasks:\n  "+made+"  Move the button  Done")
	out, errs, rc = h.cli(chatBob, "task", "rm", first.ID, other)
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, other)
	out, _, _ = h.cli(chatBob, "thread", first.ID)
	assert.Contains(t, out, "All of them are done.")
}

// Scenario: who may link what, and who sees what of it.
func TestChatThreadTasks_Access(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "a plan")
	link := func(conv, thread, field, task string) int {
		return h.call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": thread, field: task}).Code
	}
	rec := h.call("", http.MethodPost, "/v1/groups/beta/taskboard/tasks", map[string]any{"title": "secret plan"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var beta struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &beta))
	assert.Equal(t, http.StatusNotFound, link(chatAnn, first.ID, "link_task", beta.ID), "a board that Ann cannot read")
	assert.Equal(t, http.StatusNotFound, link(chatAnn, first.ID, "link_task", "tk_00000000"))
	require.Equal(t, http.StatusOK, link("", first.ID, "link_task", beta.ID))
	assert.Equal(t, []chatRefSeen{{ID: beta.ID, Hidden: true}}, h.threadTasks(chatAnn, first.ID))
	assert.Equal(t, "secret plan", h.threadTasks("", first.ID)[0].Title)
	shown := h.call(chatEve, http.MethodGet, "/v1/taskboard/tasks/"+beta.ID, nil)
	require.Equal(t, http.StatusOK, shown.Code, shown.Body.String())
	assert.NotContains(t, shown.Body.String(), first.ID, "a thread that Eve cannot read")
	history := h.call(chatEve, http.MethodGet, "/v1/taskboard/tasks/"+beta.ID+"/activity", nil)
	require.Equal(t, http.StatusOK, history.Code, history.Body.String())
	assert.Contains(t, history.Body.String(), "linked to a chat thread")
	assert.NotContains(t, history.Body.String(), first.ID)

	assert.NotEqual(t, http.StatusOK, link(chatEve, first.ID, "link_task", beta.ID), "a channel that Eve cannot post in")
	assert.Equal(t, http.StatusOK, link(chatAnn, first.ID, "unlink_task", beta.ID))
	assert.Empty(t, h.threadTasks("", first.ID))

	count := func() int {
		tasks, err := db.GroupTaskTitles([]int64{mustGroup(t, "beta")})
		require.NoError(t, err)
		return len(tasks)
	}
	had := count()
	assert.NotEqual(t, http.StatusCreated, h.call("", http.MethodPost, "/v1/groups/beta/taskboard/tasks",
		map[string]any{"title": "x", "thread": "po_000000000000"}).Code)
	assert.Equal(t, had, count(), "no task without its thread")

	full := h.say(chatAnn, "much to do")
	for i := range db.ChatThreadTasksMax {
		_, err := db.SetChatThreadTask(full.ID, fmt.Sprintf("tk_%08x", i), db.ChatOperator, true)
		require.NoError(t, err)
	}
	alpha, err := db.GroupTaskTitles([]int64{mustGroup(t, "alpha")})
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodPost, "/v1/groups/alpha/taskboard/tasks",
		map[string]any{"title": "one more", "thread": full.ID}).Code)
	after, err := db.GroupTaskTitles([]int64{mustGroup(t, "alpha")})
	require.NoError(t, err)
	assert.Len(t, after, len(alpha), "refused before the task is made")

	// A task that is gone from its board leaves its line, which says so.
	gone := h.boardTask(map[string]any{"title": "old", "thread": first.ID})
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`DELETE FROM group_tasks WHERE id = ?`, gone)
	require.NoError(t, err)
	assert.Equal(t, []chatRefSeen{{ID: gone, Gone: "deleted"}}, h.threadTasks(chatAnn, first.ID))
}

func mustGroup(t *testing.T, name string) int64 {
	t.Helper()
	g, err := db.GetAgentGroupByName(name)
	require.NoError(t, err)
	return g.ID
}

func mustChatPost(t *testing.T, id string) *db.ChatPost {
	t.Helper()
	p, err := db.GetChatPost(id)
	require.NoError(t, err)
	return p
}
