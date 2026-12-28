package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// These tests exercise the spawn-dir write-proof (spawn_dir_proof.go) at the
// raw wire surface — agentReq/humanReq bypass the Flow.do harness that
// answers challenges transparently, so the 403 challenge/verify handshake
// itself is visible. The transparent path (what a CLI user experiences) is
// covered by TestSpawnDirProof_HarnessAnswersTransparently and by every
// pre-existing agent-caller spawn flow test, which now ride the same dance.

// writeProofChallengeResp mirrors the daemon's 403 challenge body.
type writeProofChallengeResp struct {
	Code       string `json:"code"`
	Error      string `json:"error"`
	WriteProof struct {
		Token    string   `json:"token"`
		Filename string   `json:"filename"`
		Dirs     []string `json:"dirs"`
	} `json:"write_proof"`
}

// decodeWriteProofChallenge asserts rec is a write_proof_required 403 and
// returns the parsed challenge.
func decodeWriteProofChallenge(t *testing.T, rec *httptest.ResponseRecorder) writeProofChallengeResp {
	t.Helper()
	require.Equalf(t, http.StatusForbidden, rec.Code, "expected challenge; body=%s", rec.Body.String())
	var ch writeProofChallengeResp
	testharness.DecodeJSON(t, rec, &ch)
	require.Equal(t, "write_proof_required", ch.Code, "body=%s", rec.Body.String())
	require.NotEmpty(t, ch.WriteProof.Token)
	require.Equal(t, ".tclaude-write-proof-"+ch.WriteProof.Token, ch.WriteProof.Filename)
	require.NotEmpty(t, ch.WriteProof.Dirs)
	return ch
}

// answerChallenge creates the proof file in every challenged dir — what the
// CLI does from inside the calling agent's sandbox.
func answerChallenge(t *testing.T, ch writeProofChallengeResp) {
	t.Helper()
	for _, dir := range ch.WriteProof.Dirs {
		p := filepath.Join(dir, ch.WriteProof.Filename)
		require.NoError(t, os.WriteFile(p, nil, 0o600))
		t.Cleanup(func() { _ = os.Remove(p) })
	}
}

func setEffectiveSandboxWriteRoot(t *testing.T, convID, writeRoot string) {
	t.Helper()
	agentID, _, err := db.EnsureAgentForConv(convID, "test:sandbox-write-root")
	require.NoError(t, err)
	effective, err := sandboxpolicy.Resolve(sandboxpolicy.Scopes{Global: &sandboxpolicy.Profile{
		Name: "lifecycle-write-root",
		Filesystem: []sandboxpolicy.FilesystemGrant{{
			Path: writeRoot, Access: sandboxpolicy.AccessWrite,
		}},
	}})
	require.NoError(t, err)
	snapshot := sandboxpolicy.NewSnapshot(effective, nil)
	require.NoError(t, db.SetAgentEffectiveSandboxConfig(agentID, &snapshot))
}

// agentReqProof issues an agent-caller request and, if the daemon answers
// with a dir write-proof challenge, creates the proof files and retries once
// with the token folded into the body — the raw-wire equivalent of the CLI's
// transparent handling. body must be a map[string]any. Use it for agent
// callers on the proof-gated surfaces (spawn / clone / template instantiate /
// deploy / reinforce) when the test cares about what happens AFTER the proof,
// not the challenge itself.
func agentReqProof(t *testing.T, f *testharness.Flow, convID, method, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	rec := agentReq(t, f, convID, method, path, body)
	if rec.Code != http.StatusForbidden {
		return rec
	}
	var ch writeProofChallengeResp
	if json.Unmarshal(rec.Body.Bytes(), &ch) != nil || ch.Code != "write_proof_required" {
		return rec
	}
	answerChallenge(t, ch)
	retry := make(map[string]any, len(body)+1)
	for k, v := range body {
		retry[k] = v
	}
	retry["write_proof_token"] = ch.WriteProof.Token
	return agentReq(t, f, convID, method, path, retry)
}

