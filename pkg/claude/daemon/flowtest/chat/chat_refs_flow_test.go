package chat_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: what ids stand for, for the operator, a member and somebody from elsewhere, who
// gets the same answer for all of it as for ids of nothing.
func TestChatRefs_WhatEachReaderSees(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "This is how mute will look")
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "nice", "done": true})
	gone := h.Say(flowtest.ChatAnn, "oops")
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+gone.ID, nil).Code)
	task := h.BoardTask(map[string]any{"title": "Chat: mute", "body": "For good and for a time", "ref": "https://github.com/tofutools/tclaude/pull/4723"})
	ann := flowtest.ChatAgentID(t, flowtest.ChatAnn)
	var post struct {
		First struct {
			ChannelID string `json:"channel_id"`
		}
	}
	require.NoError(t, json.Unmarshal(h.Call("", http.MethodGet, "/v1/chat/threads?post="+first.ID, nil).Body.Bytes(), &post))
	channel := post.First.ChannelID
	between := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "between us"})
	ids := []string{first.ID, gone.ID, task, channel, ann, ann[:12], between.ID}

	for _, conv := range []string{"", flowtest.ChatBob} {
		seen := h.Refs(conv, ids...)
		p := seen[first.ID]
		assert.Equal(t, []any{"post", "This is how mute will look", 1, true, "ch:alpha/main"}, []any{p.Kind, p.Text, p.Replies, p.Done, p.Channel.Address})
		assert.Equal(t, flowtest.ChatRefSeen{Kind: "post", ID: gone.ID, Gone: "deleted"}, seen[gone.ID])
		k := seen[task]
		assert.Equal(t, []any{"task", "Chat: mute", "For good and for a time", 4723}, []any{k.Kind, k.Title, k.Brief, k.PR.Number})
		assert.Equal(t, "channel", seen[channel].Kind)
		assert.Equal(t, "ann", seen[ann].Name)
		assert.Equal(t, ann, seen[ann[:12]].ID, "a shortened id is answered with the whole one")
		assert.Equal(t, "between us", seen[between.ID].Text)
	}
	ids = append(ids, "po_000000000000", "tk_00000000", "ch_00000000", "agt_00000000", "nonsense")
	for id, ref := range h.Refs(flowtest.ChatEve, ids...) {
		assert.Equal(t, flowtest.ChatRefSeen{ID: id, Hidden: true}, ref)
	}
	assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodGet, "/v1/chat/refs?ids=", nil).Code)
}

// Scenario: a task moves on the board. Its words change, and an open page is told which.
func TestChatRefs_TasksAreLive(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	task := h.BoardTask(map[string]any{"title": "Chat: mute", "stage": "next"})
	_, address := chatLiveServer(t)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(address, "http")+"/api/chat/live", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	assert.Equal(t, "Next", h.Refs("", task)[task].StageName)
	h.Say(flowtest.ChatAnn, "so that the connection has begun")
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(20*time.Second)))
	var m struct {
		Tasks    []string
		AllTasks bool `json:"all_tasks"`
	}
	require.NoError(t, ws.ReadJSON(&m))
	assert.True(t, m.AllTasks, "a page that comes back asks for all of its tasks again")

	rec := h.Call("", http.MethodPost, "/v1/taskboard/tasks/"+task+"/status", map[string]any{"status": "blocked", "reason": "waits for CI"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for len(m.Tasks) == 0 {
		require.NoError(t, ws.ReadJSON(&m), "the task that changed")
	}
	assert.Equal(t, []string{task}, m.Tasks)
	assert.Equal(t, "waits for CI", h.Refs("", task)[task].Blocked)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/taskboard/tasks/"+task+"/status", map[string]any{"status": "done"}).Code)
	assert.Equal(t, "Done", h.Refs("", task)[task].StageName)
}

// Scenario: a writer looks for something to link, and a reader of the command sees what it is.
func TestChatRefs_FindAndTheCommand(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	task := h.BoardTask(map[string]any{"title": "Chat: mute a channel"})
	first := h.Say(flowtest.ChatAnn, "How should a muted channel look?")
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "a channel in grey"})
	find := func(conv, words string, more ...string) []string {
		t.Helper()
		rec := h.Call(conv, http.MethodGet, "/v1/chat/refs?find="+url.QueryEscape(words)+strings.Join(more, ""), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct{ Things []flowtest.ChatRefSeen }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		ids := []string{}
		for _, thing := range out.Things {
			ids = append(ids, thing.ID)
		}
		return ids
	}
	assert.ElementsMatch(t, []string{task, first.ID}, find("", "channel"), "answers are not threads")
	assert.ElementsMatch(t, []string{task, first.ID}, find(flowtest.ChatBob, "channel"))
	assert.Empty(t, find(flowtest.ChatEve, "channel"))
	assert.Equal(t, []string{task}, find("", "mute chat"))
	h.Say(flowtest.ChatAnn, "A channel that is newer than the task")
	assert.NotContains(t, find("", "channel", "&limit=1"), task)
	assert.Equal(t, []string{task}, find("", "channel", "&limit=1&kind=task"), "newer threads take no place from it")
	assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodGet, "/v1/chat/refs?find=x&kind=post", nil).Code)

	h.Say(flowtest.ChatAnn, "see [the question]("+first.ID+") and "+task+", not `agt_00000000` or po_000000000000")
	out, errs, rc := h.Cli(flowtest.ChatBob, "history", "ch:alpha/main", "-n", "1")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Named here:\n  "+first.ID+"  post by ann")
	assert.Contains(t, out, "How should a muted channel look?")
	assert.Contains(t, out, task+"  task: Chat: mute a channel (")
	assert.NotContains(t, out, "\n  po_000000000000", "nothing is said of what is not there")
}
