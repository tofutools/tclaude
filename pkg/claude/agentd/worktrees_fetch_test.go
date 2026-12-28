package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

func TestDashboardCreateWorktree_FetchLatestUsesFreshConfiguredUpstream(t *testing.T) {
	t.Setenv("TCLAUDE_STARTUP_TIMING", "1")
	var timingLog bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&timingLog, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	// Keep the test offline while exercising the production SSH-only transport
	// pins: Git asks this shim to run upload-pack for the absolute bare path.
	sshShim := "#!/bin/sh\nfor arg do command=$arg; done\nexec /bin/sh -c \"$command\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(sshShim), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	gitRun(t, home, "config", "--global", "http.sslCAInfo", filepath.Join(home, "corporate-ca.pem"))
	repo, writer, initial, latest := worktreeFetchFixture(t)
	hookSentinel := filepath.Join(home, "repo-hook-ran")
	hook := "#!/bin/sh\ntouch '" + hookSentinel + "'\n"
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "hooks", "reference-transaction"), []byte(hook), 0o755))

	off := postDashboardWorktree(t, map[string]any{
		"repo": repo, "branch": "stale-base", "from_branch": "main", "fetch_latest": false,
	})
	require.Equalf(t, http.StatusOK, off.Code, "body=%s", off.Body.String())
	assert.Equal(t, initial, gitOutput(t, filepath.Join(filepath.Dir(repo), "local-stale-base"), "rev-parse", "HEAD"),
		"opting out preserves today's local-base behavior")

	on := postDashboardWorktree(t, map[string]any{
		"repo": repo, "branch": "fresh-base", "from_branch": "main", "fetch_latest": true, "progress_id": "wt-fetch-test",
	})
	require.Equalf(t, http.StatusOK, on.Code, "body=%s", on.Body.String())
	assert.Equal(t, latest, gitOutput(t, filepath.Join(filepath.Dir(repo), "local-fresh-base"), "rev-parse", "HEAD"),
		"the new branch is cut from the fetched remote-tracking ref, not stale local main")
	assert.Equal(t, latest, gitOutput(t, repo, "rev-parse", "refs/remotes/upstream/main"),
		"the configured non-origin upstream is refreshed")
	_, hookErr := os.Stat(hookSentinel)
	assert.Truef(t, os.IsNotExist(hookErr), "repo-controlled fetch hooks must not run in the daemon; stat=%v", hookErr)

	for _, stage := range []string{"session_prepared", "remote_resolved", "transfer_repo_created", "refs_seeded", "network_fetch_complete", "refs_imported", "return_after_cleanup", "worktree_add_complete"} {
		found := false
		for _, line := range strings.Split(timingLog.String(), "\n") {
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) == nil && entry["stage"] == stage && entry["worktree_progress_id"] == "wt-fetch-test" {
				found = true
			}
		}
		require.True(t, found, "missing correlated timing stage %s", stage)
	}

	// A requested fresh base is fail-closed: losing the remote leaves neither
	// a branch nor a worktree behind.
	gitRun(t, repo, "remote", "set-url", "upstream", "ssh://example.invalid"+filepath.Join(filepath.Dir(writer), "missing.git"))
	failed := postDashboardWorktree(t, map[string]any{
		"repo": repo, "branch": "fetch-failed", "from_branch": "main", "fetch_latest": true,
	})
	assert.Equal(t, http.StatusBadGateway, failed.Code)
	assert.Contains(t, failed.Body.String(), "fetch latest worktree base")
	assert.False(t, worktree.BranchExistsIn(repo, "fetch-failed"))
}

func TestOperatorWorktreeFetchPinsPreserveTrustedTransportConfig(t *testing.T) {
	pins := operatorWorktreeFetchPins([]string{
		"-c", "core.hooksPath=/safe/hooks",
		"-c", "http.proxy=",
		"-c", "core.sshCommand=ssh -o BatchMode=yes",
		"-c", "core.askPass=",
		"-c", "core.gitProxy=",
		"-c", "protocol.ext.allow=never",
		"--no-pager",
	})
	assert.Equal(t, []string{
		"-c", "core.hooksPath=/safe/hooks",
		"-c", "protocol.ext.allow=never",
		"--no-pager",
	}, pins)
}

