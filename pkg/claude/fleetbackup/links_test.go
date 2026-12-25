package fleetbackup_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func link(t *testing.T, home, rel, to string) {
	t.Helper()
	file := filepath.Join(home, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.RemoveAll(file))
	require.NoError(t, os.Symlink(to, file))
}

func readFile(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	return string(raw)
}

// Two harnesses share one file and one folder of the operator's dotfiles.
func TestSharedDotfilesComeBackForBothHarnesses(t *testing.T) {
	eachStore(t, func(t *testing.T, cfg config.BackupConfig, store fleetbackup.Store) {
		home := newFleet(t, t.TempDir())
		write(t, home, "dotfiles/AGENTS.md", "rules")
		write(t, home, "dotfiles/skills/s/SKILL.md", "skill")
		for _, rel := range []string{".claude/CLAUDE.md", ".codex/AGENTS.md"} {
			link(t, home, rel, filepath.Join(home, "dotfiles/AGENTS.md"))
		}
		for _, rel := range []string{".claude/skills", ".codex/skills"} {
			link(t, home, rel, filepath.Join(home, "dotfiles/skills"))
		}
		_, err := fleetbackup.Run(context.Background(), cfg, store)
		require.NoError(t, err)
		home = newMachine(t)
		report, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
		require.NoError(t, err)
		assert.Empty(t, report.BrokenLinks)
		for _, h := range []string{".claude/CLAUDE.md", ".codex/AGENTS.md"} {
			assert.Equal(t, "rules", readFile(t, filepath.Join(home, h)))
		}
		for _, h := range []string{".claude", ".codex"} {
			assert.Equal(t, "skill", readFile(t, filepath.Join(home, h, "skills/s/SKILL.md")))
		}
	})
}

// The folder that a harness's skills link to is also a repository that an
// agent works in: the agent's folder is still the repository.
func TestAWorkingFolderIsNotTheHarnessFolderThatLinksToIt(t *testing.T) {
	repo := filepath.Join(testutil.CanonicalTempDir(t), "my-skills")
	write(t, repo, "s/SKILL.md", "skill")
	home := newFleet(t, repo)
	link(t, home, ".claude/skills", repo)
	store := &fleetbackuptest.Store{AllowOutside: true}
	_, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	home = newMachine(t)
	_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.NoError(t, err)
	assert.Equal(t, repo, query[string](t, home, "SELECT cwd FROM sessions"))
	assert.Equal(t, "skill", readFile(t, filepath.Join(home, ".claude/skills/s/SKILL.md")))
}

// A restore on the old machine, or with its data disk attached, must not
// change what the links in the backup lead to.
func TestRestoreDoesNotReachThroughLinks(t *testing.T) {
	home := newFleet(t, "/w")
	outside := testutil.CanonicalTempDir(t)
	index := `{"entries":[{"projectPath":"` + home + `/x"}]}`
	write(t, outside, "project/sessions-index.json", index)
	write(t, outside, "project/c.jsonl", `{"cwd":"`+home+`/x"}`)
	write(t, outside, "pi/--w--/1_a.jsonl", `{"cwd":"`+home+`/x"}`)
	link(t, home, ".claude/projects/-linked", filepath.Join(outside, "project"))
	link(t, home, ".pi/agent/sessions", filepath.Join(outside, "pi"))
	before := filesUnder(t, outside)
	store := &fleetbackuptest.Store{}
	state, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	require.Len(t, state.Warnings, 1)
	assert.Contains(t, state.Warnings[0], "2 links lead to folders that are not backed up")
	newMachine(t)
	_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{Map: map[string]string{"/w": "/elsewhere"}})
	require.NoError(t, err)
	assert.Equal(t, before, filesUnder(t, outside))
}

