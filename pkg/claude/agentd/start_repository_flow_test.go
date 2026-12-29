package agentd_test

import (
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// Scenario: an agent's folder keeps its git directory elsewhere. Each start goes
// on, and says how to let the agent commit; once that's done, none says it.
func TestStart_saysWhichRepositoryItDoesNotOpen(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	root := testutil.CanonicalTempDir(t)
	tree, store := filepath.Join(root, "tree"), filepath.Join(root, "store.git")
	require.NoError(t, exec.Command("git", "init", "-q", "--separate-git-dir", store, tree).Run())
	settle := "git -C '" + tree + "' config core.worktree '" + tree + "'"
	stored := func(conv string) string {
		t.Helper()
		snapshot, err := db.AgentEffectiveSandboxConfigForConv(conv)
		require.NoError(t, err)
		require.NotNil(t, snapshot)
		var text string
		for _, notice := range snapshot.Effective.AccessNotices {
			text += notice.Detail
		}
		return text
	}

	agent := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "worker", "harness": "claude", "sandbox": harness.ClaudeSandboxOn, "cwd": tree,
	})
	require.Equalf(t, http.StatusOK, agent.Code, "%s", agent.Raw)
	assert.Equal(t, 1, strings.Count(string(agent.Raw), settle), "%s", agent.Raw)
	assert.Contains(t, stored(agent.ConvID), store)

	clone := f.AsHuman().CloneWith(agent.ConvID, map[string]any{})
	require.Equalf(t, http.StatusOK, clone.Code, "%s", clone.Raw)
	assert.Equal(t, 1, strings.Count(string(clone.Raw), settle), "%s", clone.Raw)

	f.MarkOffline(agent.TmuxSession)
	resumed := f.AsHuman().Resume(agent.ConvID)
	f.AssertResumeSpawned(resumed)
	require.Len(t, resumed.Warnings, 1)
	assert.Equal(t, 1, strings.Count(resumed.Warnings[0], settle))

	rec := agentReq(t, f, agent.ConvID, http.MethodPost, "/v1/whoami/reincarnate", map[string]any{"follow_up": "carry on"})
	require.Equalf(t, http.StatusOK, rec.Code, "%s", rec.Body.String())
	var next testharness.ReincarnateResp
	testharness.DecodeJSON(t, rec, &next)
	require.Len(t, next.Warnings, 1)
	assert.Equal(t, 1, strings.Count(next.Warnings[0], settle))

	require.NoError(t, exec.Command("git", "-C", tree, "config", "core.worktree", tree).Run())
	f.MarkOffline(next.TmuxSession)
	resumed = f.AsHuman().Resume(next.NewConv)
	f.AssertResumeSpawned(resumed)
	assert.Empty(t, resumed.Warnings)
	assert.Empty(t, stored(next.NewConv))
}
