package agentd_test

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: a SANDBOXED agent asks the daemon to prepare the worktree
// behind `--worktree feat-x`. The git commands run in the daemon, not in
// the caller — which is the whole point: the caller's own filesystem
// restrictions have nothing to do with a checkout it never touches. What
// stands in their place is the dir write-proof: before creating
// anything, the daemon challenges the caller over the repo. NOT over the
// directory the worktree lands in: that is the folder holding the repo
// (often ~/src, full of unrelated repositories) which a sandboxed agent is
// deliberately not granted, and the daemon only ever creates the sibling
// at its fixed, repo-derived location.
func TestSpawnWorktreePrepare_AgentProvesRepoThenDaemonCreates(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtpr-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)

	repo, repoParent := initRepoOnMain(t)
	body := map[string]any{"repo": repo, "branch": "feat-x", "base": "main"}

	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body))
	assert.ElementsMatch(t, []string{repo}, ch.WriteProof.Dirs,
		"creating a worktree is proved against the repo only, not the folder that holds it")

	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body)
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var resp agentwire.WorktreePrepareResponse
	testharness.DecodeJSON(t, rec, &resp)
	assert.True(t, resp.Created, "a fresh worktree was cut")
	assert.NotEmpty(t, resp.DiscardToken, "a created worktree is addressable for teardown")

	wantPath := filepath.Join(repoParent, "repo-feat-x")
	assert.Equal(t, wantPath, resp.Path, "default sibling worktree path")
	info, statErr := os.Stat(wantPath)
	require.NoErrorf(t, statErr, "the daemon should have created %s", wantPath)
	assert.True(t, info.IsDir(), "worktree path should be a directory")

	// A second prepare for the same branch reuses it — no proof needed,
	// nothing created.
	rec = agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare",
		map[string]any{"repo": repo, "branch": "feat-x"})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var reuse agentwire.WorktreePrepareResponse
	testharness.DecodeJSON(t, rec, &reuse)
	assert.False(t, reuse.Created, "an existing worktree on the branch is reused")
	assert.Equal(t, resp.Path, reuse.Path, "reuse returns the same path")
	assert.Empty(t, reuse.DiscardToken,
		"a reused worktree is not this caller's to discard — no token")

	// The discard token from the create call takes it back down, branch
	// and all — the daemon cut that branch for this worktree.
	rec = agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/discard",
		map[string]any{"token": resp.DiscardToken})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var discarded agentwire.WorktreeDiscardResponse
	testharness.DecodeJSON(t, rec, &discarded)
	assert.True(t, discarded.Removed, "the worktree directory is removed")
	assert.True(t, discarded.BranchDeleted, "the branch cut for it goes with it")
	_, statErr = os.Stat(wantPath)
	assert.Truef(t, os.IsNotExist(statErr), "worktree dir should be gone; stat err=%v", statErr)
	assert.NotContains(t, worktree.BranchesIn(repo), "feat-x", "branch should be gone")

	// The token is single-use: a second discard finds nothing.
	rec = agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/discard",
		map[string]any{"token": resp.DiscardToken})
	assert.Equal(t, http.StatusNotFound, rec.Code, "a spent discard token is not re-usable")
}

