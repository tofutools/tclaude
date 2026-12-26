package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// quiet is how much the operator has not seen in the channel's done threads, by thread.
func (h *chatFlow) quiet(address string) map[string]int {
	h.t.Helper()
	var out struct {
		Channels []struct {
			Address string
			Unread  *struct {
				Quiet map[string]struct{ Named int }
			}
		}
	}
	require.NoError(h.t, json.Unmarshal(h.call("", http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &out))
	got := map[string]int{}
	for _, c := range out.Channels {
		if c.Address == address && c.Unread != nil {
			for id, t := range c.Unread.Quiet {
				got[id] = t.Named
			}
		}
	}
	return got
}

func (h *chatFlow) setDone(conv, post string, done bool) {
	h.t.Helper()
	rec := h.call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": post, "done": done})
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
}

// Scenario: the operator marks a thread as done that has answers which they never opened.
// It is read then, stays so when it is opened again, and what comes later is only quiet.
func TestChatDone_IsRead(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	own := h.send("", map[string]any{"channel": main, "body": "which colour?"})
	h.send(chatAnn, map[string]any{"thread": own.ID, "body": "@operator teal"})
	h.send(chatBob, map[string]any{"thread": own.ID, "body": "or red"})
	assert.Equal(t, "2 2 threads 1", h.unread(main))

	h.setDone("", own.ID, true)
	assert.Empty(t, h.unread(main))
	assert.Empty(t, h.quiet(main))
	assert.Zero(t, h.marks().ForYou)
	h.setDone("", own.ID, false)
	assert.Empty(t, h.unread(main), "opened again, nothing of it is new")
	h.setDone("", own.ID, true)

	late := h.send(chatAnn, map[string]any{"thread": own.ID, "body": "@operator it is teal now"})
	assert.Equal(t, "0 0", h.unread(main), "no number, and the channel is not bold")
	assert.Equal(t, map[string]int{own.ID: 1}, h.quiet(main))
	assert.Zero(t, h.marks().ForYou)
	post, err := db.GetChatPost(late.ID)
	require.NoError(t, err)
	waits, err := db.ChatPostWaitsUnseen(db.ChatOperator, post)
	require.NoError(t, err)
	assert.False(t, waits, "nothing is pushed")

	// A question opens it, and is as any other.
	h.send(chatAnn, map[string]any{"thread": own.ID, "body": "or not?", "ask": "operator"})
	assert.Equal(t, "2 2 threads 1", h.unread(main))
	assert.Empty(t, h.quiet(main))
	assert.Equal(t, 1, h.marks().Waiting)
}

// Scenario: an agent marks a thread as done. That reads nothing for the operator, nor does the
// operator's click for an agent.
func TestChatDone_IsReadForWhoDoesIt(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	own := h.send("", map[string]any{"channel": main, "body": "which colour?"})
	answer := h.send(chatAnn, map[string]any{"thread": own.ID, "body": "@bob teal?"})
	h.setDone(chatAnn, own.ID, true)
	assert.Equal(t, "0 0", h.unread(main))
	assert.Equal(t, map[string]int{own.ID: 1}, h.quiet(main))
	h.read(map[string]any{"post": answer.ID})
	assert.Empty(t, h.quiet(main))

	bob, err := db.AgentIDForConv(chatBob)
	require.NoError(t, err)
	h.setDone("", own.ID, true)
	post, err := db.GetChatPost(answer.ID)
	require.NoError(t, err)
	unread, err := db.ChatUnreadOf(bob, []string{post.ChannelID})
	require.NoError(t, err)
	if assert.NotNil(t, unread[post.ChannelID]) {
		assert.Equal(t, 1, unread[post.ChannelID].Named, "bob has not seen what names bob")
		assert.Empty(t, unread[post.ChannelID].Quiet)
	}
}

// Scenario: the operator confirms that a thread is done, on whichever device.
func TestChatDone_ConfirmedIsRead(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	own := h.send("", map[string]any{"channel": main, "body": "paint it"})
	rec := h.call(chatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": own.ID, "propose": true, "body": "painted"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotEmpty(t, h.unread(main))
	rec = h.call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": own.ID, "done": true, "confirm": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, h.unread(main))
	assert.Empty(t, h.quiet(main))
}
