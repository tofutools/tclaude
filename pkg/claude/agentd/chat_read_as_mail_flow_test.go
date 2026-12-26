package agentd_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// newFor returns what is new for the agent in its channels, by the channel's kind.
func (h *chatFlow) newFor(conv string) map[string]db.ChatUnread {
	h.t.Helper()
	all, err := db.ChatUnreadOf(chatAgentID(h.t, conv), nil)
	require.NoError(h.t, err)
	out := map[string]db.ChatUnread{}
	for id, u := range all {
		c, err := db.GetChatChannel(id)
		require.NoError(h.t, err)
		out[c.Kind] = *u
	}
	return out
}

// Scenario: what an agent has read as mail is not new in the chat. Its mark never goes
// past a direct message that it has not read, in whichever order it reads.
func TestChatRead_WhatWasReadAsMailIsNotNew(t *testing.T) {
	h := newChatFlow(t)
	read := func(m *db.AgentMessage) {
		t.Helper()
		rec := h.call(chatAnn, http.MethodGet, "/v1/messages/"+strconv.FormatInt(m.ID, 10), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	for _, text := range []string{"one", "two", "three"} {
		h.mustPost(chatBob, "dm:ann", text)
	}
	mail := inboxOf(t, chatAnn)
	require.Len(t, mail, 3)
	assert.Equal(t, 3, h.newFor(chatAnn)["direct"].Named)

	read(mail[1])
	got := h.newFor(chatAnn)["direct"]
	assert.Equal(t, 2, got.Named)
	assert.Equal(t, 2, got.Posts)
	assert.Zero(t, got.ReadSeq, "the one before it is not read")
	read(mail[2])
	got = h.newFor(chatAnn)["direct"]
	assert.Equal(t, 1, got.Named)
	assert.EqualValues(t, 2, got.ReadSeq)
	read(mail[0])
	assert.Equal(t, db.ChatUnread{ReadSeq: 3, Threads: map[string]db.ChatUnreadThread{}}, h.newFor(chatAnn)["direct"])

	// An answer is read with its thread.
	mine, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "well?"})
	h.wakes(chatBob, "/v1/chat/posts", map[string]any{"thread": mine.ID, "body": "yes"})
	assert.Contains(t, h.newFor(chatAnn)["direct"].Threads, mine.ID)
	read(inboxOf(t, chatAnn)[0])
	assert.Equal(t, db.ChatUnread{ReadSeq: 5, Threads: map[string]db.ChatUnreadThread{}}, h.newFor(chatAnn)["direct"])

	// In a group's channel only that post is read: the agent saw none of the others.
	h.mustPost(chatBob, "ch:alpha", "by the way")
	h.mustPost(chatBob, "ch:alpha", "@ann look")
	got = h.newFor(chatAnn)["main"]
	assert.Equal(t, 1, got.Named)
	assert.Equal(t, 2, got.Posts)
	read(inboxOf(t, chatAnn)[0])
	got = h.newFor(chatAnn)["main"]
	assert.Zero(t, got.Named)
	assert.Equal(t, 1, got.Posts)
	assert.Zero(t, got.ReadSeq)
}

// Scenario: an agent opens the direct channel, which does not show the answers in a
// thread. It reads the next answer as mail: the one before it is still new.
func TestChatRead_AnswerThatHistoryDidNotShow(t *testing.T) {
	h := newChatFlow(t)
	root, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "well?"})
	answer := func(text string) *db.AgentMessage {
		t.Helper()
		// By mail, so that each answer is a message of its own.
		mail := inboxOf(t, chatBob)[0]
		rec := h.call(chatBob, http.MethodPost, "/v1/messages/"+strconv.FormatInt(mail.ID, 10)+"/reply", map[string]any{"body": text})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return inboxOf(t, chatAnn)[0]
	}
	first := answer("no")
	h.history(chatAnn, "channel=dm:bob")
	assert.Equal(t, 1, h.newFor(chatAnn)["direct"].Named)
	second := answer("or yes")
	require.NotEqual(t, first.ID, second.ID)
	require.NoError(t, db.MarkAgentMessageRead(second.ID))
	got := h.newFor(chatAnn)["direct"]
	assert.Equal(t, 1, got.Named, "the first answer was never shown")
	assert.Contains(t, got.Threads, root.ID)
	require.NoError(t, db.MarkAgentMessageRead(first.ID))
	assert.Zero(t, h.newFor(chatAnn)["direct"].Named)
}

// Scenario: one message stays unread while many after it are read. When it is read at
// last, nothing is new, and the mark catches up in steps.
func TestChatRead_MarkCatchesUpInSteps(t *testing.T) {
	h := newChatFlow(t)
	h.mustPost(chatBob, "dm:ann", "first")
	first := inboxOf(t, chatAnn)[0]
	next := func() {
		t.Helper()
		h.mustPost(chatBob, "dm:ann", "next")
		require.NoError(t, db.MarkAgentMessageRead(inboxOf(t, chatAnn)[0].ID))
	}
	for range 70 {
		next()
	}
	got := h.newFor(chatAnn)["direct"]
	assert.Equal(t, 1, got.Named)
	assert.Zero(t, got.ReadSeq)
	require.NoError(t, db.MarkAgentMessageRead(first.ID))
	got = h.newFor(chatAnn)["direct"]
	assert.Zero(t, got.Named)
	assert.EqualValues(t, 50, got.ReadSeq)
	next()
	got = h.newFor(chatAnn)["direct"]
	assert.Zero(t, got.Posts)
	assert.EqualValues(t, 72, got.ReadSeq)
}
