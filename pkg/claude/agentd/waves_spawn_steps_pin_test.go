package agentd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// These pin spawnWaveAgents' per-member exits that the deploy flow tests do
// not reach: the restart-reuse path, and the refusals that happen before
// executeSpawn (per-agent worktree, role, saved prompts, cwd write-proof).
// Each refusal must be counted as Failed, keep its typed kind and message, and
// carry no worktree fields; the roster's results stay in template order.

// noSpawnExpected fails the test if a refusal pin reaches executeSpawn: every
// member in these tests must be decided before a session is started.
type noSpawnExpected struct{ t *testing.T }

func (s noSpawnExpected) SpawnNew(args clcommon.SpawnArgs) error {
	s.t.Errorf("unexpected spawn of %q", args.Label)
	return assert.AnError
}

func (s noSpawnExpected) SpawnResume(args clcommon.SpawnArgs) error {
	s.t.Errorf("unexpected resume of %q", args.ConvID)
	return assert.AnError
}

func waveStepsPinGroup(t *testing.T) *db.AgentGroup {
	t.Helper()
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	db.ResetForTest()
	cleanupAgentdTestDB(t)
	previous := Spawn
	Spawn = noSpawnExpected{t}
	t.Cleanup(func() { Spawn = previous })
	// Runs first: what still writes in this home is done before it goes.
	t.Cleanup(WaitForBackgroundForTest)
	groupID, err := db.CreateAgentGroup("crew", "")
	require.NoError(t, err)
	g, err := db.GetAgentGroupByID(groupID)
	require.NoError(t, err)
	return g
}

// waveStepsPinRepo makes a one-commit git repo one level under a temp dir, so
// the sibling worktrees `git worktree add` cuts stay inside it.
func waveStepsPinRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(testutil.CanonicalTempDir(t), "repo")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "tclaude tests"},
		{"config", "commit.gpgsign", "false"},
		{"commit", "-q", "--allow-empty", "-m", "init"},
		{"branch", "-M", "main"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	return repo
}

func TestSpawnWaveAgents_ReusesExistingConvAndRestampsTag(t *testing.T) {
	g := waveStepsPinGroup(t)
	agentID, _, err := db.EnsureAgentForConv("conv-prior", "test")
	require.NoError(t, err)

	wr := spawnWaveAgents(g, []db.GroupTemplateAgent{{Name: "worker"}},
		map[string]string{"crew-worker": "conv-prior"},
		waveDeploy{cwd: t.TempDir(), templateName: "squad"})

	assert.Equal(t, 1, wr.Spawned)
	assert.Zero(t, wr.Failed)
	assert.Equal(t, []instantiateAgentResult{{Name: "worker", FinalName: "crew-worker", ConvID: "conv-prior"}}, wr.Results)
	assert.Equal(t, map[string]string{"worker": "conv-prior"}, wr.SpawnedConvs)
	assert.Equal(t, []string{"conv-prior"}, wr.SpawnedOrder)
	tags, err := db.ListAgentTags(agentID)
	require.NoError(t, err)
	assert.Contains(t, tags, "tf:squad", "the reuse path re-stamps the task-force tag")
}

func TestSpawnWaveAgents_WorktreeFailureIsCountedWithoutPaths(t *testing.T) {
	g := waveStepsPinGroup(t)
	notARepo := t.TempDir()

	wr := spawnWaveAgents(g, []db.GroupTemplateAgent{{Name: "worker"}}, nil, waveDeploy{
		cwd:               notARepo,
		perAgentWorktrees: &db.WavePerAgentWorktrees{Repo: notARepo, WorktreeAsCwd: true},
	})

	require.Len(t, wr.Results, 1)
	res := wr.Results[0]
	assert.Contains(t, res.Error, "create worktree: ")
	assert.Empty(t, res.ErrorKind)
	assert.Empty(t, res.WorktreePath)
	assert.Empty(t, res.WorktreeBranch)
	assert.Equal(t, 1, wr.Failed)
	assert.Zero(t, wr.Spawned)
	assert.Empty(t, wr.SpawnedOrder)
}

func TestSpawnWaveAgents_RoleAndPromptRefusalsKeepTheirKind(t *testing.T) {
	g := waveStepsPinGroup(t)
	profileID, err := db.CreateSpawnProfile(&db.SpawnProfile{
		Name: "prompted", PromptRefs: []string{"no-such-prompt"},
	})
	require.NoError(t, err)

	wr := spawnWaveAgents(g, []db.GroupTemplateAgent{
		{Name: "reused"},
		{Name: "unroled", SpawnProfile: "vanished"},
		{Name: "prompted", SpawnProfile: "prompted", SpawnProfileID: profileID},
	}, map[string]string{"crew-reused": "conv-reused"}, waveDeploy{
		cwd:                t.TempDir(),
		sharedWorktreePath: "/shared/wt",
	})

	require.Len(t, wr.Results, 3)
	names := []string{wr.Results[0].Name, wr.Results[1].Name, wr.Results[2].Name}
	assert.Equal(t, []string{"reused", "unroled", "prompted"}, names, "results keep template order")
	assert.Equal(t, 1, wr.Spawned)
	assert.Equal(t, 2, wr.Failed)
	assert.Equal(t, []string{"conv-reused"}, wr.SpawnedOrder)

	unroled := wr.Results[1]
	assert.Equal(t, "invalid_profile", unroled.ErrorKind, unroled.Error)
	assert.Contains(t, unroled.Error, `"vanished"`)
	assert.Empty(t, unroled.WorktreePath, "a refused member names no worktree")
	assert.Nil(t, unroled.Resolved, "a roles refusal carries no launch echo")

	prompted := wr.Results[2]
	assert.Equal(t, "invalid_prompt", prompted.ErrorKind, prompted.Error)
	assert.Contains(t, prompted.Error, `"no-such-prompt"`)
	assert.Empty(t, prompted.WorktreePath)
}