func TestPiSessionsInAFolderOfTheirOwn(t *testing.T) {
	for name, inHome := range map[string]bool{"in the home folder": true, "outside it": false} {
		t.Run(name, func(t *testing.T) {
			home := newFleet(t, "/w")
			own := filepath.Join(home, "pis")
			if !inHome {
				own = filepath.Join(testutil.CanonicalTempDir(t), "pis")
			}
			write(t, own, "2_b.jsonl", `{"type":"session","cwd":"`+home+`/x"}`)
			write(t, home, ".pi/agent/settings.json", `{"sessionDir":"`+own+`"}`)
			store := &fleetbackuptest.Store{AllowOutside: true}
			_, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
			require.NoError(t, err)
			home = newMachine(t)
			_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
			require.NoError(t, err)
			var pi struct {
				SessionDir string `json:"sessionDir"`
			}
			require.NoError(t, json.Unmarshal([]byte(readFile(t, filepath.Join(home, ".pi/agent/settings.json"))), &pi))
			assert.Equal(t, `{"type":"session","cwd":"`+home+`/x"}`, readFile(t, filepath.Join(pi.SessionDir, "2_b.jsonl")))
			assert.FileExists(t, filepath.Join(home, ".pi/agent/sessions/--work--/1_a.jsonl"), "the default folder's older sessions")
		})
	}
}

func TestLoginsInAHarnessDatabaseAreTakenOut(t *testing.T) {
	home := newFleet(t, "/w")
	file := filepath.Join(home, ".local/share/opencode/opencode.db")
	d, err := sql.Open("sqlite", file)
	require.NoError(t, err)
	_, err = d.Exec(`CREATE TABLE account(id TEXT, access_token TEXT NOT NULL, refresh_token TEXT NOT NULL);
		CREATE TABLE credential(id TEXT, value TEXT NOT NULL);
		INSERT INTO account VALUES('me', 'planted-login-secret', 'planted-login-secret');
		INSERT INTO credential VALUES('c', 'planted-login-secret')`)
	require.NoError(t, err)
	require.NoError(t, d.Close())
	store := &fleetbackuptest.Store{}
	_, err = fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	home = newMachine(t)
	_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.NoError(t, err)
	raw := readFile(t, filepath.Join(home, ".local/share/opencode/opencode.db"))
	assert.Contains(t, raw, "credential")
	assert.NotContains(t, raw, planted)
}

// The machine died, or the operator killed the restore.
func TestAnInterruptedRestoreCanBeRunAgain(t *testing.T) {
	newFleet(t, "/w")
	store := &fleetbackuptest.Store{}
	_, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)

	home := newMachine(t)
	// Killed while moving: one folder was in place, and is used by now.
	write(t, home, ".tclaude-restore-1/moves.json", `[".claude/projects",".codex/sessions",".tclaude"]`)
	write(t, home, ".tclaude-restore-1/home/.codex/sessions/old", "x")
	write(t, home, ".tclaude-restore-1/home/.tclaude/data/restore-hold.json", "{}")
	write(t, home, ".claude/projects/-w/written-since.jsonl", "mine")
	// Killed while unpacking.
	write(t, home, ".tclaude-restore-2/home/.claude/projects/half", "x")

	report, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.NoError(t, err)
	require.Len(t, report.Interrupted, 1)
	assert.Equal(t, "mine", readFile(t, filepath.Join(report.Interrupted[0], "home/.claude/projects/-w/written-since.jsonl")))
	assert.FileExists(t, filepath.Join(home, ".claude/projects/-work/conv.jsonl"))
	assert.True(t, restorehold.Held())
	left, err := filepath.Glob(filepath.Join(home, ".tclaude-restore-*"))
	require.NoError(t, err)
	assert.Empty(t, left)

	// Killed after the last move: that restore is complete, and stays.
	write(t, home, ".tclaude-restore-3/moves.json", `[".claude/projects",".tclaude"]`)
	_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.ErrorContains(t, err, "already has agents or groups")
	assert.FileExists(t, filepath.Join(home, ".claude/projects/-work/conv.jsonl"))
	// Killed before it, and the home is in use since: a refusal moves nothing.
	write(t, home, ".tclaude-restore-3/home/.tclaude/data/restore-hold.json", "{}")
	_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.ErrorContains(t, err, "already has agents or groups")
	assert.FileExists(t, filepath.Join(home, ".claude/projects/-work/conv.jsonl"))
	db.ResetForTest()
}
