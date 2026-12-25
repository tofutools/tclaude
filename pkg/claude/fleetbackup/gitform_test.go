package fleetbackup_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func TestReadableGitCopy(t *testing.T) {
	top := testutil.CanonicalTempDir(t)
	home := newFleet(t, "/w")
	_, err := func() (any, error) {
		d, err := db.Open()
		if err != nil {
			return nil, err
		}
		return d.Exec("UPDATE sessions SET cwd = ?, exit_callback_token_hash = ?", home+"/git/x", planted)
	}()
	require.NoError(t, err)
	for _, rel := range plantedLogins {
		write(t, home, rel, planted)
	}
	repo := filepath.Join(top, "copy")
	cfg := config.BackupGitConfig{Repository: repo, Push: true}
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec("INSERT INTO agent_messages(from_conv, to_conv, body, created_at) VALUES('a', 'b', 'use ghp_" + strings.Repeat("c3D4", 9) + "', 1)")
	require.NoError(t, err)

	// The operator's own Git settings and hooks play no part.
	write(t, top, "gitconfig", "[commit]\n\tgpgSign = true\n[core]\n\thooksPath = /nowhere\n\tautocrlf = true\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(top, "gitconfig"))

	_, err = fleetbackup.RunGit(context.Background(), cfg)
	require.ErrorContains(t, err, "was not pushed")
	state, err := fleetbackup.LoadState(fleetbackup.GitForm)
	require.NoError(t, err)
	assert.Equal(t, 1, state.Failures)
	assert.Len(t, state.Warnings, 1, "what is in the copy is told even when it was not pushed")
	remote := filepath.Join(top, "remote.git")
	gitOut(t, top, "init", "-q", "--bare", "-b", "main", remote)
	gitOut(t, repo, "remote", "add", "origin", remote)
	state, err = fleetbackup.RunGit(context.Background(), cfg)
	require.NoError(t, err)
	assert.Zero(t, state.Failures)
	require.Len(t, state.Warnings, 1)
	assert.Equal(t, gitOut(t, repo, "rev-parse", "HEAD"), state.Snapshot)
	assert.Equal(t, gitOut(t, repo, "rev-parse", "HEAD"), gitOut(t, remote, "rev-parse", "main"))
	assert.Equal(t, "1", gitOut(t, repo, "rev-list", "--count", "HEAD"), "nothing changed, so there is no second commit")

	for name, content := range filesUnder(t, repo) {
		if !strings.HasPrefix(name, ".git/") {
			assert.NotContains(t, content, planted, name)
		}
	}
	info, err := os.Stat(filepath.Join(repo, "manifest.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// What looks like a credential is counted, and what is gone goes.
	// A pass that Git was killed in leaves a lock and files that nobody counted.
	write(t, repo, ".git/index.lock", "")
	require.NoError(t, os.Chtimes(filepath.Join(repo, ".git/index.lock"), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)))
	_, err = d.Exec("INSERT INTO agent_messages(from_conv, to_conv, body, created_at) VALUES('a', 'b', 'use ghp_" + strings.Repeat("a1B2", 9) + "', 1)")
	require.NoError(t, err)
	_, err = d.Exec("DELETE FROM agent_group_members")
	require.NoError(t, err)
	state, err = fleetbackup.RunGit(context.Background(), cfg)
	require.NoError(t, err)
	require.Len(t, state.Warnings, 1)
	assert.Contains(t, state.Warnings[0], "2 places")
	assert.NotContains(t, state.Warnings[0], "ghp_")
	assert.NoFileExists(t, filepath.Join(repo, "database/tables/agent_group_members/00001.jsonl"))
	state, err = fleetbackup.RunGit(context.Background(), cfg)
	require.NoError(t, err)
	assert.Len(t, state.Warnings, 1, "it is still there")

	// Another user restores a clone, from the first commit.
	clone := filepath.Join(top, "clone")
	gitOut(t, top, "clone", "-q", remote, clone)
	first := gitOut(t, clone, "rev-list", "--max-parents=0", "HEAD")
	store, err := fleetbackup.OpenGitForm(clone)
	require.NoError(t, err)
	home = newMachine(t)
	report, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{Snapshot: first[:10]})
	require.NoError(t, err)
	assert.Equal(t, 1, report.Agents)
	assert.False(t, report.Manifest.Time.IsZero())
	assert.Equal(t, home+"/git/x", query[string](t, home, "SELECT cwd FROM sessions"))
	assert.Equal(t, "agt_1", query[string](t, home, "SELECT agent_id FROM agent_group_members"))
	assert.True(t, restorehold.Held())
	_, err = fleetbackup.RunGit(context.Background(), cfg)
	require.ErrorIs(t, err, restorehold.ErrHeld)
}

// Without the conversations, the database still says where they would be.
func TestReadableCopyMapsConversationsItDoesNotHave(t *testing.T) {
	home := newFleet(t, "/w")
	d, err := db.Open()
	require.NoError(t, err)
	old := filepath.Join(home, ".claude/projects", convops.PathToProjectDir(home+"/x"))
	_, err = d.Exec("INSERT INTO conv_index(conv_id, project_dir, full_path, project_path, file_mtime, file_size, indexed_at) VALUES('conv-1', ?, ?, ?, 1, 1, 1)",
		old, old+"/conv-1.jsonl", home+"/x")
	require.NoError(t, err)
	repo := filepath.Join(testutil.CanonicalTempDir(t), "copy")
	_, err = fleetbackup.RunGit(context.Background(), config.BackupGitConfig{Repository: repo})
	require.NoError(t, err)
	store, err := fleetbackup.OpenGitForm(repo)
	require.NoError(t, err)
	home = newMachine(t)
	_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".claude/projects", convops.PathToProjectDir(home+"/x"), "conv-1.jsonl"),
		query[string](t, home, "SELECT full_path FROM conv_index"))
}