// Scenario: a sandboxed agent spawns a worker into a directory of its
// choosing. The daemon first refuses with a write-proof challenge; after the
// agent creates the token-named file there, the identical request with the
// token succeeds, the spawned session lands in the (symlink-resolved)
// challenged dir, and the daemon has consumed the proof file.
func TestSpawnDirProof_ChallengeThenVerifiedSpawn(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp1-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	dir := t.TempDir()
	body := map[string]any{"name": "worker", "cwd": dir}

	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	ch := decodeWriteProofChallenge(t, rec)
	resolvedDir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	require.Equal(t, []string{resolvedDir}, ch.WriteProof.Dirs,
		"challenge must name the symlink-resolved spawn dir")

	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec = agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved retry must spawn; body=%s", rec.Body.String())

	var resp struct {
		ConvID string `json:"conv_id"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	require.NotEmpty(t, resp.ConvID)
	sess, err := db.FindSessionByConvID(resp.ConvID)
	require.NoError(t, err)
	require.NotNil(t, sess)
	assert.Equal(t, resolvedDir, sess.Cwd, "spawn must be pinned to the verified resolved dir")

	_, statErr := os.Lstat(filepath.Join(resolvedDir, ch.WriteProof.Filename))
	assert.True(t, os.IsNotExist(statErr), "daemon must consume the proof file")
}

// Regression: an ungranted sandboxed agent uses --ask-human to spawn. The
// first approved POST reaches the dir write-proof challenge; the proved retry
// is the same logical operation and must reuse that one-shot approval instead
// of raising a second access request with a new popup ID.
func TestSpawnDirProof_AskHumanApprovalContinuesAcrossProvedRetry(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	approvalCalls, restoreApproval := agentd.StubCountingApprovalForTest(true)
	t.Cleanup(restoreApproval)

	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-askh-aaaa-bbbb-cccc-111111111111"
	f.HaveMember("alpha", parent)
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:                 "sess-parent-askh",
		TmuxSession:        "tmux-parent-askh",
		ConvID:             parent,
		Cwd:                f.World.HomeDir,
		Status:             "running",
		Harness:            harness.DefaultName,
		HarnessBuiltinMode: harness.ClaudeSandboxInherit,
		ApprovalPolicy:     "bypassPermissions",
	}))

	dir := t.TempDir()
	body := map[string]any{"name": "worker", "cwd": dir}
	firstReq := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/alpha/spawn", body), parent)
	firstReq.Header.Set("X-Tclaude-Ask-Human", "30s")
	first := testharness.Serve(f.Mux, firstReq)
	challenge := decodeWriteProofChallenge(t, first)
	require.Equal(t, int32(1), approvalCalls(), "initial permission gate should ask once")

	answerChallenge(t, challenge)
	body["write_proof_token"] = challenge.WriteProof.Token
	retryReq := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/alpha/spawn", body), parent)
	retryReq.Header.Set("X-Tclaude-Ask-Human", "30s")
	retry := testharness.Serve(f.Mux, retryReq)
	require.Equalf(t, http.StatusOK, retry.Code, "proved retry must spawn; body=%s", retry.Body.String())
	assert.Equal(t, int32(1), approvalCalls(), "proved retry must reuse the original one-shot approval")
}

// The continuation is not a generic permission token: changing an
// action-bearing field between the challenge and retry must run the human gate
// again, even when the proof token and directory set are otherwise valid.
func TestSpawnDirProof_AskHumanContinuationRejectsChangedOperation(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	approvalCalls, restoreApproval := agentd.StubCountingApprovalForTest(true)
	t.Cleanup(restoreApproval)

	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-askh-change-bbbb-cccc-111111111111"
	f.HaveMember("alpha", parent)
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:                 "sess-parent-askh-change",
		TmuxSession:        "tmux-parent-askh-change",
		ConvID:             parent,
		Cwd:                f.World.HomeDir,
		Status:             "running",
		Harness:            harness.DefaultName,
		HarnessBuiltinMode: harness.ClaudeSandboxInherit,
		ApprovalPolicy:     "bypassPermissions",
	}))

	dir := t.TempDir()
	body := map[string]any{"name": "approved-worker", "cwd": dir}
	firstReq := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/alpha/spawn", body), parent)
	firstReq.Header.Set("X-Tclaude-Ask-Human", "30s")
	challenge := decodeWriteProofChallenge(t, testharness.Serve(f.Mux, firstReq))
	answerChallenge(t, challenge)

	body["name"] = "changed-worker"
	body["write_proof_token"] = challenge.WriteProof.Token
	retryReq := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/alpha/spawn", body), parent)
	retryReq.Header.Set("X-Tclaude-Ask-Human", "30s")
	retry := testharness.Serve(f.Mux, retryReq)
	require.Equalf(t, http.StatusOK, retry.Code, "changed request may proceed only after fresh approval; body=%s", retry.Body.String())
	assert.Equal(t, int32(2), approvalCalls(), "changed operation must not inherit the first request's approval")
}

// Scenario: the agent obtains a challenge but cannot (or does not) create
// the proof file — the exact posture of a sandboxed agent aiming a child at
// a directory outside its own write set. The retry is refused.
func TestSpawnDirProof_MissingProofRefused(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp2-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	dir := t.TempDir()
	body := map[string]any{"name": "worker", "cwd": dir}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))

	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusForbidden, rec.Code, "body=%s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "write_proof_failed")
	assert.Equal(t, 1, memberCount(t, "alpha"),
		"refused spawn must not enroll anyone beyond the pre-existing parent")
}

// Scenario: agent B tries to ride agent A's token (with the proof file in
// place). The token is bound to the conv it was minted for, so B gets a
// fresh challenge of its own instead of a spawn.
func TestSpawnDirProof_TokenBoundToCaller(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentA = "parent-wrpa-aaaa-bbbb-cccc-111111111111"
	const parentB = "parent-wrpb-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentA, harness.DefaultName, harness.ClaudeSandboxInherit)
	haveSpawnCapableSandboxParent(t, f, "alpha", parentB, harness.DefaultName, harness.ClaudeSandboxInherit)

	dir := t.TempDir()
	body := map[string]any{"name": "worker", "cwd": dir}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentA, http.MethodPost, "/v1/groups/alpha/spawn", body))
	answerChallenge(t, ch)

	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentB, http.MethodPost, "/v1/groups/alpha/spawn", body)
	fresh := decodeWriteProofChallenge(t, rec)
	assert.NotEqual(t, ch.WriteProof.Token, fresh.WriteProof.Token,
		"a foreign token must yield a fresh challenge, not a spawn")
}

// Scenario: a verified token is replayed for a second spawn. Tokens are
// single-use — the replay gets a fresh challenge.
func TestSpawnDirProof_TokenSingleUse(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp3-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	dir := t.TempDir()
	body := map[string]any{"name": "worker", "cwd": dir}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code, "first proved spawn; body=%s", rec.Body.String())

	answerChallenge(t, ch) // re-create the file; the token must still be dead
	rec = agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	decodeWriteProofChallenge(t, rec)
}

// Scenario: the challenged path is swapped from one symlink target to
// another between challenge and retry. Verification re-resolves the request
// dirs and compares them to the challenged set, so the swap yields a fresh
// challenge for the NEW target — never a spawn pinned by a stale proof.
func TestSpawnDirProof_SymlinkSwapRefused(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp4-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	link := filepath.Join(base, "dir")
	require.NoError(t, os.Mkdir(dirA, 0o755))
	require.NoError(t, os.Mkdir(dirB, 0o755))
	require.NoError(t, os.Symlink(dirA, link))

	body := map[string]any{"name": "worker", "cwd": link}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	resolvedA, err := filepath.EvalSymlinks(dirA)
	require.NoError(t, err)
	require.Equal(t, []string{resolvedA}, ch.WriteProof.Dirs)

	// Swap the link to B and place the proof where the attacker CAN write.
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(dirB, link))
	require.NoError(t, os.WriteFile(filepath.Join(dirB, ch.WriteProof.Filename), nil, 0o600))

	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	fresh := decodeWriteProofChallenge(t, rec)
	resolvedB, err := filepath.EvalSymlinks(dirB)
	require.NoError(t, err)
	assert.Equal(t, []string{resolvedB}, fresh.WriteProof.Dirs,
		"the swap must surface as a fresh challenge for the new target")
}

// Scenario: a spawn that names a worktree dir alongside the cwd must prove
// both — the worktree is where the welcome points the child's code work.
func TestSpawnDirProof_WorktreeDirAlsoChallenged(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp5-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	cwd, wt := t.TempDir(), t.TempDir()
	body := map[string]any{"name": "worker", "cwd": cwd, "worktree_path": wt, "worktree_branch": "feat"}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	rc, err := filepath.EvalSymlinks(cwd)
	require.NoError(t, err)
	rw, err := filepath.EvalSymlinks(wt)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{rc, rw}, ch.WriteProof.Dirs)

	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
}

func TestSpawnDirProof_ProfileRootDoesNotRequireDirectoryEntryWrite(t *testing.T) {
	f := newFlow(t)
	group := f.HaveGroup("alpha")
	const parent = "parent-profile-root-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, group.Name, parent,
		harness.DefaultName, harness.ClaudeSandboxInherit)

	profileRoot, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Chmod(profileRoot, 0o555))
	t.Cleanup(func() { _ = os.Chmod(profileRoot, 0o755) })
	_, err = db.CreateSandboxProfile(&db.SandboxProfile{
		Name: "device-style-root",
		Filesystem: []db.SandboxFilesystemGrant{{
			Path: profileRoot, Access: "write",
		}},
	})
	require.NoError(t, err)
	_, err = db.SetAgentGroupSandboxProfile(group.Name, "device-style-root")
	require.NoError(t, err)
	setEffectiveSandboxWriteRoot(t, parent, profileRoot)

	cwd, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	body := map[string]any{"name": "worker", "cwd": cwd}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	assert.Equal(t, []string{cwd}, ch.WriteProof.Dirs,
		"profile roots are authorized by lineage, not by creating entries in the root")
	assert.NotContains(t, ch.WriteProof.Dirs, profileRoot)

	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code,
		"a valid profile root must not block agent-to-agent spawn; body=%s", rec.Body.String())
	assertNoDirWriteProofMarkers(t, profileRoot)
}

// Scenario: the human spawns into an arbitrary dir — no challenge, exactly
// as before. Humans are the trust root.
func TestSpawnDirProof_HumanExempt(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	rec := humanReq(t, f, http.MethodPost, "/v1/groups/alpha/spawn",
		map[string]any{"name": "worker", "cwd": t.TempDir()})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
}

// Scenario: a parent whose own launch sandbox is fully open (Claude `off`)
// can already write anywhere — no challenge.
func TestSpawnDirProof_UnsandboxedParentExempt(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp6-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxOff)

	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn",
		map[string]any{"name": "worker", "cwd": t.TempDir()})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
}

// Scenario: the child is Codex read-only — it gets no write access at its
// cwd, so there is no write grant to prove. No challenge.
func TestSpawnDirProof_ReadOnlyCodexChildExempt(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp7-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.CodexName, harness.SandboxManagedProfile)

	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn",
		map[string]any{"name": "worker", "cwd": t.TempDir(),
			"harness": harness.CodexName, "sandbox": harness.SandboxReadOnly})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
}

func TestSpawnDirProof_CodexManagedSpawnProvesAndPinsGitCommonDir(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrgc-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)
	repo, repoParent := initRepoOnMain(t)
	commonDir, err := harness.CodexGitCommonDir(repo)
	require.NoError(t, err)
	require.NotEmpty(t, commonDir)

	body := map[string]any{"name": "codex-worker", "cwd": repo, "harness": harness.CodexName}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	assert.ElementsMatch(t, []string{repo, commonDir}, ch.WriteProof.Dirs)
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved codex spawn; body=%s", rec.Body.String())

	var resp struct {
		ConvID string `json:"conv_id"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	require.NotEmpty(t, resp.ConvID)
	got, ok := f.World.SpawnCodexGitCommonDir(resp.ConvID)
	require.True(t, ok)
	assert.Equal(t, commonDir, got, "child launch must use the daemon-pinned common dir")
	pinned, ok := f.World.SpawnCodexGitCommonDirPinned(resp.ConvID)
	require.True(t, ok)
	assert.True(t, pinned, "managed Codex spawn must carry pin-presence")
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, commonDir)
	assertNoDirWriteProofMarkers(t, repoParent)
}

