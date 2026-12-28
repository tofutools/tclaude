package agentd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func repoGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}
func repoCommit(t *testing.T, path, name string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(path, name), []byte(name), 0600))
	repoGit(t, path, "add", "--", name)
	repoGit(t, path, "-c", "commit.gpgsign=false", "commit", "-m", name)
}
func gitFixture(t *testing.T) (string, string, string) {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	source := filepath.Join(base, "source")
	checkout := filepath.Join(base, "checkout")
	repoGit(t, base, "init", "--bare", "--initial-branch=trunk", remote)
	repoGit(t, base, "clone", remote, source)
	repoCommit(t, source, "initial")
	repoGit(t, source, "push", "-u", "origin", "trunk")
	repoGit(t, base, "clone", remote, checkout)
	checkout, err := filepath.EvalSymlinks(checkout)
	require.NoError(t, err)
	f := newFlow(t)
	f.HaveGroup("code")
	_, err = db.SetAgentGroupDefaultCwd("code", checkout)
	require.NoError(t, err)
	return remote, source, checkout
}
func gitAPI(t *testing.T, method string, body map[string]any, target any) int {
	t.Helper()
	var b bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&b).Encode(body))
	}
	req, err := http.NewRequest(method, "/api/git-repositories", &b)
	require.NoError(t, err)
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), req)
	if target != nil {
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), target))
	}
	return rec.Code
}
func updateGit(t *testing.T, path string, switchDefault, discard bool, mode string) map[string]string {
	t.Helper()
	var out map[string]string
	gitAPI(t, http.MethodPost, map[string]any{"group": "code", "path": path, "mode": mode, "switch_default": switchDefault, "discard": discard}, &out)
	return out
}

func TestDashboardGitDiscoveryAndPull(t *testing.T) {
	_, source, checkout := gitFixture(t)
	_, err := db.CreateAgentGroup("alias", "")
	require.NoError(t, err)
	alias := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(checkout, alias))
	_, err = db.SetAgentGroupDefaultCwd("alias", alias)
	require.NoError(t, err)
	var out struct {
		Repos []struct {
			Path, Branch string
			Default      string `json:"default_branch"`
			Groups       []string
		}
	}
	gitAPI(t, http.MethodGet, nil, &out)
	require.Len(t, out.Repos, 1)
	require.Equal(t, "trunk", out.Repos[0].Default)
	require.ElementsMatch(t, []string{"code", "alias"}, out.Repos[0].Groups)
	repoGit(t, checkout, "switch", "-c", "feature")
	repoCommit(t, source, "new-file")
	repoGit(t, source, "push")
	result := updateGit(t, checkout, true, false, "pull")
	require.Equal(t, "updated", result["status"], result)
	require.Equal(t, "trunk", repoGit(t, checkout, "branch", "--show-current"))
	require.FileExists(t, filepath.Join(checkout, "new-file"))
	require.Equal(t, http.StatusConflict, gitAPI(t, http.MethodPost, map[string]any{"path": source, "mode": "pull"}, nil))
}

func TestDashboardGitDirtyDiscardAndPrune(t *testing.T) {
	_, source, checkout := gitFixture(t)
	repoGit(t, source, "push", "origin", "trunk:obsolete")
	repoGit(t, checkout, "fetch")
	repoGit(t, source, "push", "origin", "--delete", "obsolete")
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "initial"), []byte("edited"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "untracked"), []byte("keep"), 0600))
	require.Equal(t, "skipped", updateGit(t, checkout, true, false, "pull")["status"])
	require.FileExists(t, filepath.Join(checkout, "untracked"))
	repoCommit(t, source, "latest")
	repoGit(t, source, "push")
	result := updateGit(t, checkout, true, true, "sync")
	require.Equal(t, "updated", result["status"], result)
	require.NoFileExists(t, filepath.Join(checkout, "untracked"))
	require.FileExists(t, filepath.Join(checkout, "latest"))
	require.NotContains(t, repoGit(t, checkout, "branch", "-r"), "obsolete")
}

func TestDashboardGitDivergenceDoesNotDiscard(t *testing.T) {
	_, source, checkout := gitFixture(t)
	repoCommit(t, checkout, "local-commit")
	repoCommit(t, source, "remote-commit")
	repoGit(t, source, "push")
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "precious"), []byte("keep"), 0600))
	result := updateGit(t, checkout, true, true, "pull")
	require.Equal(t, "skipped", result["status"], result)
	require.Contains(t, result["detail"], "diverged")
	require.FileExists(t, filepath.Join(checkout, "precious"))
}

