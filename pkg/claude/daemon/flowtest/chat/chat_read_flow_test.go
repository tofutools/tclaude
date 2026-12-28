package chat_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: agents write while the operator is away. Opening the channel clears
// what is new, but a question in a thread stays until its thread was opened.
func TestChatRead_ChannelAndThreads(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "one")
	assert.Equal(t, "1 0", h.Unread(main))
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "an answer"})
	asked := h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "and you?", "ask": "operator"})
	h.Say(flowtest.ChatAnn, "@operator look")
	assert.Equal(t, "4 2 threads 1", h.Unread(main))
	assert.Contains(t, h.Call("", http.MethodGet, "/v1/chat/channels", nil).Body.String(),
		`"`+first.ID+`":{"named":1,"read_seq":0,"last_seq":3,"seq":1}`, "the page orders the threads by it, and knows where they are")
	again := h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "@operator, still there?"})
	assert.Equal(t, "5 3 threads 1", h.Read(map[string]any{"post": again.ID, "unread": true}), "what is above was not seen either")
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/posts?post="+again.ID, nil).Code)
	assert.Empty(t, h.Unread("ch:beta/main"))

	changes := db.ChatReadChanges()
	versions, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, "1 2 threads 1", h.Read(map[string]any{"channel": main, "seq": 3}))
	assert.Equal(t, "0 1 threads 1", h.Read(map[string]any{"channel": main, "seq": 4}))
	assert.Equal(t, "0 1 threads 1", h.Read(map[string]any{"channel": main, "seq": 1}), "a late request does no harm")
	assert.Equal(t, changes+2, db.ChatReadChanges())
	after, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, versions, after, "nobody else's channel changed")

	assert.Empty(t, h.Read(map[string]any{"post": asked.ID}))
	h.Send(flowtest.ChatAnn, map[string]any{"thread": first.ID, "body": "more"})
	assert.Equal(t, "1 0", h.Unread(main))
	assert.Empty(t, h.Read(map[string]any{"channel": main}))
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "@operator?"})
	assert.Equal(t, "0 1 threads 1", h.Read(map[string]any{"channel": main}))
	assert.Empty(t, h.Read(map[string]any{"channel": main, "all": true}))
	assert.Equal(t, "0 2 threads 1", h.Read(map[string]any{"post": asked.ID, "unread": true}))
	assert.Equal(t, "5 3 threads 1", h.Read(map[string]any{"post": first.ID, "unread": true}), "what was seen in its thread is not new")

	for _, bad := range []map[string]any{{}, {"channel": main, "post": first.ID}, {"channel": main, "unread": true}, {"post": first.ID, "seq": 1}} {
		assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodPost, "/v1/chat/read", bad).Code, bad)
	}
	assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/read", map[string]any{"post": first.ID}).Code)
}

// Scenario: what never counts, and direct messages, where everything is meant
// for the operator.
func TestChatRead_WhatCounts(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	h.Say(flowtest.ChatAnn, "before")
	h.MustPost("", main, "I was here")
	assert.Empty(t, h.Unread(main), "writing reads what is above")
	gone := h.Say(flowtest.ChatAnn, "oops")
	assert.Equal(t, "1 0", h.Unread(main))
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+gone.ID, nil).Code)
	assert.Empty(t, h.Unread(main))

	p, err := db.GetChatPost(gone.ID)
	require.NoError(t, err)
	notice := func(mentions ...string) {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: p.ChannelID, Author: flowtest.ChatAgentID(t, flowtest.ChatAnn), Body: "tick", Source: "schedule", Mentions: mentions})
		require.NoError(t, err)
	}
	notice()
	assert.Empty(t, h.Unread(main), "an automatic notice")
	notice(db.ChatOperator)
	assert.Equal(t, "1 1", h.Unread(main), "one that names the operator")
	notice(db.ChatEveryone)
	assert.Equal(t, "2 2", h.Unread(main))

	h.MustPost(flowtest.ChatAnn, "dm:operator", "psst")
	assert.Equal(t, "1 1", h.Unread("dm:"+flowtest.ChatAgentID(t, flowtest.ChatAnn)))
	h.MustPost(flowtest.ChatAnn, "dm:bob", "between us")
	rec := h.Call("", http.MethodGet, "/v1/chat/channels?along=1", nil)
	var out struct{ Channels []flowtest.ChatUnreadRow }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	withNews := 0
	for _, c := range out.Channels {
		if c.Unread != nil {
			withNews++
		}
	}
	assert.Equal(t, 2, withNews, "not the one between two agents")

	h.Create(flowtest.ChatAnn, "alpha", "old")
	h.MustPost(flowtest.ChatAnn, "ch:alpha/old", "x")
	assert.Equal(t, "1 0", h.Unread("ch:alpha/old"), "a new channel starts unread")
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/old", map[string]any{"archived": true}))
	rec = h.Call("", http.MethodGet, "/v1/chat/history?channel=ch:alpha/old", nil)
	assert.NotContains(t, rec.Body.String(), `"unread"`, "archived")
}