func TestSpawnDirProof_ClaudeSpawnProvesAndPinsWorktreeWriteDirs(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrcc-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)
	repo, repoParent := initRepoOnMain(t)
	commonDir, err := harness.GitCommonDir(repo)
	require.NoError(t, err)

	body := map[string]any{
		"name": "claude-worker", "cwd": repo,
		"harness": harness.DefaultName, "sandbox": harness.ClaudeSandboxOn,
	}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	// Only the repository itself and its .git: never repoParent, the folder
	// holding the repository (often ~/src, full of unrelated repositories).
	assert.ElementsMatch(t, []string{repo, commonDir}, ch.WriteProof.Dirs)
	assert.NotContains(t, ch.WriteProof.Dirs, repoParent)
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved claude spawn; body=%s", rec.Body.String())

	var resp struct {
		ConvID string `json:"conv_id"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	got, ok := f.World.SpawnCodexGitCommonDir(resp.ConvID)
	require.True(t, ok)
	assert.Equal(t, commonDir, got, "Claude launch must receive the same pinned repository layout")
	pinned, ok := f.World.SpawnCodexGitCommonDirPinned(resp.ConvID)
	require.True(t, ok)
	assert.True(t, pinned)
}

func TestSpawnDirProof_CodexManagedSpawnPinsEmptyGitCommonDir(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-empty-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)
	cwd := t.TempDir()

	body := map[string]any{"name": "codex-worker", "cwd": cwd, "harness": harness.CodexName}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	resolvedCwd, err := filepath.EvalSymlinks(cwd)
	require.NoError(t, err)
	assert.Equal(t, []string{resolvedCwd}, ch.WriteProof.Dirs)
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved codex spawn; body=%s", rec.Body.String())

	var resp struct {
		ConvID string `json:"conv_id"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	got, ok := f.World.SpawnCodexGitCommonDir(resp.ConvID)
	require.True(t, ok)
	assert.Empty(t, got)
	pinned, ok := f.World.SpawnCodexGitCommonDirPinned(resp.ConvID)
	require.True(t, ok)
	assert.True(t, pinned, "proved absence must remain distinguishable from an unpinned launch")
}

