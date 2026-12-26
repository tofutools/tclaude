package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Scenario: a channel says how many of its threads are open, and the list of threads has as
// many.
func TestChatOpenThreads(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	open := func(conv string) int {
		t.Helper()
		var out struct {
			Channels []struct {
				ID, Address string
				OpenThreads int `json:"open_threads"`
			}
		}
		require.NoError(t, json.Unmarshal(h.call(conv, http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &out))
		for _, c := range out.Channels {
			if c.Address == main {
				var list struct{ Threads []json.RawMessage }
				require.NoError(t, json.Unmarshal(h.call(conv, http.MethodGet, "/v1/chat/threads?channel="+c.ID, nil).Body.Bytes(), &list))
				assert.Len(t, list.Threads, c.OpenThreads, "the list has as many")
				return c.OpenThreads
			}
		}
		t.Fatal("no channel")
		return 0
	}
	plan := h.say(chatAnn, "a plan")
	assert.Zero(t, open(""), "a post alone is no thread")
	h.send(chatBob, map[string]any{"thread": plan.ID, "body": "good"})
	h.send(chatBob, map[string]any{"thread": plan.ID, "body": "very"})
	assert.Equal(t, 1, open(""))
	asked := h.send(chatAnn, map[string]any{"channel": main, "body": "which colour?", "ask": "operator"})
	assert.Equal(t, 2, open(""), "a question waits")
	assert.Equal(t, 2, open(chatBob))
	out, errs, rc := h.cli(chatBob, "channels")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "open, 2 open threads")

	h.setDone("", plan.ID, true)
	h.setDone("", asked.ID, true)
	assert.Zero(t, open(""))
	h.setDone("", plan.ID, false)
	h.setDone("", asked.ID, false)
	assert.Equal(t, 1, open(""), "the question has no answer and waits for nobody")
}
