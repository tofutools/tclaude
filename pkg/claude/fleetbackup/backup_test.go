package fleetbackup_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const planted = "planted-login-secret"

// plantedLogins are made-up logins in every place a harness or tclaude's
// per-agent copies keep one. None may reach a backup.
var plantedLogins = []string{
	".claude/.credentials.json",
	".claude/projects/-work/.credentials.json",
	".claude.json",
	".codex/auth.json",
	".copilot/config.json",
	".copilot/mcp-oauth-tokens.json",
	".copilot/mcp-oauth-config/server.json",
	".gemini/oauth_creds.json",
	".gemini/google_accounts.json",
	".gemini/gemini-credentials.json",
	".gemini/mcp-oauth-tokens.json",
	".gemini/mcp-oauth-tokens-v2.json",
	".gemini/.env",
	".gemini/a2a-oauth-tokens.json",
	".pi/agent/auth.json",
	".pi/agent/mcp-auth.json",
	".pi/agent/oauth.json",
	".local/share/opencode/auth.json",
	".local/share/opencode/mcp-auth.json",
	".local/share/tclaude/opencode-agents/agt_1/data/opencode/auth.json",
	".local/share/tclaude/opencode-agents/agt_1/data/opencode/mcp-auth.json",
	".tclaude/pi-agent/host/conv/auth.json",
	".tclaude/data/pi-walled-agents/host/conv/auth.json",
	".tclaude/api/codex/agt_1/auth.json",
	".tclaude/data/claude-subscription.token",
	".tclaude/data/launch-scripts/1.sh",
	".tclaude/data/harness-operations/credential-backups/b1.json",
}

// kept are files that must be in every backup.
var kept = []string{
	".tclaude/data/config.json",
	".tclaude/data/federation/instance.key",
	".tclaude/data/remote-access/auth.json", // tclaude's own, not a login
	".claude/projects/-work/conv.jsonl",
	".claude/settings.json",
	".codex/sessions/2026/12/25/rollout-1.jsonl",
	".codex/config.toml",
	".copilot/session-state/s1/events.jsonl",
	".gemini/tmp/p/chats/session-1.json",
	".pi/agent/sessions/--work--/1_a.jsonl",
	".local/share/opencode/storage/s.json",
}

// liveDatabases are SQLite files that must be copied consistently.
var liveDatabases = []string{
	".tclaude/data/db.sqlite",
	".codex/state_5.sqlite",
	".copilot/session-store.db",
	".copilot/session-state/s1/session.db",
	".local/share/opencode/opencode.db",
	".local/share/tclaude/opencode-agents/agt_1/data/opencode/opencode.db",
}

func write(t *testing.T, home, rel, body string) {
	t.Helper()
	file := filepath.Join(home, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
}

// openLive creates a database whose rows are still in the write-ahead log,
// and keeps it open as a running harness would.
func openLive(t *testing.T, home, rel string) {
	t.Helper()
	file := filepath.Join(home, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	d, err := sql.Open("sqlite", file+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	_, err = d.Exec("CREATE TABLE t(name TEXT); INSERT INTO t VALUES('" + rel + "')")
	require.NoError(t, err)
	if rel == ".tclaude/data/db.sqlite" {
		_, err = d.Exec("CREATE TABLE sessions(conv_id, cwd); CREATE TABLE agents(current_conv_id, retired_at); CREATE TABLE agent_groups(default_cwd, archived_at)")
		require.NoError(t, err)
	}
}

// newHome is a made-up machine. The folder name holds characters that mean
// something in a pattern.
func newHome(t *testing.T) string {
	t.Helper()
	fleetbackuptest.IsolateHarnessDirs(t)
	home := filepath.Join(testutil.CanonicalTempDir(t), "ho[m]e $x")
	require.NoError(t, os.MkdirAll(home, 0o700))
	t.Setenv("HOME", home)
	for _, rel := range plantedLogins {
		write(t, home, rel, planted)
	}
	for _, rel := range kept {
		write(t, home, rel, "keep "+rel)
	}
	for _, rel := range liveDatabases {
		openLive(t, home, rel)
	}
	return home
}

// filesUnder reads every regular file below dir.
func filesUnder(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(file)
		rel, _ := filepath.Rel(dir, file)
		out[rel] = string(raw)
		return err
	}))
	return out
}

