package agentd

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

// The worktree that was made for an agent in a sandbox is deleted within bounds, and
// only where the agent could write.
func TestRemoveWorktreeWithTheAgentsAccess(t *testing.T) {
	setupTestDB(t)
	w := newRealGitFetchWorld(t)
	real, bounded := emptyWorktreeFn, 0
	t.Cleanup(func() { emptyWorktreeFn = real })
	emptyWorktreeFn = func(root string, id worktree.Identity, force bool) (string, error) {
		bounded++
		return real(root, id, force)
	}
	// made has a worktree made for a new agent, that starts in cwd, or in there.
	made := func(name, harnessName, mode, cwd string) agentWorktreeView {
		at := filepath.Join(w.root, name)
		w.mustGit(w.agent, "worktree", "add", "-q", "-b", name, at)
		recordWorktreeMade(w.agent, name, at, "")
		if cwd == "" {
			cwd = at
		}
		agentID, err := db.AllocateAgent(name, "spawn")
		require.NoError(t, err)
		require.NoError(t, db.SaveSession(&db.SessionRow{ID: name, ConvID: name, Harness: harnessName, HarnessBuiltinMode: mode, Cwd: cwd}))
		bindWorktreeMade(agentID, "", at)
		wt := inspectAgentWorktree(name)
		require.Equal(t, at, wt.Path)
		return wt
	}

	wt := made("own", harness.DefaultName, "", "")
	assert.False(t, wt.OutOfReach)
	note, ok := applyRetireWorktreeCleanup(wt, true)
	assert.True(t, ok, note)
	assert.Equal(t, "worktree + branch own removed", note)
	assert.NoDirExists(t, wt.Path)
	assert.Equal(t, 1, bounded)

	wt = made("open", harness.DefaultName, harness.ClaudeSandboxOff, "")
	note, ok = applyRetireWorktreeCleanup(wt, true)
	assert.True(t, ok, note)
	assert.NoDirExists(t, wt.Path)
	assert.Equal(t, 1, bounded, "without a sandbox it's as before")

	// Its session was pruned.
	made("pruned", harness.DefaultName, "", "")
	require.NoError(t, db.DeleteSession("pruned"))
	wt = inspectAgentWorktree("pruned")
	assert.False(t, wt.OutOfReach)
	note, ok = applyRetireWorktreeCleanup(wt, true)
	assert.True(t, ok, note)
	assert.NoDirExists(t, wt.Path)
	assert.Equal(t, 2, bounded)

	// It was switched to another branch after the look at the first one.
	wt = made("switched", harness.DefaultName, "", "")
	w.mustGit(wt.Path, "switch", "-q", "-c", "later")
	note, ok = applyRetireWorktreeCleanup(wt, true)
	assert.True(t, ok, note)
	assert.Contains(t, note, "branch later kept")
	assert.NoDirExists(t, wt.Path)
	w.mustGit(w.agent, "rev-parse", "--verify", "later")
	w.mustGit(w.agent, "rev-parse", "--verify", "switched")
	assert.Equal(t, 3, bounded)

	for name, wt := range map[string]agentWorktreeView{
		"reader": made("reader", harness.CodexName, harness.SandboxReadOnly, ""),
		"away":   made("away", harness.DefaultName, "", w.root+"-elsewhere"),
	} {
		assert.True(t, wt.OutOfReach, name)
		note, ok = applyRetireWorktreeCleanup(wt, true)
		assert.False(t, ok)
		assert.Contains(t, note, "couldn't write in "+wt.Path)
		assert.DirExists(t, wt.Path)
		plan := scheduleOneWorktreeCleanup(name, wt, true)
		assert.Equal(t, retireWorktreePlan{Action: "kept", Detail: note}, plan)
	}
	assert.Equal(t, 3, bounded)

	// Its sandbox profiles count as they were at its start, the closest rule first.
	agentID, err := db.AgentIDForConv("away")
	require.NoError(t, err)
	at := filepath.Join(w.root, "away")
	allow := func(grants ...sandboxpolicy.FilesystemGrant) bool {
		require.NoError(t, db.SetAgentEffectiveSandboxConfig(agentID, &sandboxpolicy.Snapshot{
			Version: sandboxpolicy.SnapshotVersion, Effective: sandboxpolicy.EffectiveProfile{Filesystem: grants}}))
		return agentCouldWriteIn("away", agentID, at)
	}
	above := sandboxpolicy.FilesystemGrant{Path: w.root, Access: sandboxpolicy.AccessWrite}
	assert.True(t, allow(above))
	assert.False(t, allow(above, sandboxpolicy.FilesystemGrant{Path: at, Access: sandboxpolicy.AccessRead}))
	assert.False(t, allow(sandboxpolicy.FilesystemGrant{Path: filepath.Join(at, "sub"), Access: sandboxpolicy.AccessWrite}))
	require.NoError(t, db.UpsertAgentStartupSnapshot(db.AgentStartupSnapshot{AgentID: agentID, WorktreePath: at}))
	assert.True(t, allow(), "it was given this one")

	// A delete that fails keeps it; a machine that has no bounds removes it as before.
	wt = made("last", harness.DefaultName, "", "")
	emptyWorktreeFn = func(string, worktree.Identity, bool) (string, error) { return "", errors.New("some words") }
	note, ok = applyRetireWorktreeCleanup(wt, true)
	assert.False(t, ok)
	assert.Contains(t, note, "some words")
	asked := wt
	asked.AskedBy = "agent"
	note, _ = applyRetireWorktreeCleanup(asked, true)
	assert.Contains(t, note, "worktree kept")
	assert.NotContains(t, note, "some words")
	assert.DirExists(t, wt.Path)
	emptyWorktreeFn = func(string, worktree.Identity, bool) (string, error) { return "", confine.ErrUnavailable }
	note, ok = applyRetireWorktreeCleanup(wt, true)
	assert.True(t, ok, note)
	assert.NoDirExists(t, wt.Path)
}
