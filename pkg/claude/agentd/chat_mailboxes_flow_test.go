package agentd_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type chatMailbox struct {
	ID          string `json:"id"`
	Waiting     int    `json:"waiting"`
	Undelivered int    `json:"undelivered"`
	Unprocessed int    `json:"unprocessed"`
	Full        bool   `json:"full"`
	OldestAt    string `json:"oldest_at"`
	Received    int    `json:"received"`
	Read        int    `json:"read"`
	Last        *struct {
		Post  string `json:"post"`
		State string `json:"state"`
	} `json:"last"`
}

func (h *chatFlow) mailboxes(query string) []chatMailbox {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/mailboxes"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Mailboxes []chatMailbox `json:"mailboxes"`
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Mailboxes
}

// Scenario: the operator sees how much waits for an agent. It is full exactly when
// a message to it is refused, and reading makes room.
func TestChatMailboxes(t *testing.T) {
	h := newChatFlow(t)
	bob := chatAgentID(t, chatBob)
	assert.Empty(t, h.mailboxes(""))
	assert.Equal(t, chatMailbox{ID: bob}, h.mailboxes("?agent=" + bob)[0])

	h.mustPost(chatAnn, "ch:alpha", "@bob a notice")
	sent := 0
	for ; h.post("", "dm:bob", "do this").Code == http.StatusOK; sent++ {
		require.Less(t, sent, 100)
		got := h.mailboxes("")
		require.Len(t, got, 1)
		assert.Equal(t, sent+1, got[0].Unprocessed)
		assert.Equal(t, sent+2, got[0].Waiting, "the notice waits too")
	}
	got := h.mailboxes("?agent=" + bob)[0]
	assert.True(t, got.Full)
	assert.Equal(t, sent, got.Unprocessed)
	assert.Equal(t, sent+1, got.Undelivered)
	assert.Equal(t, sent+1, got.Received)
	assert.Zero(t, got.Read)
	assert.NotEmpty(t, got.OldestAt)
	require.NotNil(t, got.Last)
	assert.Equal(t, "waiting", got.Last.State)

	newest := inboxOf(t, chatBob)[0]
	require.Equal(t, http.StatusOK, h.call(chatBob, http.MethodGet, "/v1/messages/"+strconv.FormatInt(newest.ID, 10), nil).Code)
	got = h.mailboxes("?agent=" + bob)[0]
	assert.False(t, got.Full)
	assert.Equal(t, sent, got.Waiting)
	assert.Equal(t, 1, got.Read)
	assert.Equal(t, "read", got.Last.State)

	h.f.HaveAliveSession(chatBob, "bob", "tclaude-spwn-bob", "/tmp")
	agentd.FlushUndeliveredForTest(chatBob)
	got = h.mailboxes("?agent=" + bob)[0]
	assert.Zero(t, got.Undelivered)
	assert.Equal(t, sent-1, got.Waiting, "delivered, and not yet worked on")

	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodGet, "/v1/chat/mailboxes", nil).Code)
	assert.Equal(t, http.StatusNotFound, h.call("", http.MethodGet, "/v1/chat/mailboxes?agent=agt_nope", nil).Code)
}

// Scenario: a message to one generation of an agent waits until it is worked on,
// also once it is delivered. It has a limit of its own.
func TestChatMailboxes_PinnedToAGeneration(t *testing.T) {
	h := newChatFlow(t)
	bob := chatAgentID(t, chatBob)
	_, _, err := db.InsertAgentMessageBounded(&db.AgentMessage{FromConv: chatAnn, ToConv: chatBob, Body: "for you alone", PinGen: true}, 10)
	require.NoError(t, err)
	got := h.mailboxes("?agent=" + bob)[0]
	assert.Equal(t, []int{1, 1, 0}, []int{got.Waiting, got.Undelivered, got.Unprocessed})
	h.f.HaveAliveSession(chatBob, "bob", "tclaude-spwn-bob", "/tmp")
	agentd.FlushUndeliveredForTest(chatBob)
	got = h.mailboxes("?agent=" + bob)[0]
	assert.Equal(t, []int{1, 0, 0}, []int{got.Waiting, got.Undelivered, got.Unprocessed})
}