func TestSpawnWaveAgents_CwdWriteProofFailureIsCountedWithoutPaths(t *testing.T) {
	g := waveStepsPinGroup(t)
	repo := waveStepsPinRepo(t)

	wr := spawnWaveAgents(g, []db.GroupTemplateAgent{{Name: "worker"}}, nil, waveDeploy{
		cwd:               repo,
		perAgentWorktrees: &db.WavePerAgentWorktrees{Repo: repo, BranchPrefix: "pin/", WorktreeAsCwd: true},
		proofToken:        testProofToken,
		proofDirs:         []string{filepath.Dir(repo)}, // the worktree's repository is not write-proofed
	})

	require.Len(t, wr.Results, 1)
	res := wr.Results[0]
	assert.Contains(t, res.Error, "prepare cwd write-proof: worktree repository ")
	assert.Empty(t, res.ErrorKind)
	assert.Empty(t, res.WorktreePath)
	assert.Empty(t, res.WorktreeBranch)
	assert.Equal(t, 1, wr.Failed)
	assert.Zero(t, wr.Spawned)

}

// A member whose own worktree is its cwd gets a write-proof marker planted
// there before its saved prompts are composed. When composing them fails, the
// member is refused and the marker must not be left behind.
func TestSpawnWaveAgents_PromptRefusalRemovesThePlantedCwdMarker(t *testing.T) {
	g := waveStepsPinGroup(t)
	repo := waveStepsPinRepo(t)
	profileID, err := db.CreateSpawnProfile(&db.SpawnProfile{
		Name: "prompted", PromptRefs: []string{"no-such-prompt"},
	})
	require.NoError(t, err)

	wr := spawnWaveAgents(g, []db.GroupTemplateAgent{
		{Name: "worker", SpawnProfile: "prompted", SpawnProfileID: profileID},
	}, nil, waveDeploy{
		cwd:               repo,
		perAgentWorktrees: &db.WavePerAgentWorktrees{Repo: repo, BranchPrefix: "pin/", WorktreeAsCwd: true},
		proofToken:        testProofToken,
		proofDirs:         []string{repo}, // the worktrees' repository is proofed
	})

	require.Len(t, wr.Results, 1)
	res := wr.Results[0]
	require.Equal(t, "invalid_prompt", res.ErrorKind, res.Error)
	assert.Equal(t, 1, wr.Failed)
	worktrees, err := filepath.Glob(filepath.Join(filepath.Dir(repo), "*"))
	require.NoError(t, err)
	require.Greater(t, len(worktrees), 1, "the member's worktree was cut beside the repo: %v", worktrees)
	markers, err := filepath.Glob(filepath.Join(filepath.Dir(repo), "*", dirWriteProofFilePrefix+testProofToken))
	require.NoError(t, err)
	assert.Empty(t, markers, "the refused member's cwd marker is removed")
}

