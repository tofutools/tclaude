package chat_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: the operator sees how much waits for an agent. It is full exactly when
// a message to it is refused, and reading makes room.
func TestChatMailboxes(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	bob := flowtest.ChatAgentID(t, flowtest.ChatBob)
	assert.Empty(t, h.Mailboxes(""))
	assert.Equal(t, flowtest.ChatMailbox{ID: bob}, h.Mailboxes("?agent=" + bob)[0])

	h.MustPost(flowtest.ChatAnn, "ch:alpha", "@bob a notice")
	sent := 0
	for ; h.Post("", "dm:bob", "do this").Code == http.StatusOK; sent++ {
		require.Less(t, sent, 100)
		got := h.Mailboxes("")
		require.Len(t, got, 1)
		assert.Equal(t, sent+1, got[0].Unprocessed)
		assert.Equal(t, sent+2, got[0].Waiting, "the notice waits too")
	}
	got := h.Mailboxes("?agent=" + bob)[0]
	assert.True(t, got.Full)
	assert.Equal(t, sent, got.Unprocessed)
	assert.Equal(t, sent+1, got.Undelivered)
	assert.Equal(t, sent+1, got.Received)
	assert.Zero(t, got.Read)
	assert.NotEmpty(t, got.OldestAt)
	require.NotNil(t, got.Last)
	assert.Equal(t, "waiting", got.Last.State)

	newest := flowtest.InboxOf(t, flowtest.ChatBob)[0]
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodGet, "/v1/messages/"+strconv.FormatInt(newest.ID, 10), nil).Code)
	got = h.Mailboxes("?agent=" + bob)[0]
	assert.False(t, got.Full)
	assert.Equal(t, sent, got.Waiting)
	assert.Equal(t, 1, got.Read)
	assert.Equal(t, "read", got.Last.State)

	h.F.HaveAliveSession(flowtest.ChatBob, "bob", "tclaude-spwn-bob", "/tmp")
	agentd.FlushUndeliveredForTest(flowtest.ChatBob)
	got = h.Mailboxes("?agent=" + bob)[0]
	assert.Zero(t, got.Undelivered)
	assert.Equal(t, sent-1, got.Waiting, "delivered, and not yet worked on")

	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/mailboxes", nil).Code)
	assert.Equal(t, http.StatusNotFound, h.Call("", http.MethodGet, "/v1/chat/mailboxes?agent=agt_nope", nil).Code)
}

// Scenario: a message to one generation of an agent waits until it is worked on,
// also once it is delivered. It has a limit of its own.
func TestChatMailboxes_PinnedToAGeneration(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	bob := flowtest.ChatAgentID(t, flowtest.ChatBob)
	_, _, err := db.InsertAgentMessageBounded(&db.AgentMessage{FromConv: flowtest.ChatAnn, ToConv: flowtest.ChatBob, Body: "for you alone", PinGen: true}, 10)
	require.NoError(t, err)
	got := h.Mailboxes("?agent=" + bob)[0]
	assert.Equal(t, []int{1, 1, 0}, []int{got.Waiting, got.Undelivered, got.Unprocessed})
	h.F.HaveAliveSession(flowtest.ChatBob, "bob", "tclaude-spwn-bob", "/tmp")
	agentd.FlushUndeliveredForTest(flowtest.ChatBob)
	got = h.Mailboxes("?agent=" + bob)[0]
	assert.Equal(t, []int{1, 0, 0}, []int{got.Waiting, got.Undelivered, got.Unprocessed})
}
