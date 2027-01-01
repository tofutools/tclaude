package agentd_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// Scenario: a Vibe agent compacts its conversation. Vibe has no hook for
// that, only a count in the session's saved checkpoint.
// Expected: with the next prompt its startup context is queued once per
// compaction, and never for what was compacted before tclaude looked.
func TestVibeCompaction_QueuesTheStartupContextOnce(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", home)
	f := newFlow(t)
	f.HaveGroup("crew")
	_, err := db.SetAgentGroupDefaultContext("crew", "Use git worktrees and PRs.")
	require.NoError(t, err)
	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe"})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)

	save := func(conv string, compactions int) {
		t.Helper()
		dir := filepath.Join(home, "logs", "session", "unified", conv)
		generation := filepath.Join(dir, "generations", "0000000000000066")
		require.NoError(t, os.MkdirAll(generation, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "CURRENT"),
			[]byte(`{"generation":"0000000000000066","session_id":"`+conv+`"}`), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(generation, "checkpoint.json"),
			fmt.Appendf(nil, `{"checkpoint_version":1,"compaction_count":%d,"turn":{"type":"idle"}}`, compactions), 0o600))
	}
	prompt := func(conv string) int {
		t.Helper()
		vibeHook(t, resp.Label, map[string]any{"hook_event_name": "pre_agent", "session_id": conv, "cwd": home, "prompt": "go on"})
		return len(reinjectedInbox(t, conv, resp.AgentID))
	}

	conv := resp.ConvID
	vibeHook(t, resp.Label, map[string]any{"hook_event_name": "session_start", "session_id": conv, "cwd": home, "source": "startup"})
	assert.Zero(t, prompt(conv), "no snapshot yet")
	save(conv, 0)
	assert.Zero(t, prompt(conv))
	save(conv, 1)
	assert.Equal(t, 1, prompt(conv))
	assert.Equal(t, 1, prompt(conv), "once per compaction")
	body := reinjectedInbox(t, conv, resp.AgentID)[0].Body
	assert.Contains(t, body, "Your context was compacted")
	assert.Contains(t, body, "Use git worktrees and PRs.")

	// The pane resumes a conversation that was compacted long ago.
	const old = "7bc02c1f-1c72-422a-9238-8851afe83eb4"
	save(old, 4)
	vibeHook(t, resp.Label, map[string]any{"hook_event_name": "session_start", "session_id": old, "cwd": home, "source": "resume"})
	before := len(reinjectedInbox(t, old, resp.AgentID))
	assert.Equal(t, before, prompt(old))
}
