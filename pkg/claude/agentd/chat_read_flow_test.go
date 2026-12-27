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

type chatUnreadRow struct {
	Address string
	LastSeq int64  `json:"last_seq"`
	ReadSeq *int64 `json:"read_seq"`
	Unread  *struct {
		Posts, Named int
		Threads      map[string]struct{ Named int }
	}
}

// numbers are the row's as "posts named", with "threads" behind when some name
// the operator; "" when nothing is new.
func (r chatUnreadRow) numbers() string {
	if r.Unread == nil {
		return ""
	}
	out := fmt.Sprintf("%d %d", r.Unread.Posts, r.Unread.Named)
	if n := len(r.Unread.Threads); n > 0 {
		out += fmt.Sprintf(" threads %d", n)
	}
	return out
}

func (h *chatFlow) unread(address string) string {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/channels", nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Channels []chatUnreadRow }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, c := range out.Channels {
		if c.Address == address {
			require.NotNil(h.t, c.ReadSeq)
			return c.numbers()
		}
	}
	h.t.Fatal("no channel " + address)
	return ""
}

// read marks something read, and returns the row's numbers.
func (h *chatFlow) read(body map[string]any) string {
	h.t.Helper()
	rec := h.call("", http.MethodPost, "/v1/chat/read", body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Channel chatUnreadRow }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Channel.numbers()
}

// Scenario: agents write while the operator is away. Opening the channel clears
// what is new, but a question in a thread stays until its thread was opened.
func TestChatRead_ChannelAndThreads(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	first := h.say(chatAnn, "one")
	assert.Equal(t, "1 0", h.unread(main))
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "an answer"})
	asked := h.send(chatBob, map[string]any{"thread": first.ID, "body": "and you?", "ask": "operator"})
	h.say(chatAnn, "@operator look")
	assert.Equal(t, "4 2 threads 1", h.unread(main))
	assert.Contains(t, h.call("", http.MethodGet, "/v1/chat/channels", nil).Body.String(),
		`"`+first.ID+`":{"named":1,"read_seq":0,"last_seq":3,"seq":1}`, "the page orders the threads by it, and knows where they are")
	again := h.send(chatBob, map[string]any{"thread": first.ID, "body": "@operator, still there?"})
	assert.Equal(t, "5 3 threads 1", h.read(map[string]any{"post": again.ID, "unread": true}), "what is above was not seen either")
	require.Equal(t, http.StatusOK, h.call(chatBob, http.MethodDelete, "/v1/chat/posts?post="+again.ID, nil).Code)
	assert.Empty(t, h.unread("ch:beta/main"))

	changes := db.ChatReadChanges()
	versions, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, "1 2 threads 1", h.read(map[string]any{"channel": main, "seq": 3}))
	assert.Equal(t, "0 1 threads 1", h.read(map[string]any{"channel": main, "seq": 4}))
	assert.Equal(t, "0 1 threads 1", h.read(map[string]any{"channel": main, "seq": 1}), "a late request does no harm")
	assert.Equal(t, changes+2, db.ChatReadChanges())
	after, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, versions, after, "nobody else's channel changed")

	assert.Empty(t, h.read(map[string]any{"post": asked.ID}))
	h.send(chatAnn, map[string]any{"thread": first.ID, "body": "more"})
	assert.Equal(t, "1 0", h.unread(main))
	assert.Empty(t, h.read(map[string]any{"channel": main}))
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "@operator?"})
	assert.Equal(t, "0 1 threads 1", h.read(map[string]any{"channel": main}))
	assert.Empty(t, h.read(map[string]any{"channel": main, "all": true}))
	assert.Equal(t, "0 2 threads 1", h.read(map[string]any{"post": asked.ID, "unread": true}))
	assert.Equal(t, "5 3 threads 1", h.read(map[string]any{"post": first.ID, "unread": true}), "what was seen in its thread is not new")

	for _, bad := range []map[string]any{{}, {"channel": main, "post": first.ID}, {"channel": main, "unread": true}, {"post": first.ID, "seq": 1}} {
		assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodPost, "/v1/chat/read", bad).Code, bad)
	}
	assert.Equal(t, http.StatusBadRequest, h.call(chatAnn, http.MethodPost, "/v1/chat/read", map[string]any{"post": first.ID}).Code)
}