// Scenario: the challenge round-trip must not burn a spawn-rate slot — with
// a budget of ONE spawn per window, challenge + proved retry still lands,
// and only a SECOND spawn attempt is rate-limited (on its proved retry; the
// pre-claim proof gate answers the unproved attempt with a challenge).
func TestSpawnDirProof_ChallengeDoesNotBurnRateSlot(t *testing.T) {
	prev := agentd.SpawnMaxPerWindow
	agentd.SpawnMaxPerWindow = 1
	t.Cleanup(func() { agentd.SpawnMaxPerWindow = prev })

	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp8-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	dir := t.TempDir()
	body := map[string]any{"name": "worker", "cwd": dir}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body))
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code,
		"the challenge must not have consumed the single slot; body=%s", rec.Body.String())

	// Second spawn: fresh challenge, then the proved retry hits the limit.
	body2 := map[string]any{"name": "worker2", "cwd": dir}
	ch2 := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body2))
	answerChallenge(t, ch2)
	body2["write_proof_token"] = ch2.WriteProof.Token
	rec = agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body2)
	require.Equalf(t, http.StatusTooManyRequests, rec.Code, "body=%s", rec.Body.String())
}

// Scenario: the Flow harness (mirroring the CLI's transparent handling)
// makes an agent-caller spawn into a writable dir Just Work — the user-
// visible behaviour of `tclaude agent spawn` inside a sandbox that allows
// the target dir.
func TestSpawnDirProof_HarnessAnswersTransparently(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp9-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	dir := t.TempDir()
	resp := f.AsAgent(parent).SpawnWith("alpha", map[string]any{"name": "worker", "cwd": dir})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasPrefix(e.Name(), ".tclaude-write-proof-"),
			"no proof litter may remain after the dance")
	}
}

// Scenario: an agent with templates.instantiate deploys a whole team into a
// directory it cannot write. Without a proof answer the instantiate is
// refused with a challenge — closing the template bypass. This is the
// template twin of TestSpawnDirProof_MissingProofRefused.
func TestSpawnDirProof_TemplateInstantiateChallenged(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wtpl-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)
	require.NoError(t, db.GrantAgentPermission(parent, agentd.PermTemplatesUse, "test"))

	createBody := map[string]any{
		"name":   "team",
		"agents": []map[string]any{{"name": "worker"}},
	}
	require.Equalf(t, http.StatusCreated,
		humanReq(t, f, http.MethodPost, "/v1/templates", createBody).Code, "create template")

	dir := t.TempDir()
	body := map[string]any{"group_name": "team-cast", "cwd": dir}

	// Unanswered → challenge, and nothing is created.
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/templates/team/instantiate", body))
	resolvedDir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{resolvedDir}, ch.WriteProof.Dirs)
	assert.Nil(t, func() *db.AgentGroup { g, _ := db.GetAgentGroupByName("team-cast"); return g }(),
		"a challenged instantiate must not create the group")

	// Answered → the cast lands.
	rec := agentReqProof(t, f, parent, http.MethodPost, "/v1/templates/team/instantiate", body)
	require.Equalf(t, http.StatusCreated, rec.Code, "proved instantiate; body=%s", rec.Body.String())
	assert.Equal(t, 1, memberCount(t, "team-cast"))
}

// Per-agent worktrees are cut by the daemon beside the repository, and each
// member's launch is granted its worktree and that worktree's own Git admin dir
// (<repo>/.git/worktrees/<name>). The caller proves only the repository; the
// daemon vouches for what it created inside it, so the members launch.
func TestSpawnDirProof_TemplatePerAgentWorktreeVouchesDaemonCreatedDirs(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtpa-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)
	require.NoError(t, db.GrantAgentPermission(parentConv, agentd.PermTemplatesUse, "test"))
	repo, parentDir := initRepoOnMain(t)
	commonDir, err := harness.CodexGitCommonDir(repo)
	require.NoError(t, err)
	require.NotEmpty(t, commonDir)

	createBody := map[string]any{
		"name": "wt-team-proof",
		"agents": []map[string]any{
			{"name": "lead"},
			{"name": "dev"},
		},
	}
	require.Equalf(t, http.StatusCreated,
		humanReq(t, f, http.MethodPost, "/v1/templates", createBody).Code, "create template")

	body := map[string]any{
		"group_name": "wt-proof-cast",
		"cwd":        repo,
		"per_agent_worktrees": map[string]any{
			"repo":            repo,
			"branch_prefix":   "wtproof",
			"from_branch":     "main",
			"worktree_as_cwd": true,
		},
	}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/templates/wt-team-proof/instantiate", body))
	assert.ElementsMatch(t, []string{repo, commonDir}, ch.WriteProof.Dirs,
		"per-agent worktrees are cut by the daemon beside the repo, so only the repo is proofed")
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/templates/wt-team-proof/instantiate", body)
	require.Equalf(t, http.StatusCreated, rec.Code, "proved instantiate; body=%s", rec.Body.String())

	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equalf(t, 2, res.Spawned, "agents=%+v", res.Agents)
	require.Equal(t, 0, res.Failed)
	want := map[string]string{
		"lead": filepath.Join(parentDir, "repo-wtproof-lead"),
		"dev":  filepath.Join(parentDir, "repo-wtproof-dev"),
	}
	for _, a := range res.Agents {
		wantPath := want[a.Name]
		require.NotEmpty(t, wantPath, "unexpected agent %s", a.Name)
		require.NotEmpty(t, a.ConvID, "agent %s: %s", a.Name, a.Error)
		writeDirs, ok := f.World.SpawnGitWorktreeWriteDirs(a.ConvID)
		require.True(t, ok)
		adminDir := filepath.Join(commonDir, "worktrees", filepath.Base(wantPath))
		assert.ElementsMatch(t, []string{repo, adminDir}, writeDirs,
			"agent %s gets the main worktree and its own admin dir, never the folder holding the repo", a.Name)
		assertNoDirWriteProofMarkers(t, wantPath)
		assertNoDirWriteProofMarkers(t, adminDir)
	}
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, parentDir)
	assertNoDirWriteProofMarkers(t, commonDir)
}

