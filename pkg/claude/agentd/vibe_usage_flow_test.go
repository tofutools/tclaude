package agentd_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// Vibe saves a turn's tokens after the turn's last hook. The dashboard's read
// finds them, and the hooks at the next prompt and at the session's end bring
// what nobody was looking at. All of them state the running total, so nothing
// is counted twice.
func TestVibeUsage_TokensAndEstimatedCost(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	home := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", home)
	f := newFlow(t)
	f.HaveGroup("crew")
	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe"})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)
	conv := resp.ConvID
	dir := filepath.Join(home, "logs", "session", "unified", conv)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	save := func(input int) {
		t.Helper()
		body := fmt.Sprintf(`{"entry":{"session_id":%q,"session":{"tokenUsage":{"inputTokens":%d,"outputTokens":1000000,"cachedInputTokens":1000000}},`+
			`"metadata":{"active_model":"mistral-large-4-0"}}}`, conv, input)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "listing-summary.json"), []byte(body), 0o600))
	}
	hook := func(event string, more ...string) {
		t.Helper()
		payload := map[string]any{"hook_event_name": event, "session_id": conv, "cwd": home}
		for i := 0; i+1 < len(more); i += 2 {
			payload[more[i]] = more[i+1]
		}
		vibeHook(t, resp.Label, payload)
	}
	wantTotal := func(input int64, cost float64) {
		t.Helper()
		rows, err := db.AllCostDailyRows()
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, input, rows[0].InputTokens)
		assert.Equal(t, int64(1000000), rows[0].OutputTokens)
		assert.Equal(t, int64(1000000), rows[0].CacheReadTokens)
		assert.InDelta(t, cost, rows[0].VirtualCostUSD, 1e-9)
		assert.Zero(t, rows[0].CostUSD, "an estimate is never shown as money spent")
	}

	hook("session_start", "source", "startup", "model", "mistral-large-4-0")
	save(2000000)
	mux := agentd.BuildDashboardHandlerForTest()
	require.NotNil(t, findDashAgent(fetchDashSnapshot(t, mux), conv))
	wantTotal(2000000, 0.7+0.07+2.1)

	save(3000000)
	hook("pre_agent", "input_kind", "user", "prompt", "go on")
	wantTotal(3000000, 1.4+0.07+2.1)
	save(4000000)
	hook("session_end", "reason", "exit")
	wantTotal(4000000, 2.1+0.07+2.1)
}