// Scenario: what never counts, and direct messages, where everything is meant
// for the operator.
func TestChatRead_WhatCounts(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	h.say(chatAnn, "before")
	h.mustPost("", main, "I was here")
	assert.Empty(t, h.unread(main), "writing reads what is above")
	gone := h.say(chatAnn, "oops")
	assert.Equal(t, "1 0", h.unread(main))
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+gone.ID, nil).Code)
	assert.Empty(t, h.unread(main))

	p, err := db.GetChatPost(gone.ID)
	require.NoError(t, err)
	notice := func(mentions ...string) {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: p.ChannelID, Author: chatAgentID(t, chatAnn), Body: "tick", Source: "schedule", Mentions: mentions})
		require.NoError(t, err)
	}
	notice()
	assert.Empty(t, h.unread(main), "an automatic notice")
	notice(db.ChatOperator)
	assert.Equal(t, "1 1", h.unread(main), "one that names the operator")
	notice(db.ChatEveryone)
	assert.Equal(t, "2 2", h.unread(main))

	h.mustPost(chatAnn, "dm:operator", "psst")
	assert.Equal(t, "1 1", h.unread("dm:"+chatAgentID(t, chatAnn)))
	h.mustPost(chatAnn, "dm:bob", "between us")
	rec := h.call("", http.MethodGet, "/v1/chat/channels?along=1", nil)
	var out struct{ Channels []chatUnreadRow }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	withNews := 0
	for _, c := range out.Channels {
		if c.Unread != nil {
			withNews++
		}
	}
	assert.Equal(t, 2, withNews, "not the one between two agents")

	h.create(chatAnn, "alpha", "old")
	h.mustPost(chatAnn, "ch:alpha/old", "x")
	assert.Equal(t, "1 0", h.unread("ch:alpha/old"), "a new channel starts unread")
	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/old", map[string]any{"archived": true}))
	rec = h.call("", http.MethodGet, "/v1/chat/history?channel=ch:alpha/old", nil)
	assert.NotContains(t, rec.Body.String(), `"unread"`, "archived")
}

// Scenario: an answer in a thread that the operator began or wrote in is for them, until
// they open the thread; not one from tclaude itself, and nothing in a thread that they
// closed or left, unless it names them.
func TestChatRead_AnswersInTheOperatorsThreads(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	answer := func(conv, thread, text string) chatSent {
		t.Helper()
		return h.send(conv, map[string]any{"thread": thread, "body": text})
	}
	state := func(conv, thread string, change map[string]any) {
		t.Helper()
		change["thread"] = thread
		require.Equal(t, http.StatusOK, h.call(conv, http.MethodPatch, "/v1/chat/threads", change).Code)
	}
	mine := h.send("", map[string]any{"channel": main, "body": "how far are we?"})
	theirs := h.send(chatAnn, map[string]any{"channel": main, "body": "a plan"})
	answer(chatBob, theirs.ID, "good")
	h.read(map[string]any{"channel": main})
	assert.Empty(t, h.unread(main))

	answer(chatAnn, mine.ID, "nearly there")
	last := answer(chatBob, mine.ID, "me too")
	answer(chatBob, theirs.ID, "not for the operator")
	assert.Equal(t, "3 2 threads 1", h.unread(main))
	assert.Equal(t, "0 2 threads 1", h.read(map[string]any{"channel": main}), "a look at the channel is not one at the thread")
	assert.Empty(t, h.read(map[string]any{"post": last.ID}))

	answer("", theirs.ID, "I take part")
	assert.Empty(t, h.unread(main), "what was above is not for them")
	last = answer(chatBob, theirs.ID, "then this is")
	assert.Equal(t, "1 1 threads 1", h.unread(main))
	h.read(map[string]any{"channel": main})
	h.read(map[string]any{"post": last.ID})

	p, err := db.GetChatPost(mine.ID)
	require.NoError(t, err)
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: p.ChannelID, ReplyTo: mine.ID, Author: chatAgentID(t, chatAnn), Body: "tick", Source: "schedule"})
	require.NoError(t, err)
	assert.Empty(t, h.unread(main), "an automatic notice")

	state("", mine.ID, map[string]any{"done": true})
	answer(chatAnn, mine.ID, "one more thing")
	assert.Equal(t, "0 0", h.unread(main), "they closed it: chat_done_read_flow_test.go")
	h.send(chatBob, map[string]any{"thread": mine.ID, "body": "wrapped up", "done": true})
	assert.Equal(t, "0 0", h.unread(main), "and it stays closed")
	answer(chatAnn, mine.ID, "@operator really")
	assert.Equal(t, "0 0", h.unread(main))
	h.read(map[string]any{"channel": main, "all": true})
	state(chatAnn, mine.ID, map[string]any{"done": false})
	answer(chatAnn, mine.ID, "open again")
	assert.Equal(t, "1 1 threads 1", h.unread(main))
	h.send("", map[string]any{"thread": mine.ID, "body": "thanks", "done": true})
	answer(chatAnn, mine.ID, "bye")
	assert.Equal(t, "0 0", h.unread(main), "closed with an answer")
	answer("", mine.ID, "one more question")
	answer(chatAnn, mine.ID, "yes?")
	assert.Equal(t, "0 0", h.unread(main), "it is still done")
	state("", mine.ID, map[string]any{"done": false})
	assert.Equal(t, "1 1 threads 1", h.unread(main), "they wrote there again, and it is open")
	h.read(map[string]any{"channel": main, "all": true})

	state(chatAnn, theirs.ID, map[string]any{"done": true})
	answer(chatAnn, theirs.ID, "closed by somebody else")
	assert.Equal(t, "0 0", h.unread(main))
	state(chatAnn, theirs.ID, map[string]any{"done": false})
	assert.Equal(t, "1 1 threads 1", h.unread(main))
	state("", theirs.ID, map[string]any{"follow": false})
	answer(chatAnn, theirs.ID, "they do not follow it")
	assert.Empty(t, h.unread(main))
	state("", theirs.ID, map[string]any{"follow": true})
	assert.Equal(t, "1 0", h.unread(main), "what came meanwhile is new, and not for them")
	answer(chatAnn, theirs.ID, "again")
	assert.Equal(t, "2 1 threads 1", h.unread(main))
}
