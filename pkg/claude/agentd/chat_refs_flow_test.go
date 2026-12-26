package agentd_test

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
)

type chatRefSeen struct {
	Kind      string
	ID        string
	Hidden    bool
	Gone      string
	Text      string
	Replies   int
	Done      bool
	Title     string
	Name      string
	StageName string `json:"stage_name"`
	Blocked   string
	Brief     string
	Assignee  struct{ Name string }
	PR        struct{ Number int }
	Channel   struct{ Address string }
	File      *struct{ Filename string }
}

func (h *chatFlow) refs(conv string, ids ...string) map[string]chatRefSeen {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/refs?ids="+strings.Join(ids, ","), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Refs map[string]chatRefSeen }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Refs
}

func (h *chatFlow) boardTask(body map[string]any) string {
	h.t.Helper()
	rec := h.call("", http.MethodPost, "/v1/groups/alpha/taskboard/tasks", body)
	require.Equal(h.t, http.StatusCreated, rec.Code, rec.Body.String())
	var out struct{ ID string }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(h.t, out.ID, rec.Body.String())
	return out.ID
}

// Scenario: what ids stand for, for the operator, a member and somebody from elsewhere, who
// gets the same answer for all of it as for ids of nothing.
func TestChatRefs_WhatEachReaderSees(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "This is how mute will look")
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "nice", "done": true})
	gone := h.say(chatAnn, "oops")
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+gone.ID, nil).Code)
	task := h.boardTask(map[string]any{"title": "Chat: mute", "body": "For good and for a time", "ref": "https://github.com/tofutools/tclaude/pull/4723"})
	ann := chatAgentID(t, chatAnn)
	var post struct {
		First struct {
			ChannelID string `json:"channel_id"`
		}
	}
	require.NoError(t, json.Unmarshal(h.call("", http.MethodGet, "/v1/chat/threads?post="+first.ID, nil).Body.Bytes(), &post))
	channel := post.First.ChannelID
	between := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "between us"})
	ids := []string{first.ID, gone.ID, task, channel, ann, ann[:12], between.ID}

	for _, conv := range []string{"", chatBob} {
		seen := h.refs(conv, ids...)
		p := seen[first.ID]
		assert.Equal(t, []any{"post", "This is how mute will look", 1, true, "ch:alpha/main"}, []any{p.Kind, p.Text, p.Replies, p.Done, p.Channel.Address})
		assert.Equal(t, chatRefSeen{Kind: "post", ID: gone.ID, Gone: "deleted"}, seen[gone.ID])
		k := seen[task]
		assert.Equal(t, []any{"task", "Chat: mute", "For good and for a time", 4723}, []any{k.Kind, k.Title, k.Brief, k.PR.Number})
		assert.Equal(t, "channel", seen[channel].Kind)
		assert.Equal(t, "ann", seen[ann].Name)
		assert.Equal(t, ann, seen[ann[:12]].ID, "a shortened id is answered with the whole one")
		assert.Equal(t, "between us", seen[between.ID].Text)
	}
	ids = append(ids, "po_000000000000", "tk_00000000", "ch_00000000", "agt_00000000", "nonsense")
	for id, ref := range h.refs(chatEve, ids...) {
		assert.Equal(t, chatRefSeen{ID: id, Hidden: true}, ref)
	}
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodGet, "/v1/chat/refs?ids=", nil).Code)
}

// Scenario: a task moves on the board. Its words change, and an open page is told which.
func TestChatRefs_TasksAreLive(t *testing.T) {
	h := newChatFlow(t)
	task := h.boardTask(map[string]any{"title": "Chat: mute", "stage": "next"})
	_, address := chatLiveServer(t)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(address, "http")+"/api/chat/live", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	assert.Equal(t, "Next", h.refs("", task)[task].StageName)
	h.say(chatAnn, "so that the connection has begun")
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(20*time.Second)))
	var m struct {
		Tasks    []string
		AllTasks bool `json:"all_tasks"`
	}
	require.NoError(t, ws.ReadJSON(&m))
	assert.True(t, m.AllTasks, "a page that comes back asks for all of its tasks again")

	rec := h.call("", http.MethodPost, "/v1/taskboard/tasks/"+task+"/status", map[string]any{"status": "blocked", "reason": "waits for CI"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for len(m.Tasks) == 0 {
		require.NoError(t, ws.ReadJSON(&m), "the task that changed")
	}
	assert.Equal(t, []string{task}, m.Tasks)
	assert.Equal(t, "waits for CI", h.refs("", task)[task].Blocked)
	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/taskboard/tasks/"+task+"/status", map[string]any{"status": "done"}).Code)
	assert.Equal(t, "Done", h.refs("", task)[task].StageName)
}

// Scenario: a writer looks for something to link, and a reader of the command sees what it is.
func TestChatRefs_FindAndTheCommand(t *testing.T) {
	h := newChatFlow(t)
	task := h.boardTask(map[string]any{"title": "Chat: mute a channel"})
	first := h.say(chatAnn, "How should a muted channel look?")
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "a channel in grey"})
	find := func(conv, words string, more ...string) []string {
		t.Helper()
		rec := h.call(conv, http.MethodGet, "/v1/chat/refs?find="+url.QueryEscape(words)+strings.Join(more, ""), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct{ Things []chatRefSeen }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		ids := []string{}
		for _, thing := range out.Things {
			ids = append(ids, thing.ID)
		}
		return ids
	}
	assert.ElementsMatch(t, []string{task, first.ID}, find("", "channel"), "answers are not threads")
	assert.ElementsMatch(t, []string{task, first.ID}, find(chatBob, "channel"))
	assert.Empty(t, find(chatEve, "channel"))
	assert.Equal(t, []string{task}, find("", "mute chat"))
	h.say(chatAnn, "A channel that is newer than the task")
	assert.NotContains(t, find("", "channel", "&limit=1"), task)
	assert.Equal(t, []string{task}, find("", "channel", "&limit=1&kind=task"), "newer threads take no place from it")
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodGet, "/v1/chat/refs?find=x&kind=post", nil).Code)

	h.say(chatAnn, "see [the question]("+first.ID+") and "+task+", not `agt_00000000` or po_000000000000")
	out, errs, rc := h.cli(chatBob, "history", "ch:alpha/main", "-n", "1")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Named here:\n  "+first.ID+"  post by ann")
	assert.Contains(t, out, "How should a muted channel look?")
	assert.Contains(t, out, task+"  task: Chat: mute a channel (")
	assert.NotContains(t, out, "\n  po_000000000000", "nothing is said of what is not there")
}