// Only the worktree that was made is taken back, not one that's at its path now.
func TestSpawnWorktreeDiscard_onlyWhatWasMade(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const conv = "parent-dowm-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", conv, harness.DefaultName, harness.ClaudeSandboxInherit)
	repo, parent := initRepoOnMain(t)
	other, otherParent := initRepoOnMain(t)
	rec := agentReqProof(t, f, conv, http.MethodPost, "/v1/worktrees/prepare", map[string]any{"repo": repo, "branch": "feat", "base": "main"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var made agentwire.WorktreePrepareResponse
	testharness.DecodeJSON(t, rec, &made)
	require.Equal(t, filepath.Join(parent, "repo-feat"), made.Path)

	theirs, err := worktree.AddWorktreeIn(other, "feat", "main", filepath.Join(otherParent, "repo-feat"))
	require.NoError(t, err)
	unsaved := filepath.Join(theirs.Path, "unsaved")
	require.NoError(t, os.WriteFile(unsaved, nil, 0o600))
	require.NoError(t, os.Rename(parent, parent+"-aside"))
	require.NoError(t, os.Symlink(otherParent, parent))
	t.Cleanup(func() { _ = os.Remove(parent); _ = os.Rename(parent+"-aside", parent) })
	rec = agentReq(t, f, conv, http.MethodPost, "/v1/worktrees/discard", map[string]any{"token": made.DiscardToken})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.FileExists(t, unsaved)
	assert.Contains(t, worktree.BranchesIn(other), "feat")
}

// Scenario: the negative half of the same guarantee — an agent that
// does NOT answer the challenge gets nothing. This is the assertion that
// catches a future refactor dropping the proof gate: the caller retries
// with a token but without creating the proof files, and the daemon must
// refuse and leave the repo untouched (no worktree, no branch).
func TestSpawnWorktreePrepare_UnprovedAgentCreatesNothing(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtnp-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)

	repo, repoParent := initRepoOnMain(t)
	body := map[string]any{"repo": repo, "branch": "feat-x", "base": "main"}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body))

	// Retry with the token but WITHOUT writing the proof files — the
	// shape of an agent whose sandbox cannot write those directories.
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body)
	require.Equalf(t, http.StatusForbidden, rec.Code, "body=%s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "write-permission proof file",
		"the refusal should name what is missing")

	_, statErr := os.Stat(filepath.Join(repoParent, "repo-feat-x"))
	assert.Truef(t, os.IsNotExist(statErr), "nothing should have been created; stat err=%v", statErr)
	assert.NotContains(t, worktree.BranchesIn(repo), "feat-x", "no branch should have been cut")
}

// Scenario: what the caller proved is what the worktree is made in. When another
// repository is at the path afterwards, nothing is made in either.
func TestSpawnWorktreePrepare_StaysWithTheProvedRepository(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtsp-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)

	repo, repoParent := initRepoOnMain(t)
	other, _ := initRepoOnMain(t)
	moved := filepath.Join(repoParent, "moved")
	agentd.SetWorktreePrepareStepsForTest(t, func() {
		require.NoError(t, os.Rename(repo, moved))
		require.NoError(t, os.Symlink(other, repo))
	}, nil)

	body := map[string]any{"repo": repo, "branch": "feat-x", "base": "main"}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body))
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body)
	require.Equalf(t, http.StatusBadRequest, rec.Code, "body=%s", rec.Body.String())

	assert.NoDirExists(t, filepath.Join(repoParent, "repo-feat-x"))
	assert.NotContains(t, worktree.BranchesIn(other), "feat-x")
	assert.NotContains(t, worktree.BranchesIn(moved), "feat-x")
}

// Scenario: the daemon vouches for the folder that it made, not for what is at its
// path later: a spawn there asks for a proof of its own.
func TestSpawnWorktreePrepare_VouchesOnlyForWhatItMade(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtvm-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)

	repo, repoParent := initRepoOnMain(t)
	other, _ := initRepoOnMain(t)
	made := filepath.Join(repoParent, "repo-feat-x")
	agentd.SetWorktreePrepareStepsForTest(t, nil, func() {
		require.NoError(t, os.Rename(made, made+"-moved"))
		require.NoError(t, os.Symlink(other, made))
	})

	body := map[string]any{"repo": repo, "branch": "feat-x", "base": "main"}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body))
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", body)
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	spawn := decodeWriteProofChallenge(t, agentReq(t, f, parentConv, http.MethodPost, "/v1/groups/alpha/spawn",
		map[string]any{"name": "worker", "cwd": made}))
	assert.Contains(t, spawn.WriteProof.Dirs, other)
}