func settings(b config.BackupConfig) config.BackupConfig {
	return (&config.Config{Backup: &b}).BackupSettings()
}

// eachStore runs a test on the fake and, where it is installed, on restic.
func eachStore(t *testing.T, run func(t *testing.T, cfg config.BackupConfig, store fleetbackup.Store)) {
	t.Run("fake", func(t *testing.T) {
		run(t, settings(config.BackupConfig{}), &fleetbackuptest.Store{AllowOutside: true})
	})
	t.Run("restic", func(t *testing.T) {
		if _, err := exec.LookPath("restic"); err != nil {
			t.Skip("restic is not installed")
		}
		t.Setenv("RESTIC_CACHE_DIR", t.TempDir())
		t.Setenv("RESTIC_PASSWORD", "made-up")
		cfg := settings(config.BackupConfig{Repository: filepath.Join(t.TempDir(), "repo")})
		store, err := fleetbackup.OpenRestic(cfg)
		require.NoError(t, err)
		run(t, cfg, store)
	})
}

func unpack(t *testing.T, store fleetbackup.Store, snapshot string) map[string]string {
	t.Helper()
	out := t.TempDir()
	require.NoError(t, store.Restore(context.Background(), snapshot, "", nil, out))
	return filesUnder(t, out)
}

func TestBackupLeavesLoginsOutAndKeepsTheRest(t *testing.T) {
	eachStore(t, func(t *testing.T, cfg config.BackupConfig, store fleetbackup.Store) {
		home := newHome(t)
		write(t, home, "work/notes.txt", "extra")
		write(t, home, ".tclaude/data/output.log", "log")
		cfg.ExtraFolders = []string{"~/work"}
		state, err := fleetbackup.Run(context.Background(), cfg, store)
		require.NoError(t, err)
		assert.Empty(t, state.Warnings)

		files := unpack(t, store, state.Snapshot)
		for name, body := range files {
			assert.NotContains(t, body, planted, "a login reached the backup: %s", name)
		}
		for _, rel := range kept {
			assert.Equal(t, "keep "+rel, files[rel], rel)
		}
		assert.Equal(t, "extra", files["work/notes.txt"])
		assert.NotContains(t, files, ".tclaude/data/output.log")
		for _, rel := range liveDatabases {
			assert.NotContains(t, files, rel, "a live database was copied as it is")
			assert.NotContains(t, files, rel+"-wal")
			copied := filepath.Join(t.TempDir(), "copy.db")
			require.Contains(t, files, ".tclaude/data/backup-stage/"+rel)
			require.NoError(t, os.WriteFile(copied, []byte(files[".tclaude/data/backup-stage/"+rel]), 0o600))
			d, err := sql.Open("sqlite", copied)
			require.NoError(t, err)
			var name string
			require.NoError(t, d.QueryRow("SELECT name FROM t").Scan(&name))
			assert.Equal(t, rel, name)
			require.NoError(t, d.Close())
		}
		assert.NoDirExists(t, filepath.Join(home, ".tclaude/data/backup-stage"), "the copies are removed afterwards")
	})
}

// Every harness has to say what a backup of it needs, so that a new one is
// not silently left out.
func TestEveryHarnessHasABackupContract(t *testing.T) {
	for _, name := range harness.Names() {
		h, _ := harness.Get(name)
		if name == harness.ShellName {
			continue
		}
		if h.Experimental && h.BackupUnavailableReason != "" {
			require.Nil(t, h.Backup, name)
			continue
		}
		require.NotNil(t, h.Backup, name)
		assert.NotEmpty(t, h.Backup.LoginFiles, name)
		assert.NotEmpty(t, h.Backup.Stores(), name)
	}
}