// With worktree_as_cwd=false a member launches in the deployment's cwd and is
// only assigned its per-agent worktree. It must still be able to write that
// worktree: the launch grants it, plus its admin dir, alongside the cwd's own
// repository grant — never the folder that holds the repository.
func TestSpawnDirProof_TemplatePerAgentWorktreeNotCwdIsGranted(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtpa-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)
	require.NoError(t, db.GrantAgentPermission(parentConv, agentd.PermTemplatesUse, "test"))
	repo, parentDir := initRepoOnMain(t)
	commonDir, err := harness.CodexGitCommonDir(repo)
	require.NoError(t, err)
	require.NotEmpty(t, commonDir)

	createBody := map[string]any{
		"name": "wt-team-attached",
		"agents": []map[string]any{
			{"name": "lead"},
			{"name": "dev"},
		},
	}
	require.Equalf(t, http.StatusCreated,
		humanReq(t, f, http.MethodPost, "/v1/templates", createBody).Code, "create template")

	body := map[string]any{
		"group_name": "wt-attached-cast",
		"cwd":        repo,
		"per_agent_worktrees": map[string]any{
			"repo":            repo,
			"branch_prefix":   "wtattach",
			"from_branch":     "main",
			"worktree_as_cwd": false,
		},
	}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/templates/wt-team-attached/instantiate", body))
	assert.ElementsMatch(t, []string{repo, commonDir}, ch.WriteProof.Dirs,
		"per-agent worktrees are cut by the daemon beside the repo, so only the repo is proofed")
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/templates/wt-team-attached/instantiate", body)
	require.Equalf(t, http.StatusCreated, rec.Code, "proved instantiate; body=%s", rec.Body.String())

	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equalf(t, 2, res.Spawned, "agents=%+v", res.Agents)
	require.Equal(t, 0, res.Failed)
	want := map[string]string{
		"lead": filepath.Join(parentDir, "repo-wtattach-lead"),
		"dev":  filepath.Join(parentDir, "repo-wtattach-dev"),
	}
	for _, a := range res.Agents {
		wantPath := want[a.Name]
		require.NotEmpty(t, wantPath, "unexpected agent %s", a.Name)
		require.NotEmpty(t, a.ConvID, "agent %s: %s", a.Name, a.Error)
		writeDirs, ok := f.World.SpawnGitWorktreeWriteDirs(a.ConvID)
		require.True(t, ok)
		adminDir := filepath.Join(commonDir, "worktrees", filepath.Base(wantPath))
		assert.ElementsMatch(t, []string{repo, commonDir, wantPath, adminDir}, writeDirs,
			"agent %s gets its cwd's repository grant and its assigned worktree, never the folder holding the repo", a.Name)
		assertNoDirWriteProofMarkers(t, wantPath)
		assertNoDirWriteProofMarkers(t, adminDir)
	}
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, parentDir)
	assertNoDirWriteProofMarkers(t, commonDir)
}

func assertNoDirWriteProofMarkers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasPrefix(e.Name(), ".tclaude-write-proof-"),
			"proof marker leaked in %s: %s", dir, e.Name())
	}
}

func TestSpawnDirProof_CodexCloneCwdOverrideProvesAndPinsGitCommonDir(t *testing.T) {
	prevCooldown := agentd.CloneCooldown
	agentd.CloneCooldown = 0
	t.Cleanup(func() { agentd.CloneCooldown = prevCooldown })

	f := newFlow(t)
	const caller = "self-wrgc-aaaa-bbbb-cccc-111111111111"
	f.HaveGroup("alpha")
	f.HaveMember("alpha", caller)
	f.HaveAliveCodexSession(caller, "spwn-codex-clone", "tclaude-spwn-codex-clone", t.TempDir())
	require.NoError(t, db.GrantAgentPermission(caller, agentd.PermSelfClone, "test"))
	repo, repoParent := initRepoOnMain(t)
	commonDir, err := harness.CodexGitCommonDir(repo)
	require.NoError(t, err)
	require.NotEmpty(t, commonDir)

	body := map[string]any{"no_copy_conv": true, "cwd": repo}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone", body))
	assert.ElementsMatch(t, []string{repo, commonDir}, ch.WriteProof.Dirs)
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved clone; body=%s", rec.Body.String())

	var resp struct {
		NewConv string `json:"new_conv"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	require.NotEmpty(t, resp.NewConv)
	got, ok := f.World.SpawnCodexGitCommonDir(resp.NewConv)
	require.True(t, ok)
	assert.Equal(t, commonDir, got, "clone launch must use the daemon-pinned common dir")
	pinned, ok := f.World.SpawnCodexGitCommonDirPinned(resp.NewConv)
	require.True(t, ok)
	assert.True(t, pinned, "no-copy clone must carry pin-presence")
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, commonDir)
	assertNoDirWriteProofMarkers(t, repoParent)
}

func TestSpawnDirProof_CodexCloneCopyForwardsPinnedGitCommonDirOnResume(t *testing.T) {
	prevCooldown := agentd.CloneCooldown
	agentd.CloneCooldown = 0
	t.Cleanup(func() { agentd.CloneCooldown = prevCooldown })

	f := newFlow(t)
	const caller = "8b72f5ca-2480-4f9f-a693-b29fefc12201"
	f.HaveGroup("alpha")
	f.HaveMember("alpha", caller)
	sourceCwd := t.TempDir()
	f.HaveAliveCodexSession(caller, "spwn-codex-copy", "tclaude-spwn-codex-copy", sourceCwd)
	require.NoError(t, db.GrantAgentPermission(caller, agentd.PermSelfClone, "test"))
	repo, repoParent := initRepoOnMain(t)
	commonDir, err := harness.CodexGitCommonDir(repo)
	require.NoError(t, err)

	body := map[string]any{"cwd": repo}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone", body))
	assert.ElementsMatch(t, []string{repo, commonDir}, ch.WriteProof.Dirs)
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved copy clone; body=%s", rec.Body.String())

	var resp struct {
		NewConv string `json:"new_conv"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	require.NotEmpty(t, resp.NewConv)
	got, ok := f.World.SpawnCodexGitCommonDir(resp.NewConv)
	require.True(t, ok)
	assert.Equal(t, commonDir, got)
	pinned, ok := f.World.SpawnCodexGitCommonDirPinned(resp.NewConv)
	require.True(t, ok)
	assert.True(t, pinned, "copy clone resume must carry pin-presence")
	assertNoDirWriteProofMarkers(t, repoParent)
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, commonDir)
}

