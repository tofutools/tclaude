package agentd_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// newBackupFlow is a flow whose backups see only its own made-up home.
func newBackupFlow(t *testing.T, store *fleetbackuptest.Store) *testharness.Flow {
	t.Helper()
	f := newFlow(t)
	fleetbackuptest.IsolateHarnessDirs(t)
	t.Cleanup(agentd.SetFleetBackupStoreForTest(store))
	return f
}

func enableBackup(t *testing.T, enabled bool) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Backup = &config.BackupConfig{Enabled: enabled, Repository: "/made-up/repo", PasswordFile: "/made-up/pw"}
	require.NoError(t, config.Save(cfg))
}

func backupNotices(t *testing.T) int {
	t.Helper()
	msgs, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, db.MaxHumanMessagesPage)
	require.NoError(t, err)
	n := 0
	for _, m := range msgs {
		if m.FromTitle == "Backup" {
			n++
		}
	}
	return n
}

// Scenario: backups are off until the operator turns them on, and then run
// at the configured time.
func TestFleetBackup_RunsOnlyWhenEnabledAndDue(t *testing.T) {
	store := &fleetbackuptest.Store{}
	f := newBackupFlow(t, store)
	f.HaveConvWithTitle("bkup-1111-2222-3333-444444444444", "worker")
	count := func() int {
		snaps, err := store.Snapshots(t.Context(), fleetbackup.Tag)
		require.NoError(t, err)
		return len(snaps)
	}

	agentd.RunFleetBackupTickForTest(time.Now())
	assert.Zero(t, count(), "off by default")
	enableBackup(t, false)
	agentd.RunFleetBackupTickForTest(time.Now())
	assert.Zero(t, count(), "configured but not enabled")

	enableBackup(t, true)
	agentd.RunFleetBackupTickForTest(time.Now())
	require.Equal(t, 1, count())
	agentd.RunFleetBackupTickForTest(time.Now().Add(30 * time.Minute))
	assert.Equal(t, 1, count(), "not due yet")
	agentd.RunFleetBackupTickForTest(time.Now().Add(61 * time.Minute))
	assert.Equal(t, 2, count())
	assert.Zero(t, backupNotices(t))
}

// Scenario: the repository is gone. The operator hears about it once, and
// again only if it breaks anew after a good backup.
func TestFleetBackup_TellsTheOperatorOnce(t *testing.T) {
	store := &fleetbackuptest.Store{Err: errors.New("disk gone")}
	newBackupFlow(t, store)
	enableBackup(t, true)

	fail := func(times int) {
		for range times {
			// Past the wait after a failure, whatever the last attempt was.
			agentd.RunFleetBackupTickForTest(time.Now().Add(11 * time.Minute))
		}
	}
	fail(2)
	assert.Zero(t, backupNotices(t))
	fail(3)
	assert.Equal(t, 1, backupNotices(t))

	store.Err = nil
	fail(1)
	state, err := fleetbackup.LoadState(fleetbackup.Encrypted)
	require.NoError(t, err)
	assert.Zero(t, state.Failures)
	store.Err = errors.New("disk gone")
	agentd.RunFleetBackupTickForTest(time.Now().Add(2 * time.Hour))
	fail(3)
	assert.Equal(t, 2, backupNotices(t))
}

// hangingStore is a repository on a network share that no longer answers.
type hangingStore struct {
	*fleetbackuptest.Store
	started chan struct{}
}

func (s hangingStore) Init(ctx context.Context) error {
	s.started <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

// Scenario: a backup hangs. The operator still hears that the last good one
// is old, and no second backup piles up behind it.
func TestFleetBackup_AHangingBackupIsReported(t *testing.T) {
	store := &fleetbackuptest.Store{}
	newBackupFlow(t, store)
	enableBackup(t, true)
	agentd.RunFleetBackupTickForTest(time.Now())
	hanging := hangingStore{Store: store, started: make(chan struct{}, 10)}
	t.Cleanup(agentd.SetFleetBackupStoreForTest(hanging))

	ctx, cancel := context.WithCancel(t.Context())
	ticks, done := make(chan time.Time), make(chan struct{})
	go func() {
		defer close(done)
		agentd.FleetBackupLoopForTest(ctx, ticks)
	}()
	ticks <- time.Now().Add(2 * time.Hour)
	select {
	case <-hanging.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the backup did not start")
	}
	assert.Zero(t, backupNotices(t))
	ticks <- time.Now().Add(25 * time.Hour)
	ticks <- time.Now().Add(26 * time.Hour) // Taken only after the tick before it was handled.
	assert.Equal(t, 1, backupNotices(t))
	assert.Empty(t, hanging.started)
	cancel()
	<-done
}

// Scenario: the operator switches the readable copy off while the full backup
// before it runs. It is not made with the old settings.
func TestFleetBackup_SettingsAreReadForEachForm(t *testing.T) {
	store := &fleetbackuptest.Store{}
	newBackupFlow(t, store).HaveGroup("each")
	enableBackup(t, true)
	set := func(on bool) {
		cfg, err := config.Load()
		require.NoError(t, err)
		cfg.Backup.Git = &config.BackupGitConfig{Enabled: on, Repository: "/made-up/git"}
		require.NoError(t, config.Save(cfg))
	}
	set(true)
	store.EditManifest = func(*fleetbackup.Manifest) { set(false) }
	agentd.RunFleetBackupTickForTest(time.Now())
	full, err := fleetbackup.LoadState(fleetbackup.Encrypted)
	require.NoError(t, err)
	assert.False(t, full.LastSuccess.IsZero())
	git, err := fleetbackup.LoadState(fleetbackup.GitForm)
	require.NoError(t, err)
	assert.True(t, git.LastAttempt.IsZero())
}
