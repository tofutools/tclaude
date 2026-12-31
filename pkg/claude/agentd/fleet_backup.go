package agentd

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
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
	machineBackups.Lock()
	machineBackups.ctx = ctx
	machineBackups.receipt = nil
	machineBackups.Unlock()
	for {
		select {
		case <-ctx.Done():
			machineBackups.Lock()
			machineBackups.ctx = nil
			done := machineBackups.done
			machineBackups.Unlock()
			if done != nil {
				<-done
			}
			return
		case now := <-ticks:
			tellAboutFleetBackup(now)
			machineBackups.Lock()
			if machineBackups.done == nil {
				machineBackups.done = make(chan struct{})
				go func() {
					defer machineBackups.finish()
					runDueFleetBackup(ctx, now)
				}()
			}
			machineBackups.Unlock()
		}
	}
}

// RunFleetBackupTickForTest runs one tick of the schedule.
func RunFleetBackupTickForTest(now time.Time) {
	runDueFleetBackup(context.Background(), now)
	tellAboutFleetBackup(now)
}

// DashboardBackupStateForTest is the state the dashboard shows at a time.
func DashboardBackupStateForTest(cfg *config.Config, now time.Time) string {
	return dashboardBackupStatus(cfg, nil, now).State
}

// SetFleetBackupStoreForTest replaces the repository.
func SetFleetBackupStoreForTest(store fleetbackup.Store) (restore func()) {
	noteFleetBackup(fleetbackup.Encrypted, false, "", time.Time{})
	noteFleetBackup(fleetbackup.GitForm, false, "", time.Time{})
	old := openFleetBackupStore
	openFleetBackupStore = func(config.BackupConfig) (fleetbackup.Store, error) { return store, nil }
	return func() { openFleetBackupStore = old }
}

// fleetBackupJob is one form of backup, as configured.
type fleetBackupJob struct {
	address string
	kind    fleetbackup.Kind
	name    string
	every   time.Duration
	run     func(context.Context) (fleetbackup.State, error)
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
	return configuredBackupJobs(cfg, false)
}

// The schedule switch only controls automatic encrypted backups. A
// readable copy can push, so it always needs an explicit opt-in.
func canRunEncrypted(b config.BackupConfig) bool {
	return b.Repository != "" && (b.PasswordFile != "" || b.PasswordCommand != "")
}

func configuredBackupJobs(cfg *config.Config, manual bool) []fleetBackupJob {
	var jobs []fleetBackupJob
	b := cfg.BackupSettings()
	if b.Enabled || (manual && canRunEncrypted(b)) {
		jobs = append(jobs, fleetBackupJob{kind: fleetbackup.Encrypted, address: b.Repository, name: "backup", every: b.EveryDuration(),
			run: func(ctx context.Context) (fleetbackup.State, error) { return runFleetBackup(ctx, b) }})
	}
	if g := b.GitSettings(); g.Enabled {
		jobs = append(jobs, fleetBackupJob{kind: fleetbackup.GitForm, address: g.Repository, name: "readable Git copy", every: g.EveryDuration(),
			run: func(ctx context.Context) (fleetbackup.State, error) {
				state, err := fleetbackup.RunGit(ctx, g)
				logFleetBackup("git", state, err)
				return state, err
			}})
	}
	return jobs
}

// fleetBackupSince is when this daemon first saw each form switched on, for the
// address it has now.
var fleetBackupSince = struct {
	sync.Mutex
	at map[fleetbackup.Kind]fleetBackupOn
}{at: map[fleetbackup.Kind]fleetBackupOn{}}

type fleetBackupOn struct {
	address string
	since   time.Time
}

// noteFleetBackup records that a form is on or off, and returns since when it
// has been on.
func noteFleetBackup(kind fleetbackup.Kind, on bool, address string, now time.Time) time.Time {
	fleetBackupSince.Lock()
	defer fleetBackupSince.Unlock()
	if !on {
		delete(fleetBackupSince.at, kind)
		return time.Time{}
	}
	if was, ok := fleetBackupSince.at[kind]; !ok || was.address != address {
		fleetBackupSince.at[kind] = fleetBackupOn{address: address, since: now}
	}
	return fleetBackupSince.at[kind].since
}

func runDueFleetBackup(ctx context.Context, now time.Time) {
	for _, kind := range []fleetbackup.Kind{fleetbackup.Encrypted, fleetbackup.GitForm} {
		// Read again for each: the first can take hours, and the operator may
		// have changed the other meanwhile.
		jobs := fleetBackupJobs()
		i := slices.IndexFunc(jobs, func(j fleetBackupJob) bool { return j.kind == kind })
		if i < 0 {
			continue
		}
		job := jobs[i]
		state, err := fleetbackup.LoadStateFor(job.kind, job.address)
		if err != nil {
			slog.Warn("backup: cannot read the last result", "error", err)
		}
		wait := job.every
		if state.Failures > 0 || state.LastSuccess.IsZero() { // Or the first one was interrupted.
			wait = min(wait, fleetBackupRetry)
		}
		if now.Sub(state.LastAttempt) >= wait {
			limited, cancel := context.WithTimeout(ctx, fleetBackupLimit)
			_, _ = job.run(fleetbackup.Scheduled(limited)) // Each form logs and records its own result.
			cancel()
		}
	}
}

// tellAboutFleetBackup tells the operator once when backups fail or stay out.
func tellAboutFleetBackup(now time.Time) {
	jobs := fleetBackupJobs()
	for _, kind := range []fleetbackup.Kind{fleetbackup.Encrypted, fleetbackup.GitForm} {
		i := slices.IndexFunc(jobs, func(j fleetBackupJob) bool { return j.kind == kind })
		if i < 0 {
			noteFleetBackup(kind, false, "", now)
		} else {
			noteFleetBackup(kind, true, jobs[i].address, now)
		}
	}
	for _, job := range jobs {
		state, err := fleetbackup.LoadStateFor(job.kind, job.address)
		if err != nil || state.Notified {
			continue
		}
		problem := fleetbackup.Overdue(job.every, state, now)
		if problem == "" {
			continue
		}
		if _, err := db.InsertHumanMessage(&db.HumanMessage{
			FromTitle: "Backup", Subject: "The " + job.name + " needs attention",
			Body: problem + "\n\nConfig › Backups and `tclaude backup status` say why. You are told once; the next good one clears this.",
		}); err != nil {
			slog.Warn("backup: could not tell the operator", "error", err)
			continue
		}
		if err := fleetbackup.MarkNotified(job.kind); err != nil {
			slog.Warn("backup: could not record that the operator was told", "error", err)
		}
	}
}

func runFleetBackup(ctx context.Context, b config.BackupConfig) (fleetbackup.State, error) {
	store, err := openFleetBackupStore(b)
	if err != nil {
		store = fleetbackup.Unavailable(err)
	}
	state, err := fleetbackup.Run(ctx, b, store)
	logFleetBackup("restic", state, err)
	return state, err
}

func logFleetBackup(kind string, state fleetbackup.State, err error) {
	switch {
	case errors.Is(err, fleetbackup.ErrRunning):
		// By hand, or by another process: its result is recorded as usual.
	case err != nil:
		// Without the error: it can name the repository, and a peer may read
		// this log.
		slog.Warn("backup failed; `tclaude backup status` says why", "kind", kind, "failures", state.Failures)
	default:
		slog.Info("backup done", "kind", kind, "snapshot", state.Snapshot, "files", state.Files,
			"added_bytes", state.Added, "seconds", state.Seconds, "warnings", len(state.Warnings))
	}
}