func TestLinkedAndOutsideDirectoriesAreBackedUp(t *testing.T) {
	eachStore(t, func(t *testing.T, cfg config.BackupConfig, store fleetbackup.Store) {
		home := newHome(t)
		outside := testutil.CanonicalTempDir(t)
		write(t, outside, "codex/sessions/r.jsonl", "outside")
		write(t, outside, "codex/auth.json", planted)
		write(t, outside, "dotfiles/CLAUDE.md", "linked")
		t.Setenv("CODEX_HOME", filepath.Join(outside, "codex"))
		require.NoError(t, os.RemoveAll(filepath.Join(home, ".codex/sessions")))
		require.NoError(t, os.Symlink(filepath.Join(outside, "dotfiles/CLAUDE.md"), filepath.Join(home, ".claude/CLAUDE.md")))
		state, err := fleetbackup.Run(context.Background(), cfg, store)
		require.NoError(t, err)
		// The machine's own top folders cannot be restored with their owner,
		// so read the two folders the way a restore does.
		out := t.TempDir()
		require.NoError(t, store.Restore(context.Background(), state.Snapshot, filepath.Join(outside, "codex/sessions"), nil, out))
		assert.Equal(t, map[string]string{"r.jsonl": "outside"}, filesUnder(t, out))
		out = t.TempDir()
		require.NoError(t, store.Restore(context.Background(), state.Snapshot, filepath.Join(outside, "dotfiles"), []string{"CLAUDE.md"}, out))
		assert.Equal(t, map[string]string{"CLAUDE.md": "linked"}, filesUnder(t, out))
	})
}

func TestExtraFoldersMustStayClearOfTheRest(t *testing.T) {
	home := newHome(t)
	require.NoError(t, os.MkdirAll(filepath.Join(home, "work"), 0o700))
	for _, folder := range []string{"~", "/", "~/.claude", "~/.claude/projects", "~/.local", "~/.tclaude/data"} {
		_, err := fleetbackup.BuildPlan(settings(config.BackupConfig{ExtraFolders: []string{folder}}))
		assert.Error(t, err, folder)
	}
	plan, err := fleetbackup.BuildPlan(settings(config.BackupConfig{ExtraFolders: []string{"~/work", "~/gone"}}))
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(plan.Roots, func(r fleetbackup.Root) bool { return r.Dest == "work" }))
	assert.Len(t, plan.Warnings, 1)
}

func TestFilterReadsPatternsAsResticDoes(t *testing.T) {
	for _, tc := range []struct {
		pattern, file string
		want          bool
	}{
		{"/h/**/auth.json", "/h/auth.json", true},
		{"/h/**/auth.json", "/h/a/b/auth.json", true},
		{"/h/**/auth.json", "/h/a/other.json", false},
		{"/h/**/", "/h", true},
		{"/h/data", "/h/data/x", true},
		{"/h/data", "/h/database", false},
		{"/h/db.sqlite*", "/h/db.sqlite-wal", true},
		{"*.sock", "/h/a.sock", true},
	} {
		assert.Equal(t, tc.want, fleetbackup.NewFilter([]string{tc.pattern}).Excluded(tc.file), "%s on %s", tc.pattern, tc.file)
	}
}

func TestARepositoryInsideTheBackupIsLeftOut(t *testing.T) {
	home := newHome(t)
	repo := filepath.Join(home, ".tclaude", "backups")
	write(t, home, ".tclaude/backups/config", "repo")
	plan, err := fleetbackup.BuildPlan(settings(config.BackupConfig{Repository: repo}))
	require.NoError(t, err)
	assert.True(t, fleetbackup.NewFilter(plan.Excludes).Excluded(filepath.Join(repo, "config")))
}

func TestRunRecordsFailuresAndRecovers(t *testing.T) {
	newHome(t)
	store := &fleetbackuptest.Store{Err: errors.New("disk gone")}
	cfg := settings(config.BackupConfig{})
	for i := 1; i <= 3; i++ {
		_, err := fleetbackup.Run(context.Background(), cfg, store)
		require.Error(t, err)
		state, err := fleetbackup.LoadState(fleetbackup.Encrypted)
		require.NoError(t, err)
		assert.Equal(t, i, state.Failures)
		assert.Equal(t, i == 3, fleetbackup.Overdue(cfg.EveryDuration(), state, time.Now()) != "")
	}
	store.Err = nil
	_, err := fleetbackup.Run(context.Background(), cfg, store)
	require.NoError(t, err)
	state, err := fleetbackup.LoadState(fleetbackup.Encrypted)
	require.NoError(t, err)
	assert.Zero(t, state.Failures)
	assert.Equal(t, 1, store.Prunes)
	assert.Empty(t, fleetbackup.Overdue(cfg.EveryDuration(), state, time.Now()))
	assert.Contains(t, fleetbackup.Overdue(cfg.EveryDuration(), state, time.Now().Add(25*time.Hour)), "last good backup")
}