func TestCreateDashboardWorktreeRetriesTrackingConfigLock(t *testing.T) {
	t.Setenv("LC_ALL", "sv_SE.UTF-8")
	t.Setenv("LANG", "sv_SE.UTF-8")
	repo, _, _, _ := worktreeFetchFixture(t)
	lockPath := holdGitConfigLock(t, repo)

	waits := 0
	wait := func(context.Context) error {
		waits++
		if waits == 3 {
			require.NoError(t, os.Remove(lockPath))
		}
		return nil
	}
	added, retries, fallback, err := createDashboardWorktree(context.Background(), repo,
		"retry-tracking", "refs/remotes/upstream/main", "", wait, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, retries)
	assert.False(t, fallback)
	assert.DirExists(t, added.Path)
	assert.Equal(t, "upstream/main", gitOutput(t, repo,
		"rev-parse", "--abbrev-ref", "retry-tracking@{upstream}"))
}

func TestCreateDashboardWorktreeRemovesSandboxConfigLock(t *testing.T) {
	repo, _, _, _ := worktreeFetchFixture(t)
	lockPath := filepath.Join(repo, ".git", "config.lock")
	require.NoError(t, os.WriteFile(lockPath, nil, 0o444))
	old := time.Now().Add(-20 * time.Second)
	require.NoError(t, os.Chtimes(lockPath, old, old))
	t.Cleanup(func() { _ = os.Remove(lockPath) })

	waits := 0
	added, retries, fallback, err := createDashboardWorktree(context.Background(), repo,
		"sandbox-lock", "refs/remotes/upstream/main", "", func(context.Context) error {
			waits++
			return nil
		}, nil)
	require.NoError(t, err)
	assert.Zero(t, retries)
	assert.Zero(t, waits)
	assert.False(t, fallback)
	assert.DirExists(t, added.Path)
	assert.NoFileExists(t, lockPath)
	assert.Equal(t, "upstream/main", gitOutput(t, repo,
		"rev-parse", "--abbrev-ref", "sandbox-lock@{upstream}"))
}

func TestCreateDashboardWorktreeFallsBackAfterTrackingRetries(t *testing.T) {
	repo, _, _, _ := worktreeFetchFixture(t)
	holdGitConfigLock(t, repo)

	waits := 0
	var attempts []int
	added, retries, fallback, err := createDashboardWorktree(context.Background(), repo,
		"fallback-tracking", "refs/remotes/upstream/main", "", func(context.Context) error {
			waits++
			return nil
		}, func(attempt int) { attempts = append(attempts, attempt) })
	require.NoError(t, err)
	assert.Equal(t, dashboardWorktreeTrackingRetries, waits)
	assert.Equal(t, dashboardWorktreeTrackingRetries, retries)
	assert.Equal(t, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, attempts)
	assert.True(t, fallback)
	assert.DirExists(t, added.Path)
	assert.Empty(t, gitOutputAllowError(t, repo, "config", "--get", "branch.fallback-tracking.merge"),
		"the config-lock failure may leave a partial remote key but no usable upstream")
}

func TestPostWorktreeTrackingFallbackNotice(t *testing.T) {
	setupTestDB(t)
	before, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, db.MaxHumanMessagesPage)
	require.NoError(t, err)
	postWorktreeTrackingFallbackNotice("/repo with spaces", "feature;echo-pwned", "refs/remotes/origin/main")
	after, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, db.MaxHumanMessagesPage)
	require.NoError(t, err)
	require.Len(t, after, len(before)+1)
	assert.Equal(t, "worktree spawn", after[0].FromTitle)
	assert.Equal(t, "Worktree branch created without upstream tracking", after[0].Subject)
	assert.Contains(t, after[0].Body, "feature;echo-pwned")
	assert.Contains(t, after[0].Body,
		"git -C '/repo with spaces' branch --set-upstream-to=refs/remotes/origin/main 'feature;echo-pwned'")
}

func postDashboardWorktree(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/worktrees", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	dashboardCreateWorktree(rec, req)
	return rec
}