// A per-agent worktree is vouched for when it shares a Git common dir with the
// proofed source checkout, whatever that checkout's layout: the main worktree,
// a linked worktree, or a --separate-git-dir repository. An unrelated
// repository is refused.
func TestPreparePerAgentCwdWriteProof_RepositoryLayouts(t *testing.T) {
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	newRepo := func(t *testing.T, initArgs ...string) (repo string) {
		root := testutil.CanonicalTempDir(t)
		repo = filepath.Join(root, "repo")
		require.NoError(t, os.MkdirAll(repo, 0o755))
		git(repo, append([]string{"init", "-q"}, initArgs...)...)
		git(repo, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false",
			"commit", "-q", "--allow-empty", "-m", "init")
		git(repo, "branch", "-M", "main")
		return repo
	}
	check := func(t *testing.T, proofDirs []string, source, cwd string) error {
		resolved, dirs, cleanup, err := preparePerAgentWorktreeWriteProof(testProofToken, proofDirs, source, cwd)
		if err != nil {
			return err
		}
		t.Cleanup(cleanup)
		assert.Equal(t, cwd, resolved)
		gitDir, err := harness.GitDir(cwd)
		require.NoError(t, err)
		gitDir, err = filepath.EvalSymlinks(gitDir)
		require.NoError(t, err)
		// The worktree and its admin dir are both granted at launch, so both
		// are vouched for and marked.
		for _, dir := range []string{cwd, gitDir} {
			assert.Contains(t, dirs, dir)
			assert.FileExists(t, filepath.Join(dir, dirWriteProofFilePrefix+testProofToken))
		}
		cleanup()
		assert.NoFileExists(t, filepath.Join(gitDir, dirWriteProofFilePrefix+testProofToken))
		return nil
	}

	t.Run("main worktree source", func(t *testing.T) {
		repo := newRepo(t)
		wt, err := addedWorktree(repo, "member", "main", "")
		require.NoError(t, err)
		require.NoError(t, check(t, []string{repo}, repo, wt))
	})
	t.Run("linked worktree source", func(t *testing.T) {
		repo := newRepo(t)
		source, err := addedWorktree(repo, "source", "main", "")
		require.NoError(t, err)
		wt, err := addedWorktree(source, "member", "main", "")
		require.NoError(t, err)
		require.NoError(t, check(t, []string{source, repo}, source, wt))
	})
	t.Run("separate git dir", func(t *testing.T) {
		gitDir := filepath.Join(testutil.CanonicalTempDir(t), "meta.git")
		repo := newRepo(t, "--separate-git-dir", gitDir)
		_, err := addedWorktree(repo, "member", "main", "")
		require.ErrorContains(t, err, "config core.worktree", "nothing there says whose it is")
		git(repo, "config", "core.worktree", repo)
		wt, err := addedWorktree(repo, "member", "main", "")
		require.NoError(t, err)
		// The template challenge proves the separate common dir too (it is the
		// repository grant for a non-".git" common dir).
		require.NoError(t, check(t, []string{repo, gitDir}, repo, wt))
	})
	t.Run("admin dir outside every proofed dir is not vouched", func(t *testing.T) {
		// The proofed source is a linked worktree; the new worktree's admin
		// dir lives in the main repository's .git, which was not proofed.
		repo := newRepo(t)
		source, err := addedWorktree(repo, "source", "main", "")
		require.NoError(t, err)
		wt, err := addedWorktree(source, "member", "main", "")
		require.NoError(t, err)
		_, dirs, cleanup, err := preparePerAgentWorktreeWriteProof(testProofToken, []string{source}, source, wt)
		require.NoError(t, err)
		t.Cleanup(cleanup)
		gitDir, err := harness.GitDir(wt)
		require.NoError(t, err)
		gitDir, err = filepath.EvalSymlinks(gitDir)
		require.NoError(t, err)
		assert.Contains(t, dirs, wt)
		assert.NotContains(t, dirs, gitDir)
		assert.NoFileExists(t, filepath.Join(gitDir, dirWriteProofFilePrefix+testProofToken))
	})
	t.Run("unrelated repository is refused", func(t *testing.T) {
		repo := newRepo(t)
		other := newRepo(t)
		err := check(t, []string{repo}, repo, other)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not belong to repository")
	})
}

// testProofToken has the shape of a daemon-minted write-proof token.
const testProofToken = "0123456789abcdef0123456789abcdef"

func TestPreparePerAgentWorktreeWriteProof_RejectsMalformedToken(t *testing.T) {
	_, _, _, err := preparePerAgentWorktreeWriteProof("../x", nil, t.TempDir(), t.TempDir())
	require.Error(t, err)
}

// A per-agent worktree is a checkout of a branch the caller may control, and
// the caller knows the proof token. A symlink committed at the marker name must
// fail the proof, not be followed: the daemon must never truncate its target.
func TestPreparePerAgentWorktreeWriteProof_RefusesPlantedMarkerSymlink(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false",
			"commit", "-q", "--allow-empty", "-m", "init"},
		{"branch", "-M", "main"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	wt, err := addedWorktree(repo, "member", "main", "")
	require.NoError(t, err)

	victim := filepath.Join(root, "victim")
	require.NoError(t, os.WriteFile(victim, []byte("keep me"), 0o600))
	require.NoError(t, os.Symlink(victim, filepath.Join(wt, dirWriteProofFilePrefix+testProofToken)))

	_, _, _, err = preparePerAgentWorktreeWriteProof(testProofToken, []string{repo}, repo, wt)
	require.Error(t, err)
	got, err := os.ReadFile(victim)
	require.NoError(t, err)
	assert.Equal(t, "keep me", string(got), "the symlink target must not be truncated")
}

// A deployment that ends between two agents of a wave starts none of the rest.
func TestSpawnWaveAgents_StopsWhenTheDeploymentEnds(t *testing.T) {
	g := waveStepsPinGroup(t)
	asked := 0
	wr := spawnWaveAgents(g, []db.GroupTemplateAgent{{Name: "first"}, {Name: "second"}},
		map[string]string{"crew-first": "conv-first", "crew-second": "conv-second"},
		waveDeploy{cwd: t.TempDir(), over: func() (bool, error) { asked++; return asked == 2, nil }})
	assert.True(t, wr.Ended)
	assert.Equal(t, []string{"conv-first"}, wr.SpawnedOrder)
}
