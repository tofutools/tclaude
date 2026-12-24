package fleetbackup_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// newFleet is a made-up machine with tclaude's real database: one agent in
// one group, with a session that is running there.
func newFleet(t *testing.T, workDir string) string {
	t.Helper()
	fleetbackuptest.IsolateHarnessDirs(t)
	home := filepath.Join(testutil.CanonicalTempDir(t), "old")
	require.NoError(t, os.MkdirAll(home, 0o700))
	t.Setenv("HOME", home)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	d, err := db.Open()
	require.NoError(t, err)
	for _, q := range []string{
		"INSERT INTO agents(agent_id, current_conv_id, created_at) VALUES('agt_1', 'conv-1', 1)",
		"INSERT INTO agent_groups(id, name, created_at, default_cwd) VALUES(7, 'team', 1, '/gone/for/good')",
		"INSERT INTO agent_group_members(group_id, agent_id, joined_at) VALUES(7, 'agt_1', 1)",
		"INSERT INTO sessions(id, tmux_session, pid, cwd, conv_id, status, created_at, updated_at) VALUES('s1', 'tmux-1', 1, '" + workDir + "', 'conv-1', 'working', 1, 1)",
	} {
		_, err := d.Exec(q)
		require.NoError(t, err, q)
	}
	for _, rel := range kept {
		if rel != ".tclaude/data/config.json" {
			write(t, home, rel, "keep "+rel)
		}
	}
	openLive(t, home, ".codex/state_5.sqlite")
	return home
}

func newMachine(t *testing.T) string {
	t.Helper()
	home := filepath.Join(testutil.CanonicalTempDir(t), "new")
	db.ResetForTest() // Close the old machine's database.
	t.Setenv("HOME", home)
	return home
}

func query[T any](t *testing.T, home, q string) T {
	t.Helper()
	d, err := sql.Open("sqlite", filepath.Join(home, ".tclaude/data/db.sqlite"))
	require.NoError(t, err)
	defer func() { _ = d.Close() }()
	var v T
	require.NoError(t, d.QueryRow(q).Scan(&v))
	return v
}

func TestRestoreBringsTheFleetBackHeld(t *testing.T) {
	eachStore(t, func(t *testing.T, cfg config.BackupConfig, store fleetbackup.Store) {
		work := t.TempDir()
		old := newFleet(t, work)
		outside := testutil.CanonicalTempDir(t)
		write(t, outside, "dotfiles/skills/s/SKILL.md", "linked")
		require.NoError(t, os.Symlink(filepath.Join(outside, "dotfiles/skills"), filepath.Join(old, ".claude/skills")))
		require.NoError(t, os.Symlink("/nowhere/at/all", filepath.Join(old, ".claude/projects/dangling")))
		_, err := fleetbackup.Run(context.Background(), cfg, store)
		require.NoError(t, err)

		home := newMachine(t)
		// Running tclaude once leaves an unused database.
		_, err = db.Open()
		require.NoError(t, err)
		db.ResetForTest()
		require.False(t, restorehold.Held())
		report, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
		require.NoError(t, err)

		assert.True(t, restorehold.Held())
		assert.Equal(t, 1, report.Agents)
		assert.Equal(t, 1, report.Groups)
		assert.Equal(t, []fleetbackup.MissingFolder{{Path: "/gone/for/good"}}, report.MissingFolders)
		assert.Equal(t, []string{filepath.Join(home, ".claude/projects/dangling")}, report.BrokenLinks)
		assert.DirExists(t, report.SetAside)
		for _, rel := range kept {
			if rel != ".tclaude/data/config.json" {
				raw, err := os.ReadFile(filepath.Join(home, rel))
				require.NoError(t, err)
				assert.Equal(t, "keep "+rel, string(raw))
			}
		}
		raw, err := os.ReadFile(filepath.Join(home, ".claude/skills/s/SKILL.md"))
		require.NoError(t, err)
		assert.Equal(t, "linked", string(raw))
		assert.Equal(t, "agt_1", query[string](t, home, "SELECT agent_id FROM agent_group_members WHERE group_id = 7"))
		assert.Equal(t, "exited", query[string](t, home, "SELECT status FROM sessions WHERE id = 's1'"))
		assert.Zero(t, query[int](t, home, "SELECT pid FROM sessions WHERE id = 's1'"))
		assert.FileExists(t, filepath.Join(home, ".codex/state_5.sqlite"))
		assert.NoDirExists(t, filepath.Join(home, ".tclaude/data/backup-stage"))
		left, err := filepath.Glob(filepath.Join(home, ".tclaude-restore-*"))
		require.NoError(t, err)
		assert.Empty(t, left)

		// A held machine takes no backups, and is not restored over.
		_, err = fleetbackup.Run(context.Background(), cfg, store)
		require.ErrorIs(t, err, restorehold.ErrHeld)
		_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
		require.Error(t, err)
		require.NoError(t, restorehold.Release())
		assert.False(t, restorehold.Held())
	})
}