// holdGitConfigLock takes repo's config.lock as a concurrent writer would.
// Git 2.55+ retries a held config lock for core.configLockTimeout (1s by
// default) before failing; these tests drive the daemon's own retry ladder
// with an injected wait, so git's wait is set to zero first. Older git
// ignores the key.
func holdGitConfigLock(t *testing.T, repo string) string {
	t.Helper()
	gitOutput(t, repo, "config", "core.configLockTimeout", "0")
	lockPath := filepath.Join(repo, ".git", "config.lock")
	require.NoError(t, os.WriteFile(lockPath, nil, 0o644))
	t.Cleanup(func() { _ = os.Remove(lockPath) })
	return lockPath
}

func worktreeFetchFixture(t *testing.T) (local, writer, initial, latest string) {
	t.Helper()
	root := t.TempDir()
	seed := filepath.Join(root, "seed")
	remote := filepath.Join(root, "remote.git")
	local = filepath.Join(root, "local")
	writer = filepath.Join(root, "writer")
	require.NoError(t, os.Mkdir(seed, 0o755))
	gitRun(t, seed, "init", "-q")
	gitRun(t, seed, "config", "user.email", "test@example.invalid")
	gitRun(t, seed, "config", "user.name", "test")
	require.NoError(t, os.WriteFile(filepath.Join(seed, "version.txt"), []byte("initial\n"), 0o644))
	gitRun(t, seed, "add", "version.txt")
	gitRun(t, seed, "commit", "-qm", "initial")
	gitRun(t, seed, "branch", "-M", "main")
	initial = gitOutput(t, seed, "rev-parse", "HEAD")
	gitRun(t, root, "init", "-q", "--bare", remote)
	gitRun(t, seed, "remote", "add", "target", remote)
	gitRun(t, seed, "push", "-q", "target", "main")
	gitRun(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	gitRun(t, root, "clone", "-q", "--origin", "upstream", remote, local)
	gitRun(t, local, "remote", "set-url", "upstream", "ssh://example.invalid"+remote)
	gitRun(t, root, "clone", "-q", remote, writer)
	gitRun(t, writer, "config", "user.email", "test@example.invalid")
	gitRun(t, writer, "config", "user.name", "test")
	require.NoError(t, os.WriteFile(filepath.Join(writer, "version.txt"), []byte("latest\n"), 0o644))
	gitRun(t, writer, "add", "version.txt")
	gitRun(t, writer, "commit", "-qm", "latest")
	latest = gitOutput(t, writer, "rev-parse", "HEAD")
	gitRun(t, writer, "push", "-q", "origin", "main")
	return local, writer, initial, latest
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

func gitOutputAllowError(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	return strings.TrimSpace(string(out))
}

// A fresh local repository has no remote. Fetching the base is on by default,
// so a first spawn there must cut from the local base and say so, not fail.
func TestDashboardCreateWorktree_FetchLatestWithoutRemoteUsesLocalBase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := filepath.Join(t.TempDir(), "local-only")
	require.NoError(t, os.Mkdir(repo, 0o755))
	gitRun(t, repo, "init", "-q", "-b", "main")
	gitRun(t, repo, "config", "user.email", "test@example.invalid")
	gitRun(t, repo, "config", "user.name", "test")
	gitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "initial")
	head := gitOutput(t, repo, "rev-parse", "HEAD")

	rec := postDashboardWorktree(t, map[string]any{
		"repo": repo, "branch": "first-agent", "fetch_latest": true,
	})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var resp struct {
		Path string `json:"path"`
		Note string `json:"note"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Contains(t, resp.Note, "no git remote")
	assert.Equal(t, head, gitOutput(t, resp.Path, "rev-parse", "HEAD"), "cut from the local main")

	withBase := postDashboardWorktree(t, map[string]any{
		"repo": repo, "branch": "second-agent", "from_branch": "main", "fetch_latest": true,
	})
	require.Equalf(t, http.StatusOK, withBase.Code, "body=%s", withBase.Body.String())
	assert.Contains(t, withBase.Body.String(), "cut from the local main without fetching")
}

// addedWorktree makes a worktree as the daemon does, for a test that needs only
// where it is.
func addedWorktree(repo, branch, base, path string) (string, error) {
	added, err := worktree.AddWorktreeIn(repo, branch, base, path)
	return added.Path, err
}