func TestReadableCopyDoesNotTakeOverAFolder(t *testing.T) {
	home := newFleet(t, "/w")
	mine := testutil.CanonicalTempDir(t)
	gitOut(t, mine, "init", "-q")
	write(t, mine, "manifest.json", `{"version":1,"name":"my app"}`)
	write(t, mine, "database/migrations/1.sql", "mine")
	// Git would find the repository above these.
	write(t, mine, "broken/.git/x", "")
	write(t, mine, "file/.git", "gitdir: ../.git")
	before := filesUnder(t, mine)
	for _, dir := range []string{mine, filepath.Join(mine, "broken"), filepath.Join(mine, "file"), filepath.Join(home, ".tclaude/data/copy")} {
		_, err := fleetbackup.RunGit(context.Background(), config.BackupGitConfig{Repository: dir})
		require.Error(t, err, dir)
	}
	assert.Equal(t, before, filesUnder(t, mine))

	// An empty one, with the operator's remote in it, is fine.
	empty := testutil.CanonicalTempDir(t)
	gitOut(t, empty, "init", "-q")
	gitOut(t, empty, "remote", "add", "origin", "/nowhere")
	_, err := fleetbackup.RunGit(context.Background(), config.BackupGitConfig{Repository: empty})
	require.NoError(t, err)
}

// agentd is stopped, or the time limit reached, while Git is writing. A lock
// left behind would make every later pass fail.
func TestReadableCopyGoesOnAfterAStoppedPass(t *testing.T) {
	newFleet(t, "/w")
	d, err := db.Open()
	require.NoError(t, err)
	// Enough that Git is busy for a while.
	_, err = d.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 60)
		INSERT INTO agent_messages(from_conv, to_conv, body, created_at) SELECT 'a', 'b', hex(randomblob(50000)), 1 FROM n`)
	require.NoError(t, err)
	repo := filepath.Join(testutil.CanonicalTempDir(t), "copy")
	cfg := config.BackupGitConfig{Repository: repo}
	lock := filepath.Join(repo, ".git/index.lock")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := fleetbackup.RunGit(ctx, cfg)
		done <- err
	}()
	busy := func() bool { // Adding the files, with the lock held.
		_, tables := os.Stat(filepath.Join(repo, "database/tables"))
		_, locked := os.Stat(lock)
		return tables == nil && locked == nil
	}
	for deadline := time.Now().Add(30 * time.Second); !busy(); time.Sleep(time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("the pass ended before it could be stopped: %v", err)
		default:
		}
		require.True(t, time.Now().Before(deadline), "Git never took its lock")
	}
	cancel()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the pass did not stop")
	}
	// Git may or may not have removed its lock. The next pass goes on also with
	// one that is left behind.
	require.NoError(t, os.WriteFile(lock, nil, 0o600))

	state, err := fleetbackup.RunGit(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, gitOut(t, repo, "rev-parse", "HEAD"), state.Snapshot)
	assert.Empty(t, gitOut(t, repo, "status", "--porcelain"))
	assert.NoFileExists(t, lock)
}