// Scenario: the worktree was cut on a branch that already existed. The
// discard removes the directory it created and leaves the branch alone —
// deleting it would destroy work the caller never asked this endpoint to
// create.
func TestSpawnWorktreeDiscard_KeepsAPreExistingBranch(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const caller = "owner-wtkb-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", caller, harness.DefaultName, harness.ClaudeSandboxOff)

	repo, repoParent := initRepoOnMain(t)
	gitInRepo(t, repo, "branch", "feat-x")

	rec := agentReq(t, f, caller, http.MethodPost, "/v1/worktrees/prepare",
		map[string]any{"repo": repo, "branch": "feat-x"})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var prepared agentwire.WorktreePrepareResponse
	testharness.DecodeJSON(t, rec, &prepared)
	require.True(t, prepared.Created, "an existing branch with no worktree still needs one cut")

	rec = agentReq(t, f, caller, http.MethodPost, "/v1/worktrees/discard",
		map[string]any{"token": prepared.DiscardToken})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var discarded agentwire.WorktreeDiscardResponse
	testharness.DecodeJSON(t, rec, &discarded)
	assert.True(t, discarded.Removed, "the worktree directory is removed")
	assert.False(t, discarded.BranchDeleted, "a branch we did not cut is not ours to delete")
	assert.Contains(t, worktree.BranchesIn(repo), "feat-x", "the pre-existing branch survives")
	_, statErr := os.Stat(filepath.Join(repoParent, "repo-feat-x"))
	assert.Truef(t, os.IsNotExist(statErr), "worktree dir should be gone; stat err=%v", statErr)
}