func TestSpawnDirProof_CodexCloneInheritedCwdNeedsNoProof(t *testing.T) {
	prevCooldown := agentd.CloneCooldown
	agentd.CloneCooldown = 0
	t.Cleanup(func() { agentd.CloneCooldown = prevCooldown })

	f := newFlow(t)
	const caller = "self-grant-clone-aaaa-bbbb-111111111111"
	f.HaveGroup("alpha")
	f.HaveMember("alpha", caller)
	repo, repoParent := initRepoOnMain(t)
	f.HaveAliveCodexSession(caller, "spwn-grant-clone", "tmux-grant-clone", repo)
	require.NoError(t, db.GrantAgentPermission(caller, agentd.PermSelfClone, "test"))

	rec := agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone",
		map[string]any{"no_copy_conv": true})
	require.Equalf(t, http.StatusOK, rec.Code, "inherited-cwd clone; body=%s", rec.Body.String())
	var resp struct {
		NewConv string `json:"new_conv"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	dirs, ok := f.World.SpawnGitWorktreeWriteDirs(resp.NewConv)
	require.True(t, ok)
	assert.Empty(t, dirs,
		"an inherited clone should let session-new derive repository grants from the physical cwd")
	dirProof, ok := f.World.SpawnDirWriteProof(resp.NewConv)
	require.True(t, ok)
	assert.Empty(t, dirProof)
	cwdProof, ok := f.World.SpawnCwdWriteProof(resp.NewConv)
	require.True(t, ok)
	assert.Empty(t, cwdProof, "an inherited clone must not require a disk proof")
	sessions, err := db.FindSessionsByConvID(resp.NewConv)
	require.NoError(t, err)
	require.NotEmpty(t, sessions)
	assert.Equal(t, repo, sessions[0].Cwd)
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, repoParent)
}

func TestSpawnDirProof_CodexReincarnateNeedsNoProofOrSelfSlug(t *testing.T) {
	f := newFlow(t)
	const caller = "self-grant-reinc-aaaa-bbbb-111111111111"
	f.HaveGroup("alpha")
	f.HaveMember("alpha", caller)
	repo, repoParent := initRepoOnMain(t)
	f.HaveAliveCodexSession(caller, "spwn-grant-reinc", "tmux-grant-reinc", repo)
	rec := agentReq(t, f, caller, http.MethodPost, "/v1/whoami/reincarnate",
		map[string]any{"follow_up": "continue"})
	require.Equalf(t, http.StatusOK, rec.Code, "proofless reincarnate; body=%s", rec.Body.String())
	var resp struct {
		NewConv string `json:"new_conv"`
	}
	testharness.DecodeJSON(t, rec, &resp)
	dirs, ok := f.World.SpawnGitWorktreeWriteDirs(resp.NewConv)
	require.True(t, ok)
	assert.Empty(t, dirs)
	dirProof, ok := f.World.SpawnDirWriteProof(resp.NewConv)
	require.True(t, ok)
	assert.Empty(t, dirProof)
	cwdProof, ok := f.World.SpawnCwdWriteProof(resp.NewConv)
	require.True(t, ok)
	assert.Empty(t, cwdProof, "reincarnation must not require a disk proof")
	sessions, err := db.FindSessionsByConvID(resp.NewConv)
	require.NoError(t, err)
	require.NotEmpty(t, sessions)
	assert.Equal(t, repo, sessions[0].Cwd)
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, repoParent)
}

func TestSpawnDirProof_CodexResumeInheritsTargetRepositoryAuthority(t *testing.T) {
	f := newFlow(t)
	const caller = "resume-manager-aaaa-bbbb-111111111111"
	const target = "019ec663-3bef-7c41-abf8-ad956ed94a01"
	f.HaveGroup("alpha")
	f.HaveMember("alpha", target)
	repo, repoParent := initRepoOnMain(t)
	f.HaveAliveCodexSession(target, "spwn-grant-resume", "tmux-grant-resume", repo)
	f.MarkOffline("tmux-grant-resume")
	require.NoError(t, db.GrantAgentPermission(caller, agentd.PermAgentResume, "test"))
	haveSpawnCapableSandboxParent(t, f, "alpha", caller, harness.DefaultName, harness.ClaudeSandboxInherit)

	rec := agentReq(t, f, caller, http.MethodPost, "/v1/agent/"+target+"/resume", nil)
	require.Equalf(t, http.StatusOK, rec.Code, "inherited-authority resume; body=%s", rec.Body.String())
	dirs, ok := f.World.SpawnGitWorktreeWriteDirs(target)
	require.True(t, ok)
	assert.Empty(t, dirs,
		"resume leaves repository grant derivation to the continuation launcher")
	dirProof, ok := f.World.SpawnDirWriteProof(target)
	require.True(t, ok)
	assert.Empty(t, dirProof)
	cwdProof, ok := f.World.SpawnCwdWriteProof(target)
	require.True(t, ok)
	assert.Empty(t, cwdProof, "resume must not redo initial-spawn write proofs")
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, repoParent)
	assertNoDirWriteProofMarkers(t, filepath.Join(repo, ".git"))
}

func TestSpawnDirProof_CodexTemplateProvesAndPinsGitCommonDir(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-tpgc-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)
	require.NoError(t, db.GrantAgentPermission(parent, agentd.PermTemplatesUse, "test"))
	repo, repoParent := initRepoOnMain(t)
	commonDir, err := harness.CodexGitCommonDir(repo)
	require.NoError(t, err)
	require.NotEmpty(t, commonDir)

	createBody := map[string]any{
		"name": "codex-template",
		"agents": []map[string]any{
			{"name": "worker", "harness": harness.CodexName},
		},
	}
	require.Equalf(t, http.StatusCreated,
		humanReq(t, f, http.MethodPost, "/v1/templates", createBody).Code, "create template")

	body := map[string]any{"group_name": "codex-cast", "cwd": repo}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parent, http.MethodPost, "/v1/templates/codex-template/instantiate", body))
	assert.ElementsMatch(t, []string{repo, commonDir}, ch.WriteProof.Dirs)
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parent, http.MethodPost, "/v1/templates/codex-template/instantiate", body)
	require.Equalf(t, http.StatusCreated, rec.Code, "proved template; body=%s", rec.Body.String())

	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equal(t, 1, res.Spawned)
	require.Len(t, res.Agents, 1)
	got, ok := f.World.SpawnCodexGitCommonDir(res.Agents[0].ConvID)
	require.True(t, ok)
	assert.Equal(t, commonDir, got, "template child launch must use the daemon-pinned common dir")
	pinned, ok := f.World.SpawnCodexGitCommonDirPinned(res.Agents[0].ConvID)
	require.True(t, ok)
	assert.True(t, pinned, "template child must carry pin-presence")
	assertNoDirWriteProofMarkers(t, repo)
	assertNoDirWriteProofMarkers(t, commonDir)
	assertNoDirWriteProofMarkers(t, repoParent)
}

// Scenario: an agent self-clones with a cwd override — the same dir-granting
// power as a spawn, so the same proof handshake applies. A clone that
// inherits the source's live physical cwd needs no requester disk proof.
func TestSpawnDirProof_CloneCwdOverride(t *testing.T) {
	// Two agent-initiated clones of the same source in one test — disable
	// the cooldown so the second isn't refused for unrelated reasons.
	prevCooldown := agentd.CloneCooldown
	agentd.CloneCooldown = 0
	t.Cleanup(func() { agentd.CloneCooldown = prevCooldown })

	f := newFlow(t)
	const caller = "self-wrpc-aaaa-bbbb-cccc-111111111111"
	sourceDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f.HaveConvWithTitle(caller, "worker")
	f.HaveAliveSession(caller, "spwn-wrpc-1", "tclaude-spwn-wrpc-1", sourceDir)
	f.HaveGroup("alpha")
	f.HaveMember("alpha", caller)
	require.NoError(t, db.GrantAgentPermission(caller, agentd.PermSelfClone, "test"))

	profileRoot, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	setEffectiveSandboxWriteRoot(t, caller, profileRoot)

	// Inherit-cwd clone: lifecycle authorization is sufficient because neither
	// the cwd nor the profile authority changes.
	rec := agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone",
		map[string]any{"no_copy_conv": true})
	require.Equalf(t, http.StatusOK, rec.Code, "inherit-cwd clone; body=%s", rec.Body.String())

	// Override clone: prove only the changed cwd. The inherited profile root is
	// target-authorized and must not appear in the caller's challenge.
	dir := t.TempDir()
	body := map[string]any{"no_copy_conv": true, "cwd": dir}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone", body))
	require.Len(t, ch.WriteProof.Dirs, 1)
	wantChallengeDir, err := os.Stat(dir)
	require.NoError(t, err)
	gotChallengeDir, err := os.Stat(ch.WriteProof.Dirs[0])
	require.NoError(t, err)
	assert.True(t, os.SameFile(wantChallengeDir, gotChallengeDir),
		"challenge must cover the requested cwd inode (got %s, want %s)", ch.WriteProof.Dirs[0], dir)
	assert.NotContains(t, ch.WriteProof.Dirs, profileRoot)
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec = agentReq(t, f, caller, http.MethodPost, "/v1/whoami/clone", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved clone; body=%s", rec.Body.String())

	var resp struct {
		NewConv string `json:"new_conv"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.NewConv)
	sess, err := db.FindSessionByConvID(resp.NewConv)
	require.NoError(t, err)
	require.NotNil(t, sess)
	wantInfo, err := os.Stat(dir)
	require.NoError(t, err)
	gotInfo, err := os.Stat(sess.Cwd)
	require.NoError(t, err)
	assert.True(t, os.SameFile(wantInfo, gotInfo),
		"clone must land on the verified directory inode (got %s, want %s)", sess.Cwd, dir)
}

