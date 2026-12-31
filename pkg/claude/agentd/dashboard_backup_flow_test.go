package agentd_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type backupStatus struct {
	Run *struct {
		Running        bool
		Encrypted, Git *struct{ Phase string }
	}
	State string
	About string
	Held  *struct{ Host string }
	Git   struct{ On bool }

	Encrypted struct {
		On       bool
		Address  string
		Error    string
		Failures int
		Files    int
	}
}

func readBackupStatus(t *testing.T) (backupStatus, string) {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Backup backupStatus }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Backup, rec.Body.String()
}

// Scenario: the dashboard follows the backups from off, over the first
// one, to three failures in a row, and never shows the login in the
// repository's address.
func TestDashboardBackup_FollowsTheRecord(t *testing.T) {
	store := &fleetbackuptest.Store{}
	f := newBackupFlow(t, store)
	f.HaveConvWithTitle("bkst-1111-2222-3333-444444444444", "worker")
	s, _ := readBackupStatus(t)
	assert.Equal(t, "off", s.State)

	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Backup = &config.BackupConfig{Enabled: true, Repository: "rest:https://me:hunter2@backup.example/x", PasswordFile: "/made-up/pw"}
	require.NoError(t, config.Save(cfg))
	s, body := readBackupStatus(t)
	assert.Equal(t, "waiting", s.State)
	assert.Equal(t, "rest:https://backup.example/x", s.Encrypted.Address)
	assert.NotContains(t, body, "hunter2")

	now := time.Now()
	var during backupStatus
	store.EditManifest = func(*fleetbackup.Manifest) { during, _ = readBackupStatus(t) }
	agentd.RunFleetBackupTickForTest(now)
	assert.Equal(t, "running", during.State)
	s, _ = readBackupStatus(t)
	assert.Equal(t, "ok", s.State)
	assert.Equal(t, "encrypted", s.About)
	assert.Positive(t, s.Encrypted.Files)

	store.Err = errors.New(`Get "https://me:hunter2@backup.example/x": refused`)
	for i := 1; i <= 3; i++ {
		agentd.RunFleetBackupTickForTest(now.Add(time.Duration(i) * 2 * time.Hour))
	}
	s, body = readBackupStatus(t)
	assert.Equal(t, "warn", s.State)
	assert.Equal(t, 3, s.Encrypted.Failures)
	assert.Contains(t, s.Encrypted.Error, `https://backup.example/x`)
	assert.False(t, s.Git.On)
	assert.NotContains(t, body, "hunter2", "nor in the message about it")

	// A peer with full trust sees how they are doing, not where they go.
	rec := httptest.NewRecorder()
	agentd.ServePeerDashboardSnapshotForTest(rec, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"backup":{"state":"warn"`)
	assert.NotContains(t, rec.Body.String(), "backup.example")
}

// Scenario: a mistake in config.json stops the backups, and that shows.
func TestDashboardBackup_BrokenSettings(t *testing.T) {
	newBackupFlow(t, &fleetbackuptest.Store{}).HaveGroup("broken")
	enableBackup(t, true)
	agentd.RunFleetBackupTickForTest(time.Now())
	require.NoError(t, os.WriteFile(common.TclaudeStatePath("config.json"), []byte("{"), 0o600))
	s, _ := readBackupStatus(t)
	assert.Equal(t, "broken", s.State)
}

// Scenario: a first backup that does not start, or that fails, is trouble.
func TestDashboardBackup_NoFirstBackup(t *testing.T) {
	store := &fleetbackuptest.Store{Err: errors.New("disk gone")}
	newBackupFlow(t, store).HaveGroup("first")
	enableBackup(t, true)
	now := time.Now()
	state := func(later time.Duration) string {
		cfg, err := config.Load()
		require.NoError(t, err)
		return agentd.DashboardBackupStateForTest(cfg, now.Add(later))
	}
	assert.Equal(t, "waiting", state(0))
	assert.Equal(t, "waiting", state(time.Hour))
	assert.Equal(t, "never", state(time.Hour+5*time.Minute))
	agentd.RunFleetBackupTickForTest(now)
	assert.Equal(t, "never", state(0))
}

// Scenario: a restored machine says that it is held, with backups off as well.
func TestDashboardBackup_HeldShowsWithBackupsOff(t *testing.T) {
	newBackupFlow(t, &fleetbackuptest.Store{}).HaveGroup("held")
	require.NoError(t, restorehold.Write(config.DataDir(), restorehold.Info{Host: "old-box", BackupTime: time.Now()}))
	s, _ := readBackupStatus(t)
	assert.Equal(t, "held", s.State)
	require.NotNil(t, s.Held)
	assert.Equal(t, "old-box", s.Held.Host)
}

// Scenario: nobody has asked for backups. Neither a fresh machine nor one
// whose settings have no backup block starts restic or git for them, shows
// anything or gets a folder, also after a save of the Config page.
func TestFleetBackup_OffUntilAsked(t *testing.T) {
	for name, settings := range map[string]string{"fresh": "", "no backup block": `{"log_level":"debug"}`} {
		t.Run(name, func(t *testing.T) {
			newFlow(t).HaveGroup("off")
			fleetbackuptest.IsolateHarnessDirs(t)
			file := common.TclaudeStatePath("config.json")
			_ = os.Remove(file)
			if settings != "" {
				require.NoError(t, os.WriteFile(file, []byte(settings), 0o600))
			}
			bin, started := t.TempDir(), filepath.Join(t.TempDir(), "started")
			for _, program := range []string{"restic", "git"} {
				require.NoError(t, os.WriteFile(filepath.Join(bin, program), []byte("#!/bin/sh\necho "+program+" >> '"+started+"'\n"), 0o755))
			}
			path := os.Getenv("PATH")
			tick := func() {
				t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
				agentd.RunFleetBackupTickForTest(time.Now())
				agentd.RunFleetBackupTickForTest(time.Now().Add(48 * time.Hour))
				t.Setenv("PATH", path)
				assert.NoFileExists(t, started)
				assert.NoDirExists(t, filepath.Join(filepath.Dir(file), "backup"))
				assert.NoDirExists(t, filepath.Join(filepath.Dir(file), "backup-stage"))
				s, _ := readBackupStatus(t)
				assert.Equal(t, "off", s.State)
				assert.False(t, s.Encrypted.On || s.Git.On)
				assert.Zero(t, backupNotices(t))
			}
			tick()
			cfg, err := config.Load()
			require.NoError(t, err)
			assert.Nil(t, cfg.Backup)
			rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodPost, "/api/config", map[string]any{"config": cfg}))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			raw, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), `"backup"`)
			tick()
		})
	}
}

// A manual pass ignores the schedule switch and due date, but never
// changes either switch or races the minute tick.
func TestDashboardBackup_RunNow(t *testing.T) {
	store := &fleetbackuptest.Store{}
	newBackupFlow(t, store).HaveGroup("manual")
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	handler := agentd.BuildDashboardHandlerForTest()
	post := func() int {
		return testharness.Serve(handler, testharness.JSONRequest(t, http.MethodPost, "/api/backups/run", map[string]any{})).Code
	}
	require.Equal(t, http.StatusConflict, post(), "missing settings")
	enableBackup(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	ticks, done := make(chan time.Time), make(chan struct{})
	go func() { defer close(done); agentd.FleetBackupLoopForTest(ctx, ticks) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return post() == http.StatusAccepted }, 5*time.Second, 10*time.Millisecond)
	var result backupStatus
	require.Eventually(t, func() bool {
		rec := testharness.Serve(handler, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
		var snapshot struct{ Backup backupStatus }
		if json.Unmarshal(rec.Body.Bytes(), &snapshot) != nil {
			return false
		}
		result = snapshot.Backup
		return result.Run != nil && !result.Run.Running
	}, 10*time.Second, 10*time.Millisecond)
	require.NotNil(t, result.Run.Encrypted)
	assert.Equal(t, "done", result.Run.Encrypted.Phase)
	assert.Nil(t, result.Run.Git)
	assert.False(t, result.Encrypted.On)
	peer := httptest.NewRecorder()
	agentd.ServePeerDashboardSnapshotForTest(peer, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
	assert.NotContains(t, peer.Body.String(), "manual_encrypted")
	var remote struct{ Backup backupStatus }
	require.NoError(t, json.Unmarshal(peer.Body.Bytes(), &remote))
	assert.Nil(t, remote.Backup.Run)
	assert.Equal(t, http.StatusAccepted, post(), "repeat without waiting for a schedule")
}

func TestDashboardBackup_OneSlot(t *testing.T) {
	store := &fleetbackuptest.Store{}
	newBackupFlow(t, store).HaveGroup("busy")
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	enableBackup(t, true)
	blocking := hangingStore{Store: store, started: make(chan struct{}, 4)}
	t.Cleanup(agentd.SetFleetBackupStoreForTest(blocking))
	ctx, cancel := context.WithCancel(t.Context())
	ticks, done := make(chan time.Time), make(chan struct{})
	go func() { defer close(done); agentd.FleetBackupLoopForTest(ctx, ticks) }()
	t.Cleanup(func() { cancel(); <-done })
	ticks <- time.Now()
	select {
	case <-blocking.started:
	case <-time.After(10 * time.Second):
		t.Fatal("scheduled backup did not start")
	}
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodPost, "/api/backups/run", nil))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Empty(t, blocking.started)
}

// A row is the result at the time. Switching repositories must not relabel
// a success, and a failure must not inherit the previous snapshot's size.
func TestDashboardBackupHistory(t *testing.T) {
	store := &fleetbackuptest.Store{}
	newBackupFlow(t, store).HaveGroup("past")
	enableBackup(t, true)
	now := time.Now()
	for i := 0; i < 4; i++ {
		agentd.RunFleetBackupTickForTest(now.Add(time.Duration(i) * 2 * time.Hour))
	}
	store.Err = errors.New("open /private/source: permission denied")
	agentd.RunFleetBackupTickForTest(now.Add(10 * time.Hour))
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Backup.Repository = "/different/repo"
	require.NoError(t, config.Save(cfg))
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	mux := agentd.BuildDashboardHandlerForTest()
	// A malformed cursor must not restart at page one and duplicate rows.
	invalid := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodGet, "/api/backups/history?before=bad", nil))
	require.Equal(t, http.StatusBadRequest, invalid.Code)
	page := func(query string) []fleetbackup.History {
		response := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodGet, "/api/backups/history"+query, nil))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		assert.NotContains(t, response.Body.String(), "/private/source")
		var result struct{ Runs []fleetbackup.History }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
		return result.Runs
	}
	rows := page("")
	require.Len(t, rows, 3)
	assert.NotEmpty(t, rows[0].Problem)
	assert.Empty(t, rows[0].Snapshot)
	assert.Equal(t, "scheduled", rows[1].Source)
	assert.Equal(t, "/made-up/repo", rows[1].Destination)
	assert.NotEmpty(t, rows[1].Snapshot)
	assert.NotZero(t, rows[1].Files)
	older := page("?before=" + strconv.FormatUint(rows[2].ID, 10))
	require.Len(t, older, 2)
	assert.Less(t, older[0].ID, rows[2].ID)
}
