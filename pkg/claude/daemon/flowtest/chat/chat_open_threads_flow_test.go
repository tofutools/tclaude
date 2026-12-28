package chat_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: a channel says how many of its threads are open, and the list of threads has as
// many.
func TestChatOpenThreads(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	open := func(conv string) int {
		t.Helper()
		var out struct {
			Channels []struct {
				ID, Address string
				OpenThreads int `json:"open_threads"`
			}
		}
		require.NoError(t, json.Unmarshal(h.Call(conv, http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &out))
		for _, c := range out.Channels {
			if c.Address == main {
				var list struct{ Threads []json.RawMessage }
				require.NoError(t, json.Unmarshal(h.Call(conv, http.MethodGet, "/v1/chat/threads?channel="+c.ID, nil).Body.Bytes(), &list))
				assert.Len(t, list.Threads, c.OpenThreads, "the list has as many")
				return c.OpenThreads
			}
		}
		t.Fatal("no channel")
		return 0
	}
	plan := h.Say(flowtest.ChatAnn, "a plan")
	assert.Zero(t, open(""), "a post alone is no thread")
	h.Send(flowtest.ChatBob, map[string]any{"thread": plan.ID, "body": "good"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": plan.ID, "body": "very"})
	assert.Equal(t, 1, open(""))
	asked := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which colour?", "ask": "operator"})
	assert.Equal(t, 2, open(""), "a question waits")
	assert.Equal(t, 2, open(flowtest.ChatBob))
	out, errs, rc := h.Cli(flowtest.ChatBob, "channels")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "open, 2 open threads")

	h.SetDone("", plan.ID, true)
	h.SetDone("", asked.ID, true)
	assert.Zero(t, open(""))
	h.SetDone("", plan.ID, false)
	h.SetDone("", asked.ID, false)
	assert.Equal(t, 1, open(""), "the question has no answer and waits for nobody")
}
