package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// along gives, by address, how the operator reads each channel of their list
// along; "" is one that they are in.
func (h *chatFlow) along(query string) map[string]string {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/channels"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Channels []struct {
			Address, Kind, Along string
			Unread               *struct{ Posts int }
		}
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	list := map[string]string{}
	for _, c := range out.Channels {
		if c.Along != "" {
			assert.Nil(h.t, c.Unread, "%s is read along and never marks anything", c.Address)
		}
		if c.Along == "direct" {
			c.Address = "between"
		}
		list[c.Address] = c.Along
	}
	return list
}

// Scenario: the operator's list has what they are in. The rest comes only when
// they ask for it, and marks nothing.
func TestChatAlong_ListLeavesOutWhatTheOperatorIsNotIn(t *testing.T) {
	h := newChatFlow(t)
	h.private(chatAnn, "plans")
	h.mustPost(chatAnn, "ch:alpha/plans", "secret")
	h.mustPost(chatAnn, "dm:bob", "between us")
	h.create(chatAnn, "alpha", "ui")
	h.mustPost(chatAnn, "ch:alpha/ui", "hello")

	list := h.along("")
	assert.NotContains(t, list, "ch:alpha/plans")
	assert.NotContains(t, list, "between")
	assert.Contains(t, list, "ch:alpha/ui")
	list = h.along("?along=1")
	assert.Equal(t, "private", list["ch:alpha/plans"])
	assert.Equal(t, "direct", list["between"])

	// Leaving, and joining again: nothing from the time away is new.
	require.Equal(t, http.StatusOK, h.uninvite("", "ch:alpha/ui", "me"))
	assert.NotContains(t, h.along(""), "ch:alpha/ui")
	assert.Equal(t, "left", h.along("?along=1")["ch:alpha/ui"])
	h.mustPost(chatAnn, "ch:alpha/ui", "@operator are you there?")
	require.Equal(t, http.StatusOK, h.invite("", "ch:alpha/ui", "me"))
	assert.Contains(t, h.along(""), "ch:alpha/ui")
	assert.Empty(t, h.unread("ch:alpha/ui"))

	// Writing in it does the same.
	require.Equal(t, http.StatusOK, h.uninvite("", "ch:alpha/ui", "me"))
	h.mustPost("", "ch:alpha/ui", "here again")
	assert.Contains(t, h.along(""), "ch:alpha/ui")

	// The other agents' doors stay as they are.
	assert.Equal(t, http.StatusBadRequest, h.uninvite(chatAnn, "ch:alpha/plans", "operator"))
	assert.Equal(t, http.StatusBadRequest, h.invite(chatAnn, "ch:alpha/ui", "operator"))
	assert.Equal(t, http.StatusNotFound, h.invite(chatBob, "ch:alpha/plans", "operator"), "Bob is not in it")

	// An invitation to a private one: what comes from then on is new.
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:alpha/plans", "operator"))
	assert.Contains(t, h.along(""), "ch:alpha/plans")
	assert.Empty(t, h.unread("ch:alpha/plans"))
	h.mustPost(chatAnn, "ch:alpha/plans", "welcome")
	assert.Equal(t, "1 0", h.unread("ch:alpha/plans"))
	require.Equal(t, http.StatusOK, h.uninvite("", "ch:alpha/plans", "me"))
	assert.Equal(t, "left", h.along("?along=1")["ch:alpha/plans"])
}

// Scenario: a name does not reach the operator in a private channel that they are
// not in, and the sender is told so. A question does, and answering it puts them
// in the channel, where the rest reaches them too.
func TestChatAlong_ANameThatDoesNotReachIsSaid(t *testing.T) {
	h := newChatFlow(t)
	h.private(chatAnn, "plans")
	assert.Equal(t, []string{"@operator"}, h.send(chatAnn, map[string]any{"channel": "ch:alpha/plans", "body": "@operator it is down"}).Unresolved)

	asked := h.send(chatAnn, map[string]any{"channel": "ch:alpha/plans", "body": "@operator restart it?", "ask": "operator"})
	assert.Empty(t, asked.Unresolved, "the question reaches them")
	assert.Len(t, h.waiting("", "?on=me"), 1)
	assert.NotContains(t, h.along(""), "ch:alpha/plans")

	h.send("", map[string]any{"thread": asked.ID, "body": "Which one?"})
	assert.Contains(t, h.along(""), "ch:alpha/plans")
	assert.Empty(t, h.send(chatAnn, map[string]any{"thread": asked.ID, "body": "@operator prod, ok?"}).Unresolved)
	assert.Equal(t, "1 1 threads 1", h.unread("ch:alpha/plans"))
}
