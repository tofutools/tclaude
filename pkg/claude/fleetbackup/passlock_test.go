package fleetbackup_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const passInRepository = "TCLAUDE_TEST_PASS_IN"

// TestPassInAnotherProcess is the other process of the next test.
func TestPassInAnotherProcess(t *testing.T) {
	repo := os.Getenv(passInRepository)
	if repo == "" {
		t.Skip("run by TestGitCopyAfterTclaudeWasKilled")
	}
	_, _ = fleetbackup.RunGit(t.Context(), config.BackupGitConfig{Repository: repo})
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		require.True(t, time.Now().Before(deadline), "never happened: %s", what)
	}
}

// The daemon is killed in the middle of a pass, and its Git lives on: the next
// pass waits. When that Git is gone too, what it left stands in nobody's way.
func TestGitCopyAfterTclaudeWasKilled(t *testing.T) {
	newFleet(t, "/w")
	db.ResetForTest()
	top := testutil.CanonicalTempDir(t)
	repo := filepath.Join(top, "copy")
	cfg := config.BackupGitConfig{Repository: repo}

	// A Git that hangs while it adds files, with its lock file made.
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	write(t, top, "bin/git", `#!/bin/sh
case "$*" in *" add "*) : > "`+repo+`/.git/index.lock"; echo $$ > "`+top+`/pid.new"; mv "`+top+`/pid.new" "`+top+`/pid"; exec sleep 600;; esac
exec "`+realGit+`" "$@"
`)
	require.NoError(t, os.Chmod(filepath.Join(top, "bin/git"), 0o700))
	daemon := exec.Command(os.Args[0], "-test.run=^TestPassInAnotherProcess$")
	daemon.Env = append(os.Environ(), passInRepository+"="+repo, "PATH="+filepath.Join(top, "bin")+":"+os.Getenv("PATH"))
	require.NoError(t, daemon.Start())
	t.Cleanup(func() { _ = daemon.Process.Kill() })
	var git int
	eventually(t, "Git adding files", func() bool {
		raw, err := os.ReadFile(filepath.Join(top, "pid"))
		if err == nil {
			git, err = strconv.Atoi(strings.TrimSpace(string(raw)))
			require.NoError(t, err)
		}
		return err == nil
	})
	t.Cleanup(func() { _ = syscall.Kill(git, syscall.SIGKILL) })
	_, err = fleetbackup.RunGit(t.Context(), cfg)
	require.ErrorIs(t, err, fleetbackup.ErrRunning, "the daemon's pass is running")

	require.NoError(t, daemon.Process.Kill())
	_ = daemon.Wait()
	_, err = fleetbackup.RunGit(t.Context(), cfg)
	require.ErrorIs(t, err, fleetbackup.ErrRunning, "its Git is still at it")
	assert.FileExists(t, filepath.Join(repo, ".git/index.lock"))

	require.NoError(t, syscall.Kill(git, syscall.SIGKILL))
	for _, name := range []string{"HEAD.lock", "config.lock", "packed-refs.lock", "refs/heads/main.lock"} {
		write(t, repo, ".git/"+name, "")
	}
	eventually(t, "the next pass", func() bool {
		_, err = fleetbackup.RunGit(t.Context(), cfg)
		return err != fleetbackup.ErrRunning
	})
	require.NoError(t, err)
	assert.Empty(t, gitOut(t, repo, "status", "--porcelain"))
	assert.Equal(t, "1", gitOut(t, repo, "rev-list", "--count", "HEAD"))
}

// Killed while tclaude was making the repository.
func TestGitCopyAfterItsRepositoryWasHalfMade(t *testing.T) {
	newFleet(t, "/w")
	repo := testutil.CanonicalTempDir(t)
	write(t, repo, ".tclaude-new/.git/config.lock", "")
	_, err := fleetbackup.RunGit(t.Context(), config.BackupGitConfig{Repository: repo})
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(repo, ".tclaude-new"))
	assert.Equal(t, repo, gitOut(t, repo, "rev-parse", "--show-toplevel"))
}

// restic never removes a lock that a killed restic left: one from a backup
// stops the cleanup, and one from a cleanup stops every backup.
func TestResticLocksOfAKilledResticAreRemoved(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic is not installed")
	}
	newHome(t)
	t.Setenv("RESTIC_CACHE_DIR", t.TempDir())
	t.Setenv("RESTIC_PASSWORD", "made-up")
	t.Setenv("RESTIC_REPOSITORY_FILE", "")
	repo := filepath.Join(t.TempDir(), "repo")
	cfg := settings(config.BackupConfig{Repository: repo})
	open := func() fleetbackup.Store {
		store, err := fleetbackup.OpenRestic(cfg)
		require.NoError(t, err)
		return store
	}
	first, err := fleetbackup.Run(t.Context(), cfg, open())
	require.NoError(t, err)
	locks := func() int {
		entries, err := os.ReadDir(filepath.Join(repo, "locks"))
		require.NoError(t, err)
		return len(entries)
	}
	// hang starts a restic that holds its lock until it is killed.
	hang := func(args ...string) *exec.Cmd {
		cmd := exec.Command("restic", append([]string{"-r", repo}, args...)...)
		stdin, err := cmd.StdinPipe()
		require.NoError(t, err)
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = stdin.(io.Closer).Close(); _ = cmd.Process.Kill() })
		eventually(t, "restic taking its lock", func() bool { return locks() == 1 })
		return cmd
	}
	kill := func(cmd *exec.Cmd) {
		require.NoError(t, cmd.Process.Kill())
		_ = cmd.Wait()
		require.Equal(t, 1, locks(), "a killed restic leaves its lock")
	}

	backup := hang("backup", "--stdin", "--tag", "other")
	require.NoError(t, open().Init(context.Background()))
	require.Equal(t, 1, locks(), "a running restic keeps its lock")
	kill(backup)
	// The cleanup is due again, and takes the whole repository.
	require.NoError(t, os.Remove(filepath.Join(os.Getenv("HOME"), ".tclaude/data/backup/state.json")))
	state, err := fleetbackup.Run(t.Context(), cfg, open())
	require.NoError(t, err)
	assert.Empty(t, state.Warnings)
	assert.False(t, state.LastPrune.IsZero())

	exclusive := func() { kill(hang("check", "--read-data", "--no-cache", "--limit-download", "1")) }
	exclusive()
	_, err = fleetbackup.Run(t.Context(), cfg, open())
	require.NoError(t, err)
	exclusive()
	require.NoError(t, open().Restore(t.Context(), first.Snapshot, "", nil, t.TempDir()))
}

// A folder of somebody else's is refused and left as it is.
func TestGitCopyLeavesAnotherFolderAlone(t *testing.T) {
	newFleet(t, "/w")
	for _, files := range [][]string{{".tclaude-new/mine", "other"}, {".tclaude-new/mine"}} {
		repo := testutil.CanonicalTempDir(t)
		for _, file := range files {
			write(t, repo, file, "mine")
		}
		_, err := fleetbackup.RunGit(t.Context(), config.BackupGitConfig{Repository: repo})
		require.ErrorContains(t, err, "not a tclaude backup")
		assert.Len(t, filesUnder(t, repo), len(files))
	}
}