// A backup can be of a machine that was itself held: the scripts under
// scripts/backup copy whatever is there, and a machine whose hold was
// released keeps that record. The new machine is held by its own restore.
func TestRestoreOfAMachineThatWasHeld(t *testing.T) {
	for name, file := range map[string]string{"held": restorehold.FileName, "released": "restore-released.json"} {
		t.Run(name, func(t *testing.T) {
			old := newFleet(t, t.TempDir())
			store := &heldStore{Store: &fleetbackuptest.Store{}, file: filepath.Join(old, ".tclaude/data", file)}
			_, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
			require.NoError(t, err)
			newMachine(t)
			report, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
			require.NoError(t, err)
			info, err := restorehold.Load()
			require.NoError(t, err)
			assert.Equal(t, report.Snapshot.ID, info.Snapshot)
			assert.NotEqual(t, "the-first-machine", info.Host)
		})
	}
}

// heldStore puts a hold file on the machine just before it is copied.
type heldStore struct {
	*fleetbackuptest.Store
	file string
}

func (s *heldStore) Backup(ctx context.Context, req fleetbackup.BackupRequest) (fleetbackup.BackupResult, error) {
	if err := os.WriteFile(s.file, []byte(`{"host":"the-first-machine"}`), 0o600); err != nil {
		return fleetbackup.BackupResult{}, err
	}
	return s.Store.Backup(ctx, req)
}

func TestRestoreLeavesAUsedHomeAlone(t *testing.T) {
	newFleet(t, t.TempDir())
	store := &fleetbackuptest.Store{}
	_, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)

	t.Run("a harness was used", func(t *testing.T) {
		home := newMachine(t)
		write(t, home, ".claude/projects/-w/mine.jsonl", "mine")
		_, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
		require.ErrorContains(t, err, "~/.claude/projects")
		assert.Equal(t, map[string]string{".claude/projects/-w/mine.jsonl": "mine"}, filesUnder(t, home))
	})
	t.Run("tclaude has groups", func(t *testing.T) {
		newMachine(t)
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec("INSERT INTO agent_groups(name, created_at) VALUES('mine', 1)")
		require.NoError(t, err)
		_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
		require.ErrorContains(t, err, "already has agents or groups")
		assert.False(t, restorehold.Held())
	})
	t.Run("a login is in the way of nothing", func(t *testing.T) {
		home := newMachine(t)
		write(t, home, ".claude/.credentials.json", "mine")
		_, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(home, ".claude/.credentials.json"))
	})
}

// failingRestore breaks off while unpacking.
type failingRestore struct{ *fleetbackuptest.Store }

func (s failingRestore) Restore(ctx context.Context, id, folder string, include []string, target string) error {
	_ = s.Store.Restore(ctx, id, folder, include, target)
	return errors.New("connection lost")
}

func TestABrokenOffRestoreLeavesNothing(t *testing.T) {
	newFleet(t, t.TempDir())
	store := &fleetbackuptest.Store{}
	_, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	home := newMachine(t)
	_, err = fleetbackup.Restore(context.Background(), failingRestore{store}, fleetbackup.RestoreOptions{})
	require.ErrorContains(t, err, "connection lost")
	assert.Empty(t, filesUnder(t, home))
}

func TestFindSnapshotAsksWhichMachine(t *testing.T) {
	store := &fleetbackuptest.Store{}
	dir := t.TempDir()
	for _, host := range []string{"a", "b", "a"} {
		_, err := store.Backup(context.Background(), fleetbackup.BackupRequest{Dir: dir, Tag: fleetbackup.Tag, Host: host})
		require.NoError(t, err)
	}
	_, err := fleetbackup.FindSnapshot(context.Background(), store, "", "")
	require.ErrorContains(t, err, "a, b")
	snap, err := fleetbackup.FindSnapshot(context.Background(), store, "", "a")
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(snap.ID, "3"))
	snap, err = fleetbackup.FindSnapshot(context.Background(), store, "fake0002", "")
	require.NoError(t, err)
	assert.Equal(t, "b", snap.Hostname)
	_, err = fleetbackup.FindSnapshot(context.Background(), store, "fake", "")
	require.Error(t, err)
}