func TestDashboardGitCurrentBranchUpstream(t *testing.T) {
	_, source, checkout := gitFixture(t)
	repoGit(t, source, "switch", "-c", "topic")
	repoCommit(t, source, "topic-file")
	repoGit(t, source, "push", "-u", "origin", "topic")
	repoGit(t, checkout, "fetch")
	repoGit(t, checkout, "switch", "-c", "local-name", "--track", "origin/topic")
	repoCommit(t, source, "topic-new")
	repoGit(t, source, "push")
	result := updateGit(t, checkout, false, false, "pull")
	require.Equal(t, "updated", result["status"], result)
	require.Equal(t, "local-name", repoGit(t, checkout, "branch", "--show-current"))
	require.FileExists(t, filepath.Join(checkout, "topic-new"))
}

func TestDashboardGitWorktreeConflictKeepsChanges(t *testing.T) {
	_, _, checkout := gitFixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	repoGit(t, checkout, "worktree", "add", "-b", "feature", linked)
	linked, err := filepath.EvalSymlinks(linked)
	require.NoError(t, err)
	_, err = db.SetAgentGroupDefaultCwd("code", linked)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(linked, "precious"), []byte("keep"), 0600))
	result := updateGit(t, linked, true, true, "pull")
	require.Equal(t, "skipped", result["status"], result)
	require.Contains(t, result["detail"], "another worktree")
	require.FileExists(t, filepath.Join(linked, "precious"))
}

func TestDashboardGitIgnoredFilesSurviveSwitchAndMerge(t *testing.T) {
	for _, switching := range []bool{true, false} {
		t.Run(map[bool]string{true: "switch", false: "merge"}[switching], func(t *testing.T) {
			_, source, checkout := gitFixture(t)
			// Ignore a local secrets file only in this checkout, including while
			// the upstream starts tracking that same path.
			require.NoError(t, os.WriteFile(filepath.Join(checkout, ".git", "info", "exclude"), []byte("local.env\n"), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(checkout, "local.env"), []byte("secret"), 0600))
			if switching {
				repoGit(t, checkout, "switch", "-c", "feature")
			}
			repoCommit(t, source, "local.env")
			repoGit(t, source, "push")
			// For the switch case, put the new tracked file on the local default
			// branch before attempting to switch to it.
			if switching {
				repoGit(t, checkout, "fetch", "origin", "trunk:trunk")
			}
			out := updateGit(t, checkout, switching, false, "pull")
			require.NotEqual(t, "updated", out["status"], out)
			data, err := os.ReadFile(filepath.Join(checkout, "local.env"))
			require.NoError(t, err)
			require.Equal(t, "secret", string(data))
		})
	}
}

func TestDashboardGitRemoteDefaultChange(t *testing.T) {
	remote, source, checkout := gitFixture(t)
	repoGit(t, source, "switch", "-c", "new-default")
	repoCommit(t, source, "new-default-file")
	repoGit(t, source, "push", "-u", "origin", "new-default")
	repoGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/new-default")
	var scan struct {
		Repos []struct {
			Default string `json:"default_branch"`
		}
	}
	gitAPI(t, http.MethodGet, nil, &scan)
	require.Equal(t, "trunk", scan.Repos[0].Default) // Preview uses the local hint.
	out := updateGit(t, checkout, true, false, "pull")
	require.Equal(t, "updated", out["status"], out)
	require.Equal(t, "new-default", repoGit(t, checkout, "branch", "--show-current"))
	gitAPI(t, http.MethodGet, nil, &scan)
	require.Len(t, scan.Repos, 1)
	require.Equal(t, "new-default", scan.Repos[0].Default)
}

