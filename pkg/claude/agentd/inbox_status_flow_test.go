package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type inboxStatusItem struct {
	Kind     string  `json:"kind"`
	Messages []int64 `json:"messages"`
	Subject  string  `json:"subject"`
	Thread   string  `json:"thread"`
	Posts    int     `json:"posts"`
	AsksYou  bool    `json:"asks_you"`
	Read     string  `json:"read"`
}

type inboxStatusJSON struct {
	Waiting  []inboxStatusItem `json:"waiting"`
	Channels []struct {
		Channel string `json:"channel"`
	} `json:"channels"`
}

func (h *chatFlow) status(conv string) (out inboxStatusJSON, text string) {
	h.t.Helper()
	raw, errs, rc := h.cli(conv, "status", "--json")
	require.Zero(h.t, rc, errs)
	require.NoError(h.t, json.Unmarshal([]byte(raw), &out))
	text, errs, rc = h.cli(conv, "status")
	require.Zero(h.t, rc, errs)
	return out, text
}

// Scenario: an agent asks what waits for it. The list is oldest first, with one line
// for all that is new in a thread, and stays the same until the agent reads something.
// The command that a line names reads it.
func TestInboxStatus_ChatPosts(t *testing.T) {
	h := newChatFlow(t)
	root := h.say(chatAnn, "the plan")
	h.send(chatBob, map[string]any{"thread": root.ID, "body": "one"})
	h.mustPost(chatBob, "dm:ann", "just us")
	h.send(chatBob, map[string]any{"thread": root.ID, "body": "is it two?", "ask": "ann"})
	h.say(chatBob, "for everybody")

	st, text := h.status(chatAnn)
	require.Len(t, st.Waiting, 2, text)
	thread, direct := st.Waiting[0], st.Waiting[1]
	assert.Equal(t, "thread", thread.Kind)
	assert.Equal(t, root.ID, thread.Thread)
	assert.Equal(t, 2, thread.Posts)
	assert.True(t, thread.AsksYou)
	assert.Equal(t, "direct", direct.Kind)
	assert.Contains(t, text, root.ID+"  asks you  2 new since ")
	assert.Less(t, strings.Index(text, root.ID), strings.Index(text, "direct with bob"), text)
	require.Len(t, st.Channels, 1)
	assert.Equal(t, "ch:alpha/main", st.Channels[0].Channel)

	_, again := h.status(chatAnn)
	assert.Equal(t, text, again)
	for _, m := range inboxOf(t, chatAnn) {
		assert.True(t, m.ReadAt.IsZero(), "asking marks nothing as read")
	}

	read, isChat := strings.CutPrefix(thread.Read, "tclaude agent chat ")
	require.True(t, isChat, thread.Read)
	out, errs, rc := h.cli(chatAnn, strings.Fields(read)...)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "is it two?")
	st, text = h.status(chatAnn)
	require.Len(t, st.Waiting, 1, text)
	assert.Equal(t, "direct", st.Waiting[0].Kind)
}

// Scenario: the same with the chat switched off, for plain messages. A line is cut
// where the JSON is not.
func TestInboxStatus_ChatOff(t *testing.T) {
	f := newFlow(t)
	h := &chatFlow{t, f}
	f.HaveGroup("alpha")
	for conv, name := range map[string]string{chatAnn: "ann", chatBob: "bob"} {
		f.HaveConvWithTitle(conv, name)
		f.HaveMember("alpha", conv)
	}
	_, text := h.status(chatAnn)
	assert.Contains(t, text, "Nothing waits for you.")

	long := strings.Repeat("release ", 20) + "end"
	for _, body := range []map[string]any{{"to": chatAnn, "subject": long, "body": "x"}, {"to": chatAnn, "body": "no subject here"}} {
		rec := postMessage(t, f, chatBob, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	st, text := h.status(chatAnn)
	require.Len(t, st.Waiting, 2, text)
	assert.Equal(t, long, st.Waiting[0].Subject)
	assert.NotContains(t, text, long)
	assert.Contains(t, text, "bob ("+chatAgentID(t, chatBob)[:len("agt_")+8]+") in alpha: \"release release")
	assert.Contains(t, text, "\"no subject here\"  → ")
	for _, item := range st.Waiting {
		assert.Equal(t, "message", item.Kind)
		require.Len(t, item.Messages, 1)
		assert.Equal(t, fmt.Sprintf("tclaude agent inbox read %d", item.Messages[0]), item.Read)
	}
	assert.Less(t, st.Waiting[0].Messages[0], st.Waiting[1].Messages[0], "oldest first")
	assert.Empty(t, st.Channels)
}
