package chat_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: what an agent has read as mail is not new in the chat. Its mark never goes
// past a direct message that it has not read, in whichever order it reads.
func TestChatRead_WhatWasReadAsMailIsNotNew(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	read := func(m *db.AgentMessage) {
		t.Helper()
		rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/messages/"+strconv.FormatInt(m.ID, 10), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	for _, text := range []string{"one", "two", "three"} {
		h.MustPost(flowtest.ChatBob, "dm:ann", text)
	}
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, 3)
	assert.Equal(t, 3, h.NewFor(flowtest.ChatAnn)["direct"].Named)

	read(mail[1])
	got := h.NewFor(flowtest.ChatAnn)["direct"]
	assert.Equal(t, 2, got.Named)
	assert.Equal(t, 2, got.Posts)
	assert.Zero(t, got.ReadSeq, "the one before it is not read")
	read(mail[2])
	got = h.NewFor(flowtest.ChatAnn)["direct"]
	assert.Equal(t, 1, got.Named)
	assert.EqualValues(t, 2, got.ReadSeq)
	read(mail[0])
	assert.Equal(t, db.ChatUnread{ReadSeq: 3, Threads: map[string]db.ChatUnreadThread{}}, h.NewFor(flowtest.ChatAnn)["direct"])

	// An answer is read with its thread.
	mine, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "well?"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": mine.ID, "body": "yes"})
	assert.Contains(t, h.NewFor(flowtest.ChatAnn)["direct"].Threads, mine.ID)
	read(flowtest.InboxOf(t, flowtest.ChatAnn)[0])
	assert.Equal(t, db.ChatUnread{ReadSeq: 5, Threads: map[string]db.ChatUnreadThread{}}, h.NewFor(flowtest.ChatAnn)["direct"])

	// In a group's channel only that post is read: the agent saw none of the others.
	h.MustPost(flowtest.ChatBob, "ch:alpha", "by the way")
	h.MustPost(flowtest.ChatBob, "ch:alpha", "@ann look")
	got = h.NewFor(flowtest.ChatAnn)["main"]
	assert.Equal(t, 1, got.Named)
	assert.Equal(t, 2, got.Posts)
	read(flowtest.InboxOf(t, flowtest.ChatAnn)[0])
	got = h.NewFor(flowtest.ChatAnn)["main"]
	assert.Zero(t, got.Named)
	assert.Equal(t, 1, got.Posts)
	assert.Zero(t, got.ReadSeq)
}

// Scenario: an agent opens the direct channel, which does not show the answers in a
// thread. It reads the next answer as mail: the one before it is still new.
func TestChatRead_AnswerThatHistoryDidNotShow(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "well?"})
	answer := func(text string) *db.AgentMessage {
		t.Helper()
		// By mail, so that each answer is a message of its own.
		mail := flowtest.InboxOf(t, flowtest.ChatBob)[0]
		rec := h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+strconv.FormatInt(mail.ID, 10)+"/reply", map[string]any{"body": text})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return flowtest.InboxOf(t, flowtest.ChatAnn)[0]
	}
	first := answer("no")
	h.History(flowtest.ChatAnn, "channel=dm:bob")
	assert.Equal(t, 1, h.NewFor(flowtest.ChatAnn)["direct"].Named)
	second := answer("or yes")
	require.NotEqual(t, first.ID, second.ID)
	require.NoError(t, db.MarkAgentMessageRead(second.ID))
	got := h.NewFor(flowtest.ChatAnn)["direct"]
	assert.Equal(t, 1, got.Named, "the first answer was never shown")
	assert.Contains(t, got.Threads, root.ID)
	require.NoError(t, db.MarkAgentMessageRead(first.ID))
	assert.Zero(t, h.NewFor(flowtest.ChatAnn)["direct"].Named)
}

// Scenario: one message stays unread while many after it are read. When it is read at
// last, nothing is new, and the mark catches up in steps.
func TestChatRead_MarkCatchesUpInSteps(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatBob, "dm:ann", "first")
	first := flowtest.InboxOf(t, flowtest.ChatAnn)[0]
	next := func() {
		t.Helper()
		h.MustPost(flowtest.ChatBob, "dm:ann", "next")
		require.NoError(t, db.MarkAgentMessageRead(flowtest.InboxOf(t, flowtest.ChatAnn)[0].ID))
	}
	for range 70 {
		next()
	}
	got := h.NewFor(flowtest.ChatAnn)["direct"]
	assert.Equal(t, 1, got.Named)
	assert.Zero(t, got.ReadSeq)
	require.NoError(t, db.MarkAgentMessageRead(first.ID))
	got = h.NewFor(flowtest.ChatAnn)["direct"]
	assert.Zero(t, got.Named)
	assert.EqualValues(t, 50, got.ReadSeq)
	next()
	got = h.NewFor(flowtest.ChatAnn)["direct"]
	assert.Zero(t, got.Posts)
	assert.EqualValues(t, 72, got.ReadSeq)
}