func TestRunHidesAPasswordThatCutsTheAddress(t *testing.T) {
	newHome(t)
	cfg := settings(config.BackupConfig{Repository: "rest:https://me:hun/ter2@h/x"})
	_, err := fleetbackup.Run(t.Context(), cfg, &fleetbackuptest.Store{Err: errors.New(`invalid port ":hun" after host`)})
	require.Error(t, err)
	state, err := fleetbackup.LoadState(fleetbackup.Encrypted)
	require.NoError(t, err)
	assert.Equal(t, `invalid port ":…" after host`, state.LastError)
}

func TestARecordIsAboutOneRepository(t *testing.T) {
	newHome(t)
	run := func(repository string, fail error) {
		_, err := fleetbackup.Run(t.Context(), settings(config.BackupConfig{Repository: repository}), &fleetbackuptest.Store{Err: fail})
		require.Equal(t, fail != nil, err != nil)
	}
	load := func(repository string) fleetbackup.State {
		s, err := fleetbackup.LoadStateFor(fleetbackup.Encrypted, repository)
		require.NoError(t, err)
		return s
	}
	require.NoError(t, config.Save(&config.Config{Backup: &config.BackupConfig{Repository: "/old"}}))
	run("/old", nil)
	assert.False(t, load("/old").LastSuccess.IsZero())
	assert.True(t, load("/new").LastSuccess.IsZero(), "nothing has gone to the new address")

	require.NoError(t, config.Save(&config.Config{Backup: &config.BackupConfig{Repository: "/new"}}))
	run("/new", errors.New("disk gone"))
	assert.Equal(t, 1, load("/new").Failures)
	assert.True(t, load("/new").LastSuccess.IsZero())
	any, err := fleetbackup.LoadStateFor(fleetbackup.Encrypted, "")
	require.NoError(t, err)
	assert.Equal(t, 1, any.Failures, "with no address set, a backup by hand still shows")
	run("/by-hand", nil)
	assert.Equal(t, 1, load("/new").Failures, "a backup by hand to another place changes nothing")
}

func TestResticSaysWhatIsWrong(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic is not installed")
	}
	newHome(t)
	t.Setenv("RESTIC_CACHE_DIR", t.TempDir())
	t.Setenv("RESTIC_PASSWORD", "made-up")
	cfg := settings(config.BackupConfig{Repository: filepath.Join(t.TempDir(), "repo"), Keep: &config.BackupKeepConfig{Hourly: 1}})
	store, err := fleetbackup.OpenRestic(cfg)
	require.NoError(t, err)
	_, err = store.Snapshots(context.Background(), fleetbackup.Tag)
	require.ErrorIs(t, err, fleetbackup.ErrNoRepository)
	_, err = fleetbackup.Run(context.Background(), cfg, store)
	require.NoError(t, err)
	_, err = fleetbackup.Run(context.Background(), cfg, store)
	require.NoError(t, err)
	snaps, err := store.Snapshots(context.Background(), fleetbackup.Tag)
	require.NoError(t, err)
	assert.Len(t, snaps, 1, "one an hour is kept")
	out, err := store.Check(context.Background(), "100%")
	require.NoError(t, err)
	assert.Contains(t, out, "no errors were found")

	t.Setenv("RESTIC_PASSWORD", "wrong")
	store, err = fleetbackup.OpenRestic(cfg)
	require.NoError(t, err)
	_, err = store.Snapshots(context.Background(), fleetbackup.Tag)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "wrong password"), err.Error())
}