func TestDashboardGitDiscardPreservesIgnoredDirectory(t *testing.T) {
	_, _, checkout := gitFixture(t)
	require.NoError(t, os.Remove(filepath.Join(checkout, "initial")))
	require.NoError(t, os.Mkdir(filepath.Join(checkout, "initial"), 0700))
	secret := filepath.Join(checkout, "initial", "secret")
	require.NoError(t, os.WriteFile(secret, []byte("keep"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(checkout, ".git", "info", "exclude"), []byte("initial/\n"), 0600))
	out := updateGit(t, checkout, true, true, "pull")
	require.Equal(t, "skipped", out["status"], out)
	require.FileExists(t, secret)
}

func TestDashboardGitContainerDepthAndCanonicalDedup(t *testing.T) {
	remote, source, _ := gitFixture(t)
	home := t.TempDir()
	one := filepath.Join(home, "one")
	two := filepath.Join(home, "team", "two")
	three := filepath.Join(home, "team", "deeper", "three")
	require.NoError(t, os.MkdirAll(filepath.Dir(two), 0700))
	require.NoError(t, os.MkdirAll(filepath.Dir(three), 0700))
	for _, path := range []string{one, two, three} {
		repoGit(t, home, "clone", remote, path)
	}
	canonicalOne, err := filepath.EvalSymlinks(one)
	require.NoError(t, err)
	canonicalTwo, err := filepath.EvalSymlinks(two)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(two, filepath.Join(home, "two-alias")))
	require.NoError(t, os.Symlink(home, filepath.Join(home, "cycle")))
	_, err = db.SetAgentGroupDefaultCwd("code", home)
	require.NoError(t, err)
	var scan struct {
		Repos []struct {
			Path   string
			Groups []string
		}
	}
	gitAPI(t, http.MethodGet, nil, &scan)
	require.Len(t, scan.Repos, 2, "scan container children and grandchildren, not great-grandchildren; aliases/cycles dedup")
	paths := []string{}
	for _, repo := range scan.Repos {
		paths = append(paths, repo.Path)
		require.True(t, filepath.IsAbs(repo.Path))
		require.Equal(t, []string{"code"}, repo.Groups)
	}
	require.ElementsMatch(t, []string{canonicalOne, canonicalTwo}, paths)
	// A nested checkout can be executed; a third-level one cannot escape the
	// exact same scan boundary at the mutation endpoint.
	repoCommit(t, source, "nested-update")
	repoGit(t, source, "push")
	out := updateGit(t, two, true, false, "pull")
	require.Equal(t, "updated", out["status"], out)
	require.FileExists(t, filepath.Join(two, "nested-update"))
	require.Equal(t, http.StatusConflict, gitAPI(t, http.MethodPost, map[string]any{"group": "code", "path": three, "mode": "pull"}, nil))
	// Overlapping group homes attach each group once to a canonical repo.
	_, err = db.CreateAgentGroup("overlap", "")
	require.NoError(t, err)
	_, err = db.SetAgentGroupDefaultCwd("overlap", filepath.Join(home, "team"))
	require.NoError(t, err)
	gitAPI(t, http.MethodGet, nil, &scan)
	require.Len(t, scan.Repos, 3)
	for _, repo := range scan.Repos {
		if repo.Path == canonicalTwo {
			require.ElementsMatch(t, []string{"code", "overlap"}, repo.Groups)
		}
	}
}

func TestDashboardGitScansBelowHomeCheckout(t *testing.T) {
	remote, _, home := gitFixture(t)
	child := filepath.Join(home, "child")
	grandchild := filepath.Join(home, "folder", "grandchild")
	require.NoError(t, os.MkdirAll(filepath.Dir(grandchild), 0700))
	repoGit(t, home, "clone", remote, child)
	repoGit(t, home, "clone", remote, grandchild)
	var scan struct{ Repos []struct{ Path string } }
	gitAPI(t, http.MethodGet, nil, &scan)
	require.Len(t, scan.Repos, 3, "finding a repo at the home must not stop nested discovery")
}

func TestDashboardGitLinkedDefaultConflictKeepsChanges(t *testing.T) {
	_, _, checkout := gitFixture(t)
	repoGit(t, checkout, "switch", "-c", "feature")
	linked := filepath.Join(t.TempDir(), "linked-default")
	repoGit(t, checkout, "worktree", "add", linked, "trunk")
	// The default branch is the final porcelain record, whose trailing newline
	// is removed by the command helper. Refuse before either discard step.
	tracked := filepath.Join(checkout, "initial")
	require.NoError(t, os.WriteFile(tracked, []byte("edited"), 0600))
	untracked := filepath.Join(checkout, "precious")
	require.NoError(t, os.WriteFile(untracked, []byte("keep"), 0600))
	result := updateGit(t, checkout, true, true, "pull")
	require.Equal(t, "skipped", result["status"], result)
	require.Contains(t, result["detail"], "another worktree")
	data, err := os.ReadFile(tracked)
	require.NoError(t, err)
	require.Equal(t, "edited", string(data))
	require.FileExists(t, untracked)
}