// Scenario: an answer in a thread that the operator began or wrote in is for them, until
// they open the thread; not one from tclaude itself, and nothing in a thread that they
// closed or left, unless it names them.
func TestChatRead_AnswersInTheOperatorsThreads(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	answer := func(conv, thread, text string) flowtest.ChatSent {
		t.Helper()
		return h.Send(conv, map[string]any{"thread": thread, "body": text})
	}
	state := func(conv, thread string, change map[string]any) {
		t.Helper()
		change["thread"] = thread
		require.Equal(t, http.StatusOK, h.Call(conv, http.MethodPatch, "/v1/chat/threads", change).Code)
	}
	mine := h.Send("", map[string]any{"channel": main, "body": "how far are we?"})
	theirs := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "a plan"})
	answer(flowtest.ChatBob, theirs.ID, "good")
	h.Read(map[string]any{"channel": main})
	assert.Empty(t, h.Unread(main))

	answer(flowtest.ChatAnn, mine.ID, "nearly there")
	last := answer(flowtest.ChatBob, mine.ID, "me too")
	answer(flowtest.ChatBob, theirs.ID, "not for the operator")
	assert.Equal(t, "3 2 threads 1", h.Unread(main))
	assert.Equal(t, "0 2 threads 1", h.Read(map[string]any{"channel": main}), "a look at the channel is not one at the thread")
	assert.Empty(t, h.Read(map[string]any{"post": last.ID}))

	answer("", theirs.ID, "I take part")
	assert.Empty(t, h.Unread(main), "what was above is not for them")
	last = answer(flowtest.ChatBob, theirs.ID, "then this is")
	assert.Equal(t, "1 1 threads 1", h.Unread(main))
	h.Read(map[string]any{"channel": main})
	h.Read(map[string]any{"post": last.ID})

	p, err := db.GetChatPost(mine.ID)
	require.NoError(t, err)
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: p.ChannelID, ReplyTo: mine.ID, Author: flowtest.ChatAgentID(t, flowtest.ChatAnn), Body: "tick", Source: "schedule"})
	require.NoError(t, err)
	assert.Empty(t, h.Unread(main), "an automatic notice")

	state("", mine.ID, map[string]any{"done": true})
	answer(flowtest.ChatAnn, mine.ID, "one more thing")
	assert.Equal(t, "0 0", h.Unread(main), "they closed it: chat_done_read_flow_test.go")
	h.Send(flowtest.ChatBob, map[string]any{"thread": mine.ID, "body": "wrapped up", "done": true})
	assert.Equal(t, "0 0", h.Unread(main), "and it stays closed")
	answer(flowtest.ChatAnn, mine.ID, "@operator really")
	assert.Equal(t, "0 0", h.Unread(main))
	h.Read(map[string]any{"channel": main, "all": true})
	state(flowtest.ChatAnn, mine.ID, map[string]any{"done": false})
	answer(flowtest.ChatAnn, mine.ID, "open again")
	assert.Equal(t, "1 1 threads 1", h.Unread(main))
	h.Send("", map[string]any{"thread": mine.ID, "body": "thanks", "done": true})
	answer(flowtest.ChatAnn, mine.ID, "bye")
	assert.Equal(t, "0 0", h.Unread(main), "closed with an answer")
	answer("", mine.ID, "one more question")
	answer(flowtest.ChatAnn, mine.ID, "yes?")
	assert.Equal(t, "0 0", h.Unread(main), "it is still done")
	state("", mine.ID, map[string]any{"done": false})
	assert.Equal(t, "1 1 threads 1", h.Unread(main), "they wrote there again, and it is open")
	h.Read(map[string]any{"channel": main, "all": true})

	state(flowtest.ChatAnn, theirs.ID, map[string]any{"done": true})
	answer(flowtest.ChatAnn, theirs.ID, "closed by somebody else")
	assert.Equal(t, "0 0", h.Unread(main))
	state(flowtest.ChatAnn, theirs.ID, map[string]any{"done": false})
	assert.Equal(t, "1 1 threads 1", h.Unread(main))
	state("", theirs.ID, map[string]any{"follow": false})
	answer(flowtest.ChatAnn, theirs.ID, "they do not follow it")
	assert.Empty(t, h.Unread(main))
	state("", theirs.ID, map[string]any{"follow": true})
	assert.Equal(t, "1 0", h.Unread(main), "what came meanwhile is new, and not for them")
	answer(flowtest.ChatAnn, theirs.ID, "again")
	assert.Equal(t, "2 1 threads 1", h.Unread(main))
}