func TestSpawnDirProof_InheritedLifecycleAuthorityNeedsNoProof(t *testing.T) {
	t.Run("clone", func(t *testing.T) {
		prevCooldown := agentd.CloneCooldown
		agentd.CloneCooldown = 0
		t.Cleanup(func() { agentd.CloneCooldown = prevCooldown })

		f := newFlow(t)
		const caller = "profile-clone-aaaa-bbbb-cccc-111111111111"
		cwd, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		writeRoot, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, os.Chmod(writeRoot, 0o555))
		t.Cleanup(func() { _ = os.Chmod(writeRoot, 0o755) })
		f.HaveConvWithTitle(caller, "profile-cloner")
		f.HaveAliveSession(caller, "spwn-profile-clone", "tclaude-profile-clone", cwd)
		require.NoError(t, db.GrantAgentPermission(caller, agentd.PermSelfClone, "test"))
		setEffectiveSandboxWriteRoot(t, caller, writeRoot)

		rec := agentReq(t, f, caller, http.MethodPost,
			"/v1/whoami/clone", map[string]any{"no_copy_conv": true})
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	})

	t.Run("reincarnate", func(t *testing.T) {
		f := newFlow(t)
		const caller = "profile-reincarnate-aaaa-bbbb-cccc-111111111111"
		cwd, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		writeRoot, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		f.HaveConvWithTitle(caller, "profile-reincarnator")
		f.HaveAliveSession(caller, "spwn-profile-reincarnate", "tclaude-profile-reincarnate", cwd)
		setEffectiveSandboxWriteRoot(t, caller, writeRoot)

		rec := agentReq(t, f, caller, http.MethodPost,
			"/v1/whoami/reincarnate", map[string]any{"follow_up": "continue the task"})
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	})

	t.Run("resume", func(t *testing.T) {
		f := newFlow(t)
		const caller = "profile-resumer-aaaa-bbbb-cccc-111111111111"
		const target = "profile-resume-target-bbbb-cccc-222222222222"
		f.HaveConvWithTitle(caller, "profile-resumer")
		require.NoError(t, db.GrantAgentPermission(caller, agentd.PermAgentResume, "test"))

		cwd, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		writeRoot, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, os.Chmod(writeRoot, 0o555))
		t.Cleanup(func() { _ = os.Chmod(writeRoot, 0o755) })
		f.HaveConvWithTitle(target, "offline-target")
		group := f.HaveGroup("resume-policy")
		require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: group.ID, ConvID: target}))
		_, err = db.CreateSandboxProfile(&db.SandboxProfile{
			Name: "resume-write-root",
			Filesystem: []db.SandboxFilesystemGrant{{
				Path: writeRoot, Access: "write",
			}},
		})
		require.NoError(t, err)
		_, err = db.SetAgentGroupSandboxProfile(group.Name, "resume-write-root")
		require.NoError(t, err)
		f.HaveAliveSession(target, "spwn-profile-resume", "tclaude-profile-resume", cwd)
		f.MarkOffline("tclaude-profile-resume")
		setEffectiveSandboxWriteRoot(t, target, writeRoot)

		rec := agentReq(t, f, caller, http.MethodPost,
			"/v1/agent/"+url.PathEscape(target)+"/resume", nil)
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		cwdProof, ok := f.World.SpawnCwdWriteProof(target)
		require.True(t, ok)
		assert.Empty(t, cwdProof,
			"resume must not create markers in inherited target directories")
		assertNoDirWriteProofMarkers(t, cwd)
		assertNoDirWriteProofMarkers(t, writeRoot)
	})
}

