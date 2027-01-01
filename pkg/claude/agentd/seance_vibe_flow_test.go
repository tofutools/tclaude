package agentd_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Scenario: an agent asks its retired Vibe predecessor, which was allowed to
// do everything, one question.
// Expected: the turn continues a copy under Vibe's ask policy, and neither the
// copy nor a turn in the predecessor's conversation is left.
func TestSeanceRun_VibeContinuesACopyUnderAsk(t *testing.T) {
	f, source, _ := haveVibeConversation(t)
	rows, err := db.FindSessionsByConvID(source)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	snapshot := sandboxpolicy.EmptySnapshot()
	for _, row := range rows {
		row.ApprovalPolicy = harness.VibeApprovalAutoApprove
		row.EffectiveSandbox = &snapshot
		require.NoError(t, db.SaveSession(row))
	}
	const heir = "9e3e0000-1111-2222-3333-666666666666"
	haveSeanceSession(f, heir, "vibe-heir", "tmux-vibe-heir", f.TestCwd("vibe-heir"))
	_, err = db.RotateAgentConv(source, heir, "reincarnate")
	require.NoError(t, err)
	history := harness.MustGet(harness.VibeName).History
	before, err := history.Export(source, "")
	require.NoError(t, err)

	var argv []string
	previous := agentd.RunSeanceHarness
	t.Cleanup(func() { agentd.RunSeanceHarness = previous })
	agentd.RunSeanceHarness = func(_ context.Context, plan agentd.SeanceExecPlan) agentd.SeanceExecResult {
		argv = plan.Argv
		if len(argv) < 5 {
			return agentd.SeanceExecResult{Stdout: "no copy", Started: true}
		}
		copied, err := history.Export(argv[4], "")
		if err != nil || !assert.Contains(t, string(copied), "remember PELICAN") {
			return agentd.SeanceExecResult{Stdout: "no copy", Started: true}
		}
		return agentd.SeanceExecResult{Stdout: "PELICAN\n", Started: true}
	}

	_, status, body := requestSeanceRun(t, f, heir, map[string]any{"target": source, "question": "Which bird?", "model": "other"})
	assert.Equal(t, http.StatusBadRequest, status, "Vibe would ignore the model; body=%s", body)
	assert.Empty(t, argv)

	got, status, body := requestSeanceRun(t, f, heir, map[string]any{"target": source, "question": "Which bird?"})
	require.Equal(t, http.StatusOK, status, "body=%s", body)
	assert.Equal(t, "PELICAN\n", got.Answer)
	require.Len(t, argv, 8)
	assert.NotEqual(t, source, argv[4], "Vibe is handed a copy, never the original")
	assert.Equal(t, []string{"env", "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0", "vibe", "--resume", argv[4],
		"--approval-policy", "ask", "--prompt=Which bird?"}, argv)

	stored, err := os.ReadDir(filepath.Join(os.Getenv("VIBE_HOME"), "logs", "session", "unified"))
	require.NoError(t, err)
	require.Len(t, stored, 1, "the copy is removed")
	after, err := history.Export(source, "")
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "the predecessor's conversation is untouched")
}
