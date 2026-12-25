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
		fleetBackupLoop(ctx, t.C)
	}()
}

// fleetBackupLoop runs what is due at each tick. A backup that hangs must not
// keep the operator from hearing of it, so it runs on the side, one at a time.
func fleetBackupLoop(ctx context.Context, ticks <-chan time.Time) {
	running := make(chan struct{}, 1)
	for {
		select {
		case <-ctx.Done():
			running <- struct{}{} // The pass that is running stops, and records it.
			return
		case now := <-ticks:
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

// fleetBackupJob is one form of backup, as configured.
type fleetBackupJob struct {
	kind  fleetbackup.Kind
	name  string
	every time.Duration
	run   func(context.Context)
}

// fleetBackupJobs are the backups that are switched on.
func fleetBackupJobs() []fleetBackupJob {
	if restorehold.Held() {
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return nil // Not a guess about where the operator's data goes.
	}
	var jobs []fleetBackupJob
	b := cfg.BackupSettings()
	if b.Enabled {
		jobs = append(jobs, fleetBackupJob{kind: fleetbackup.Encrypted, name: "backup", every: b.EveryDuration(),
			run: func(ctx context.Context) { runFleetBackup(ctx, b) }})
	}
	if g := b.GitSettings(); g.Enabled {
		jobs = append(jobs, fleetBackupJob{kind: fleetbackup.GitForm, name: "readable Git copy", every: g.EveryDuration(),
			run: func(ctx context.Context) {
				state, err := fleetbackup.RunGit(ctx, g)
				logFleetBackup("git", state, err)
			}})
	}
	return jobs
}

func runDueFleetBackup(ctx context.Context, now time.Time) {
	for _, job := range fleetBackupJobs() {
		state, err := fleetbackup.LoadState(job.kind)
		if err != nil {
			slog.Warn("backup: cannot read the last result", "error", err)
		}
		wait := job.every
		if state.Failures > 0 {
			wait = min(wait, fleetBackupRetry)
		}
		if now.Sub(state.LastAttempt) >= wait {
			limited, cancel := context.WithTimeout(ctx, fleetBackupLimit)
			job.run(limited)
			cancel()
		}
	}
}

// tellAboutFleetBackup tells the operator once when backups fail or stay out.
func tellAboutFleetBackup(now time.Time) {
	for _, job := range fleetBackupJobs() {
		state, err := fleetbackup.LoadState(job.kind)
		if err != nil || state.Notified {
			continue
		}
		problem := fleetbackup.Overdue(job.every, state, now)
		if problem == "" {
			continue
		}
		if _, err := db.InsertHumanMessage(&db.HumanMessage{
			FromTitle: "Backup", Subject: "The " + job.name + " needs attention",
			Body: problem + "\n\nConfig › Installation › Backups and `tclaude backup status` say why. You are told once; the next good one clears this.",
		}); err != nil {
			slog.Warn("backup: could not tell the operator", "error", err)
			continue
		}
		if err := fleetbackup.MarkNotified(job.kind); err != nil {
			slog.Warn("backup: could not record that the operator was told", "error", err)
		}
	}
}

func runFleetBackup(ctx context.Context, b config.BackupConfig) {
	store, err := openFleetBackupStore(b)
	if err != nil {
		store = fleetbackup.Unavailable(err)
	}
	state, err := fleetbackup.Run(ctx, b, store)
	logFleetBackup("restic", state, err)
}

func logFleetBackup(kind string, state fleetbackup.State, err error) {
	switch {
	case errors.Is(err, fleetbackup.ErrRunning):
		// By hand, or by another process: its result is recorded as usual.
	case err != nil:
		slog.Warn("backup failed", "kind", kind, "failures", state.Failures, "error", err)
	default:
		slog.Info("backup done", "kind", kind, "snapshot", state.Snapshot, "files", state.Files,
			"added_bytes", state.Added, "seconds", state.Seconds, "warnings", len(state.Warnings))
	}
}