// Regression (TCL-991): the read-only exemption above must NOT extend to a
// Codex `read-only` child launched under tclaude's own wall.
//
// That child is not read-only. tclaude-layer does not force the harness-native
// mode, so the request arrives at the gate still spelled `read-only`, while the
// launch puts cwd in the child's write dirs unconditionally. Reading the mode
// alone therefore handed a sandboxed caller writes in a directory it never
// proved it could write, by spelling the request `read-only`.
//
// The parent is Claude `inherit` — the ordinary spawn-capable posture, not a
// contrived one — so this is the shape a real caller could have used.
func TestSpawnDirProof_ReadOnlyCodexChildUnderTclaudeLayerStillChallenged(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parent = "parent-wrp8-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)

	dir := t.TempDir()
	body := map[string]any{"name": "worker", "cwd": dir,
		"harness": harness.CodexName, "sandbox": harness.SandboxReadOnly,
		"sandbox_implementation": string(sandboxpolicy.ImplementationTclaudeLayer)}

	rec := agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	ch := decodeWriteProofChallenge(t, rec)
	resolvedDir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	require.Contains(t, ch.WriteProof.Dirs, resolvedDir,
		"the challenge must cover the launch dir the tclaude-layer child will write")

	// And the proof still lets the spawn through, so this closes an escape
	// rather than making the shape unreachable.
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec = agentReq(t, f, parent, http.MethodPost, "/v1/groups/alpha/spawn", body)
	require.Equalf(t, http.StatusOK, rec.Code, "proved retry must spawn; body=%s", rec.Body.String())
}

// The per-agent repository differs from the deployment cwd and keeps its Git
// metadata outside itself (--separate-git-dir). Members' worktrees are granted
// that metadata at launch, so the template challenge must ask for it up front,
// and the members launch once it is proved.
func TestSpawnDirProof_TemplatePerAgentRepoSeparateGitDirIsProved(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const parentConv = "parent-wtsg-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parentConv, harness.DefaultName, harness.ClaudeSandboxInherit)
	require.NoError(t, db.GrantAgentPermission(parentConv, agentd.PermTemplatesUse, "test"))
	cwdRepo, _ := initRepoOnMain(t)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo := filepath.Join(root, "repo")
	meta := filepath.Join(root, "meta.git")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	for _, args := range [][]string{
		{"init", "-q", "--separate-git-dir", meta},
		{"config", "core.worktree", repo}, // it says whose it is
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false",
			"commit", "-q", "--allow-empty", "-m", "init"},
		{"branch", "-M", "main"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, gerr := cmd.CombinedOutput()
		require.NoError(t, gerr, "git %v: %s", args, out)
	}

	require.Equalf(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "wt-team-sepgit", "agents": []map[string]any{{"name": "dev"}},
	}).Code, "create template")
	body := map[string]any{
		"group_name": "wt-sepgit-cast",
		"cwd":        cwdRepo,
		"per_agent_worktrees": map[string]any{
			"repo":            repo,
			"branch_prefix":   "sepgit",
			"from_branch":     "main",
			"worktree_as_cwd": false,
		},
	}
	ch := decodeWriteProofChallenge(t,
		agentReq(t, f, parentConv, http.MethodPost, "/v1/templates/wt-team-sepgit/instantiate", body))
	assert.Contains(t, ch.WriteProof.Dirs, meta,
		"the per-agent repository's separate Git dir is granted to members, so it is proved up front")
	assert.NotContains(t, ch.WriteProof.Dirs, root, "the folder holding the repository is never asked for")
	answerChallenge(t, ch)
	body["write_proof_token"] = ch.WriteProof.Token
	rec := agentReq(t, f, parentConv, http.MethodPost, "/v1/templates/wt-team-sepgit/instantiate", body)
	require.Equalf(t, http.StatusCreated, rec.Code, "proved instantiate; body=%s", rec.Body.String())
	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equalf(t, 1, res.Spawned, "agents=%+v", res.Agents)
}