// gitInRepo runs a git command in repo and fails the test on error.
func gitInRepo(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// Scenario: one agent may not discard a worktree another agent prepared.
// The token is the only address the endpoint accepts, and it is bound to
// the caller that minted it — a removal surface must not be steerable by
// a bystander who guesses (or is handed) someone else's token.
func TestSpawnWorktreeDiscard_RefusesAnotherAgentsToken(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const owner = "owner-wtdc-aaaa-bbbb-cccc-111111111111"
	const bystander = "other-wtdc-aaaa-bbbb-cccc-222222222222"
	haveSpawnCapableSandboxParent(t, f, "alpha", owner, harness.DefaultName, harness.ClaudeSandboxOff)
	haveSpawnCapableSandboxParent(t, f, "alpha", bystander, harness.DefaultName, harness.ClaudeSandboxOff)

	repo, repoParent := initRepoOnMain(t)
	rec := agentReq(t, f, owner, http.MethodPost, "/v1/worktrees/prepare",
		map[string]any{"repo": repo, "branch": "feat-x"})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var prepared agentwire.WorktreePrepareResponse
	testharness.DecodeJSON(t, rec, &prepared)
	require.True(t, prepared.Created)

	rec = agentReq(t, f, bystander, http.MethodPost, "/v1/worktrees/discard",
		map[string]any{"token": prepared.DiscardToken})
	assert.Equal(t, http.StatusNotFound, rec.Code, "a foreign token addresses nothing")
	_, statErr := os.Stat(filepath.Join(repoParent, "repo-feat-x"))
	assert.NoError(t, statErr, "the worktree must survive the refused discard")
}

// Scenario: the checkout fails half-way — `git worktree add -b` creates
// the branch ref BEFORE it populates the directory, so the branch
// survives a failure the directory does not. Left behind, it silently
// turns the next attempt into a reuse-this-branch spawn that ignores
// --worktree-base, which is how a worker ends up on a stale tree. The
// daemon rolls the branch back with the checkout.
//
// The failure is induced the way it happens for real: the directory the
// worktree would land in cannot be written (here the repo's parent is
// read-only; in the field it was a sandbox denying one tracked path).
func TestSpawnCLI_WorktreeBranchRolledBackWhenCheckoutFails(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	bridgeAgentClientToMux(t, f.Mux)

	if os.Geteuid() == 0 {
		// Mode bits do not bind root, so the checkout would succeed and
		// this test would assert the opposite of what happens.
		t.Skip("read-only directory does not stop root")
	}

	repo, parent := initRepoOnMain(t)
	require.NoError(t, os.Chmod(parent, 0o555), "make the worktree's parent read-only")
	// Restore write access so t.TempDir()'s own cleanup can run.
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	stderr := new(bytes.Buffer)
	resp, rc := agent.RunSpawn(
		&agent.SpawnParams{Group: "alpha", Name: "worker", Cwd: repo, Worktree: "feat-x", WorktreeBase: "main"},
		new(bytes.Buffer), stderr, new(bytes.Buffer),
	)
	require.Nilf(t, resp, "a failed worktree checkout spawns nothing; stderr=%s", stderr.String())
	require.NotEqual(t, 0, rc, "a failed worktree checkout is a non-zero rc")

	assert.NotContainsf(t, worktree.BranchesIn(repo), "feat-x",
		"the branch the failed checkout cut must be rolled back; branches=%v",
		worktree.BranchesIn(repo))
	_, statErr := os.Stat(filepath.Join(parent, "repo-feat-x"))
	assert.Truef(t, os.IsNotExist(statErr), "no worktree dir should survive; stat err=%v", statErr)
}

// Scenario: the operator's case behind the narrowed repository grant. A
// sandboxed agent working in a repository can write the repository, not the
// folder holding it (~/src, full of unrelated repositories). It still gets a
// sibling worktree and an agent launched into it: the daemon creates the
// worktree after the agent proves the repository, and then vouches for that
// worktree in the spawn's write-proof, so the agent is never asked to write
// a directory beside the repository.
func TestSpawnWorktreePrepare_AgentSpawnsIntoDaemonCreatedWorktree(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtsp-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)

	repo, repoParent := initRepoOnMain(t)
	prepare := map[string]any{"repo": repo, "branch": "feat-y", "base": "main", "group": "alpha"}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", prepare))
	assert.Equal(t, []string{repo}, ch.WriteProof.Dirs)
	answerChallenge(t, ch)
	prepare["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/worktrees/prepare", prepare)
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var wt agentwire.WorktreePrepareResponse
	testharness.DecodeJSON(t, rec, &wt)
	require.True(t, wt.Created)
	gitDir, err := harness.GitDir(wt.Path)
	require.NoError(t, err)

	spawn := map[string]any{
		"name": "wt-worker", "cwd": wt.Path,
		"worktree_path": wt.Path, "worktree_branch": "feat-y",
		"harness": harness.DefaultName, "sandbox": harness.ClaudeSandboxOn,
	}
	ch = decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/groups/alpha/spawn", spawn))
	assert.ElementsMatch(t, []string{repo}, ch.WriteProof.Dirs,
		"the daemon-created worktree and its admin dir are vouched for, and the folder holding the repo is never asked for")
	answerChallenge(t, ch)
	spawn["write_proof_token"] = ch.WriteProof.Token
	rec = agentReq(t, f, parentConv, http.MethodPost, "/v1/groups/alpha/spawn", spawn)
	require.Equalf(t, http.StatusOK, rec.Code, "spawn into the prepared worktree; body=%s", rec.Body.String())
	var resp struct {
		ConvID string `json:"conv_id"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	writeDirs, ok := f.World.SpawnGitWorktreeWriteDirs(resp.ConvID)
	require.True(t, ok)
	assert.Equal(t, []string{repo, gitDir}, writeDirs,
		"the child gets the main worktree and its own Git admin dir, not the folder holding the repo")
	assert.NotContains(t, writeDirs, repoParent)
	assertNoDirWriteProofMarkers(t, wt.Path)
	assertNoDirWriteProofMarkers(t, repo)
}

// Scenario: a sibling worktree the daemon did NOT create for this caller —
// one that already existed, or that the caller registered itself by writing
// the repository's .git. The daemon cannot vouch for where it points, so the
// caller must prove it like any other launch directory.
func TestSpawnWorktree_ForeignSiblingWorktreeIsNotVouched(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtfs-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)

	repo, _ := initRepoOnMain(t)
	wtDir, err := addedWorktree(repo, "feat-z", "main", "")
	require.NoError(t, err)
	wtDir, err = filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)

	spawn := map[string]any{
		"name": "wt-worker", "cwd": wtDir,
		"harness": harness.DefaultName, "sandbox": harness.ClaudeSandboxOn,
	}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/groups/alpha/spawn", spawn))
	assert.Contains(t, ch.WriteProof.Dirs, wtDir,
		"a worktree the daemon did not create for this caller must be proved")
}

// addedWorktree makes a worktree as the daemon does, for a test that needs only
// where it is.
func addedWorktree(repo, branch, base, path string) (string, error) {
	added, err := worktree.AddWorktreeIn(repo, branch, base, path)
	return added.Path, err
}
