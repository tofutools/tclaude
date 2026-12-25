package agentd

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
)

const (
	fleetBackupTick = time.Minute
	// fleetBackupRetry bounds the wait after a failed backup.
	fleetBackupRetry = 10 * time.Minute
	// fleetBackupLimit ends a backup that hangs, on a dead network share say.
	fleetBackupLimit = 6 * time.Hour
)

// openFleetBackupStore is replaced in tests.
var openFleetBackupStore = func(b config.BackupConfig) (fleetbackup.Store, error) { return fleetbackup.OpenRestic(b) }

// startFleetBackup runs the opt-in backup of this machine's agents and groups
// (docs/backup.md). The config is read on each tick, so turning it on or off
// takes effect without a restart.
func startFleetBackup(stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-stop
		cancel()
	}()
	go func() {
		t := time.NewTicker(fleetBackupTick)
		defer t.Stop()
		// A backup that hangs must not keep the operator from hearing of it.
		running := make(chan struct{}, 1)
		for {
			select {
			case <-stop:
				return
			case now := <-t.C:
				tellAboutFleetBackup(now)
				select {
				case running <- struct{}{}:
					go func() {
						defer func() { <-running }()
						runDueFleetBackup(ctx, now)
					}()
				default:
				}
			}
		}
	}()
}

// RunFleetBackupTickForTest runs one tick of the schedule.
func RunFleetBackupTickForTest(now time.Time) {
	runDueFleetBackup(context.Background(), now)
	tellAboutFleetBackup(now)
}

// SetFleetBackupStoreForTest replaces the repository.
func SetFleetBackupStoreForTest(store fleetbackup.Store) (restore func()) {
	old := openFleetBackupStore
	openFleetBackupStore = func(config.BackupConfig) (fleetbackup.Store, error) { return store, nil }
	return func() { openFleetBackupStore = old }
}

// fleetBackupSettings are the settings of a schedule that is on.
func fleetBackupSettings() (config.BackupConfig, bool) {
	if restorehold.Held() {
		return config.BackupConfig{}, false
	}
	cfg, err := config.Load()
	if err != nil {
		return config.BackupConfig{}, false // Not a guess about where the operator's data goes.
	}
	b := cfg.BackupSettings()
	return b, b.Enabled
}

func runDueFleetBackup(ctx context.Context, now time.Time) {
	b, on := fleetBackupSettings()
	if !on {
		return
	}
	state, err := fleetbackup.LoadState()
	if err != nil {
		slog.Warn("backup: cannot read the last result", "error", err)
	}
	wait := b.EveryDuration()
	if state.Failures > 0 {
		wait = min(wait, fleetBackupRetry)
	}
	if now.Sub(state.LastAttempt) >= wait {
		ctx, cancel := context.WithTimeout(ctx, fleetBackupLimit)
		defer cancel()
		runFleetBackup(ctx, b)
	}
}

// tellAboutFleetBackup tells the operator once when backups fail or stay out.
func tellAboutFleetBackup(now time.Time) {
	b, on := fleetBackupSettings()
	if !on {
		return
	}
	state, err := fleetbackup.LoadState()
	if err != nil || state.Notified {
		return
	}
	problem := fleetbackup.Overdue(b, state, now)
	if problem == "" {
		return
	}
	if _, err := db.InsertHumanMessage(&db.HumanMessage{
		FromTitle: "Backup", Subject: "Backups need attention",
		Body: problem + "\n\nRun `tclaude backup status` for details. You are told once; the next good backup clears this.",
	}); err != nil {
		slog.Warn("backup: could not tell the operator", "error", err)
		return
	}
	if err := fleetbackup.MarkNotified(); err != nil {
		slog.Warn("backup: could not record that the operator was told", "error", err)
	}
}

func runFleetBackup(ctx context.Context, b config.BackupConfig) {
	store, err := openFleetBackupStore(b)
	if err != nil {
		store = fleetbackup.Unavailable(err)
	}
	state, err := fleetbackup.Run(ctx, b, store)
	switch {
	case errors.Is(err, fleetbackup.ErrRunning):
		// By hand, or by another process: its result is recorded as usual.
	case err != nil:
		slog.Warn("backup failed", "failures", state.Failures, "error", err)
	default:
		slog.Info("backup done", "snapshot", state.Snapshot, "files", state.Files,
			"added_bytes", state.Added, "seconds", state.Seconds, "warnings", len(state.Warnings))
	}
}