// A login must not come in through a link out of a harness's folder.
func TestPlanLeavesLoginsOutOfLinkedFolders(t *testing.T) {
	home := newHome(t)
	write(t, home, "dotfiles/commands/ok.md", "x")
	write(t, home, "dotfiles/commands/deep/.credentials.json", planted)
	require.NoError(t, os.RemoveAll(filepath.Join(home, ".claude/commands")))
	require.NoError(t, os.Symlink(filepath.Join(home, "dotfiles/commands"), filepath.Join(home, ".claude/commands")))
	plan, err := fleetbackup.BuildPlan(settings(config.BackupConfig{}))
	require.NoError(t, err)
	filter := fleetbackup.NewFilter(plan.Excludes)
	assert.True(t, filter.Excluded(filepath.Join(home, "dotfiles/commands/deep/.credentials.json")))
	assert.False(t, filter.Excluded(filepath.Join(home, "dotfiles/commands/ok.md")))
}

// Two folders of one harness, the second outside the home folder: both are in,
// and a restore has a place for each, databases included.
func TestPlanKeepsBothFoldersOfAHarness(t *testing.T) {
	home := newFleet(t, "/w")
	other := testutil.CanonicalTempDir(t)
	write(t, home, ".codex/sessions/a.jsonl", "a")
	write(t, other, "sessions/b.jsonl", "b")
	write(t, other, "AGENTS.md", "b")
	// Links to one folder of another harness, on both sides.
	write(t, home, ".claude/skills/s/SKILL.md", "s")
	require.NoError(t, os.RemoveAll(filepath.Join(home, ".codex/skills")))
	require.NoError(t, os.Symlink(filepath.Join(home, ".claude/skills"), filepath.Join(home, ".codex/skills")))
	require.NoError(t, os.Symlink(filepath.Join(home, ".claude/skills"), filepath.Join(other, "skills")))
	openLive(t, home, ".codex/state_9.sqlite")
	openLive(t, other, "state_9.sqlite")
	t.Setenv("CODEX_HOME", other)
	store := &fleetbackuptest.Store{AllowOutside: true}
	state, err := fleetbackup.Run(t.Context(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	assert.Contains(t, strings.Join(state.Warnings, "\n"), ".codex-configured")

	target := testutil.CanonicalTempDir(t)
	_, err = fleetbackup.Restore(t.Context(), store, fleetbackup.RestoreOptions{Home: target})
	require.NoError(t, err)
	restored := filesUnder(t, target)
	for _, file := range []string{".codex/sessions/a.jsonl", ".codex/state_9.sqlite", ".codex-configured/sessions/b.jsonl", ".codex-configured/state_9.sqlite", ".codex-configured/AGENTS.md"} {
		assert.Contains(t, restored, file)
	}
	for _, dir := range []string{".codex", ".codex-configured"} {
		assert.FileExists(t, filepath.Join(target, dir, "skills/s/SKILL.md"))
	}
}

// One folder by two names is one folder.
func TestPlanTakesALinkedHarnessFolderOnce(t *testing.T) {
	home := newFleet(t, "/w")
	other := filepath.Join(testutil.CanonicalTempDir(t), "codex")
	openLive(t, other, "state_9.sqlite")
	require.NoError(t, os.RemoveAll(filepath.Join(home, ".codex")))
	require.NoError(t, os.Symlink(other, filepath.Join(home, ".codex")))
	t.Setenv("CODEX_HOME", other)
	store := &fleetbackuptest.Store{AllowOutside: true}
	state, err := fleetbackup.Run(t.Context(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	assert.NotContains(t, strings.Join(state.Warnings, "\n"), "codex")
	target := testutil.CanonicalTempDir(t)
	_, err = fleetbackup.Restore(t.Context(), store, fleetbackup.RestoreOptions{Home: target})
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(target, ".codex/state_9.sqlite"))
}

func TestPreviewDoesNotMakeTheHomeFolder(t *testing.T) {
	newFleet(t, "/w")
	store := &fleetbackuptest.Store{AllowOutside: true}
	_, err := fleetbackup.Run(t.Context(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	target := filepath.Join(testutil.CanonicalTempDir(t), "new")
	_, err = fleetbackup.Restore(t.Context(), store, fleetbackup.RestoreOptions{Home: target, Preview: true})
	require.NoError(t, err)
	assert.NoDirExists(t, target)
}

// The operator is told while a pass still runs; its result must not undo that.
func TestAFailureKeepsThatTheOperatorWasTold(t *testing.T) {
	newHome(t)
	store := &fleetbackuptest.Store{AllowOutside: true, EditManifest: func(*fleetbackup.Manifest) {
		require.NoError(t, fleetbackup.MarkNotified(fleetbackup.Encrypted))
	}}
	_, err := fleetbackup.Run(t.Context(), settings(config.BackupConfig{}), failAfterBackup{store})
	require.Error(t, err)
	state, err := fleetbackup.LoadState(fleetbackup.Encrypted)
	require.NoError(t, err)
	assert.Equal(t, 1, state.Failures)
	assert.True(t, state.Notified)
}

type failAfterBackup struct{ *fleetbackuptest.Store }

func (s failAfterBackup) Backup(ctx context.Context, req fleetbackup.BackupRequest) (fleetbackup.BackupResult, error) {
	_, err := s.Store.Backup(ctx, req)
	return fleetbackup.BackupResult{}, errors.Join(err, errors.New("lost the disk"))
}

func TestAnUnreadableRecordIsNone(t *testing.T) {
	home := newHome(t)
	write(t, home, ".tclaude/data/backup/state.json", `{"last_success":"2026-12-25T07:00:00Z","files":"bad"}`)
	state, err := fleetbackup.LoadState(fleetbackup.Encrypted)
	require.Error(t, err)
	assert.True(t, state.LastSuccess.IsZero())
}

// pi's own session folder named outright, with a link at either level.
func TestRestoreOfALinkedFolderInsideAnother(t *testing.T) {
	for _, linked := range []string{".pi/agent", ".pi/agent/sessions"} {
		t.Run(linked, func(t *testing.T) {
			home := newFleet(t, "/w")
			write(t, home, ".pi/agent/sessions/p/a.jsonl", "{}")
			write(t, home, ".pi/agent/settings.json", "{}")
			other := filepath.Join(testutil.CanonicalTempDir(t), "elsewhere")
			require.NoError(t, os.Rename(filepath.Join(home, linked), other))
			require.NoError(t, os.Symlink(other, filepath.Join(home, linked)))
			t.Setenv("PI_CODING_AGENT_SESSION_DIR", filepath.Join(home, ".pi/agent/sessions"))
			store := &fleetbackuptest.Store{AllowOutside: true}
			_, err := fleetbackup.Run(t.Context(), settings(config.BackupConfig{}), store)
			require.NoError(t, err)
			target := testutil.CanonicalTempDir(t)
			_, err = fleetbackup.Restore(t.Context(), store, fleetbackup.RestoreOptions{Home: target})
			require.NoError(t, err)
			restored := filesUnder(t, target)
			assert.Contains(t, restored, ".pi/agent/sessions/p/a.jsonl")
			assert.Contains(t, restored, ".pi/agent/settings.json")
		})
	}
}

// Vibe's API key file stays out when VIBE_HOME sits inside a folder that is
// backed up whole, while a .env of anything else stays in.
func TestPlanLeavesVibeKeyOutUnderABackedUpFolder(t *testing.T) {
	home := newHome(t)
	write(t, home, ".tclaude/vibe/.env", planted)
	write(t, home, ".tclaude/vibe/config.toml", "x")
	write(t, home, "work/.env", "keep")
	t.Setenv("VIBE_HOME", filepath.Join(home, ".tclaude/vibe"))
	plan, err := fleetbackup.BuildPlan(settings(config.BackupConfig{ExtraFolders: []string{"~/work"}}))
	require.NoError(t, err)
	filter := fleetbackup.NewFilter(plan.Excludes)
	assert.True(t, filter.Excluded(filepath.Join(home, ".tclaude/vibe/.env")))
	assert.False(t, filter.Excluded(filepath.Join(home, ".tclaude/vibe/config.toml")))
	assert.False(t, filter.Excluded(filepath.Join(home, "work/.env")))
}