func TestDashboardGitPreviewLocalDefaultWorktrees(t *testing.T) {
	_, _, checkout := gitFixture(t)
	home := filepath.Dir(checkout)
	linked := filepath.Join(home, "default-worktree")
	repoGit(t, checkout, "switch", "-c", "feature")
	repoGit(t, checkout, "worktree", "add", linked, "trunk")
	_, err := db.SetAgentGroupDefaultCwd("code", home)
	require.NoError(t, err)
	// Any attempted SSH access leaves evidence, without making a network call.
	marker := filepath.Join(t.TempDir(), "network-attempt")
	script := filepath.Join(t.TempDir(), "ssh")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\ntouch \"$GIT_NETWORK_MARKER\"\nexit 1\n"), 0700))
	t.Setenv("GIT_NETWORK_MARKER", marker)
	t.Setenv("GIT_SSH_COMMAND", script)
	repoGit(t, checkout, "remote", "set-url", "origin", "ssh://example.invalid/repo")
	// Source is also discovered, on trunk; the feature checkout is excluded.
	var scan struct {
		Repos []struct{ Path, Error string }
	}
	gitAPI(t, http.MethodGet, nil, &scan)
	paths := []string{}
	for _, repo := range scan.Repos {
		paths = append(paths, repo.Path)
		require.Empty(t, repo.Error)
	}
	require.Contains(t, paths, linked)
	require.NotContains(t, paths, checkout)
	require.NoFileExists(t, marker)
}

func TestDashboardGitPreview74Repositories(t *testing.T) {
	remote, _, _ := gitFixture(t)
	home := t.TempDir()
	for i := range 74 {
		path := filepath.Join(home, fmt.Sprintf("repo-%02d", i))
		repoGit(t, home, "clone", "--shared", remote, path)
		repoGit(t, path, "remote", "set-url", "origin", "ssh://example.invalid/repo")
	}
	t.Setenv("GIT_SSH_COMMAND", "false")
	_, err := db.SetAgentGroupDefaultCwd("code", home)
	require.NoError(t, err)
	_, err = db.CreateAgentGroup("overlap", "")
	require.NoError(t, err)
	_, err = db.SetAgentGroupDefaultCwd("overlap", home)
	require.NoError(t, err)
	request, err := http.NewRequest(http.MethodGet, "/api/git-repositories", nil)
	require.NoError(t, err)
	started := time.Now()
	response := testharness.Serve(agentd.BuildDashboardHandlerForTest(), request)
	t.Logf("74-repo local preview: %s; %s", time.Since(started), response.Header().Get("Server-Timing"))
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Header().Get("Server-Timing"), "local_git;dur=")
	var scan struct {
		Repos []struct {
			Error  string
			Groups []string
		}
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &scan))
	require.Len(t, scan.Repos, 74)
	for _, repo := range scan.Repos {
		require.Empty(t, repo.Error)
		require.ElementsMatch(t, []string{"code", "overlap"}, repo.Groups)
	}
}

func TestDashboardGitPreviewMainWithoutCachedDefault(t *testing.T) {
	_, _, checkout := gitFixture(t)
	repoGit(t, checkout, "branch", "-m", "main")
	repoGit(t, checkout, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	var scan struct {
		Repos []struct{ Branch, Error string }
	}
	gitAPI(t, http.MethodGet, nil, &scan)
	require.Len(t, scan.Repos, 1)
	require.Equal(t, "main", scan.Repos[0].Branch)
	require.Empty(t, scan.Repos[0].Error)
	repoGit(t, checkout, "switch", "-c", "feature")
	gitAPI(t, http.MethodGet, nil, &scan)
	require.Empty(t, scan.Repos)
}

func TestDashboardGitBatchAPI(t *testing.T) {
	_, source, checkout := gitFixture(t)
	repoCommit(t, source, "batch-update")
	repoGit(t, source, "push")
	body := map[string]any{"concurrency": 100, "requests": []map[string]any{
		{"group": "code", "path": checkout, "mode": "pull", "switch_default": true},
		{"group": "code", "path": t.TempDir(), "mode": "pull"},
	}}
	request := testharness.JSONRequest(t, http.MethodPost, "/api/git-repositories/batch", body)
	response := testharness.Serve(agentd.BuildDashboardHandlerForTest(), request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "application/x-ndjson", response.Header().Get("Content-Type"))
	statuses := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(response.Body.String()), "\n") {
		var event map[string]string
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		statuses[event["status"]]++
	}
	require.Equal(t, map[string]int{"running": 2, "updated": 1, "skipped": 1, "complete": 1}, statuses)
	require.FileExists(t, filepath.Join(checkout, "batch-update"))
	for _, limit := range []int{0, 101} {
		body["concurrency"] = limit
		response = testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodPost, "/api/git-repositories/batch", body))
		require.Equal(t, http.StatusBadRequest, response.Code)
	}
	body["concurrency"] = 4
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(checkout, alias))
	body["requests"] = []map[string]any{{"group": "code", "path": checkout, "mode": "pull"}, {"group": "code", "path": alias, "mode": "pull"}}
	response = testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodPost, "/api/git-repositories/batch", body))
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.Contains(t, response.Body.String(), "duplicate")
}
