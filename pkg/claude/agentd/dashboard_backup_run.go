package agentd

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
)

// A manual pass belongs to the scheduler, not the browser connection. Its
// small in-memory receipt survives navigation and is omitted from peer views.
type backupReceipt struct {
	Started   time.Time   `json:"started"`
	Running   bool        `json:"running"`
	Encrypted *backupStep `json:"encrypted,omitempty"`
	Git       *backupStep `json:"git,omitempty"`
}

type backupStep struct {
	fleetbackup.Progress
	Error    string  `json:"error,omitempty"`
	Warnings int     `json:"warnings,omitempty"`
	Added    *int64  `json:"added,omitempty"`
	Seconds  float64 `json:"seconds,omitempty"`
}

// The minute tick and the button share one slot. The file lock in
// fleetbackup.record still excludes a CLI pass or a second daemon.
type backupRunner struct {
	sync.Mutex
	ctx     context.Context
	done    chan struct{}
	receipt *backupReceipt
}

var machineBackups backupRunner

func (b *backupRunner) status() *backupReceipt {
	b.Lock()
	defer b.Unlock()
	if b.receipt == nil {
		return nil
	}
	copy := *b.receipt
	return &copy // Published steps are immutable.
}

func (b *backupRunner) finish() {
	b.Lock()
	defer b.Unlock()
	close(b.done)
	b.done = nil
	if b.receipt != nil {
		b.receipt.Running = false
	}
}

func handleBackupNow(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if restorehold.Held() {
		writeError(w, http.StatusConflict, "held", "Backups are on hold after a restore.")
		return
	}
	cfg, err := config.Load()
	if err != nil {
		writeError(w, http.StatusConflict, "config", "Cannot read the saved backup settings.")
		return
	}
	jobs := configuredBackupJobs(cfg, true)
	if len(jobs) == 0 {
		writeError(w, http.StatusConflict, "off", "Save a repository and password source or enable the readable Git copy first.")
		return
	}
	runner := &machineBackups
	runner.Lock()
	if runner.ctx == nil || runner.ctx.Err() != nil {
		runner.Unlock()
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The backup service is unavailable.")
		return
	}
	if runner.done != nil {
		runner.Unlock()
		writeError(w, http.StatusConflict, "busy", "A backup is already running.")
		return
	}
	runner.done = make(chan struct{})
	receipt := &backupReceipt{Started: time.Now(), Running: true}
	for _, job := range jobs {
		receipt.set(job.kind, &backupStep{Progress: fleetbackup.Progress{Phase: "waiting"}})
	}
	runner.receipt = receipt
	// A slow browser must not hold up the scheduler or the snapshot poll.
	accepted := *receipt
	go runner.run(runner.ctx, jobs)
	runner.Unlock()
	writeJSON(w, http.StatusAccepted, accepted)
}

func (r *backupReceipt) set(kind fleetbackup.Kind, step *backupStep) {
	if kind == fleetbackup.Encrypted {
		r.Encrypted = step
	} else {
		r.Git = step
	}
}

func (b *backupRunner) run(ctx context.Context, jobs []fleetBackupJob) {
	defer b.finish()
	for i, job := range jobs {
		publish := func(step backupStep) {
			b.Lock()
			defer b.Unlock()
			b.receipt.set(job.kind, &step)
		}
		step := backupStep{Progress: fleetbackup.Progress{Phase: "preparing"}}
		publish(step)
		// The encrypted pass can take hours. Respect a disabled or redirected
		// Git copy before starting it, just as a scheduled pass does.
		if i > 0 {
			current := fleetBackupJobs()
			idx := slices.IndexFunc(current, func(other fleetBackupJob) bool { return other.kind == job.kind && other.address == job.address })
			if idx < 0 {
				step.Phase = "skipped"
				publish(step)
				continue
			}
			job = current[idx]
		}
		limited, cancel := context.WithTimeout(ctx, fleetBackupLimit)
		state, err := job.run(fleetbackup.WithProgress(limited, func(p fleetbackup.Progress) {
			if p.Bytes == 0 && p.Files == 0 {
				p.Bytes, p.Files = step.Bytes, step.Files
			}
			step.Progress = p
			publish(step)
		}))
		cancel()
		if err != nil {
			step.Phase = "failed"
			step.Error = fleetbackup.HideLogins(state.LastError)
			if step.Error == "" {
				step.Error = "The backup could not be recorded. Check the daemon log."
			}
			if errors.Is(err, fleetbackup.ErrRunning) {
				step.Error = "Another backup is running."
			}
		} else {
			step.Phase = "done"
			if job.kind == fleetbackup.Encrypted {
				step.Added = &state.Added
			}
			step.Bytes, step.Files = uint64(state.Bytes), uint64(state.Files)
			step.Warnings, step.Seconds = len(state.Warnings), state.Seconds
		}
		publish(step)
	}
}

// History is fetched only while this node's Backups panel is open. It
// contains repository information, so never put it in a shared snapshot.
func handleBackupHistory(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	var before uint64
	limit := 3
	if cursor := r.URL.Query().Get("before"); cursor != "" {
		id, err := strconv.ParseUint(cursor, 10, 64)
		if err != nil || id == 0 {
			writeError(w, http.StatusBadRequest, "cursor", "Invalid history cursor.")
			return
		}
		before, limit = id, 10
	}
	rows, more, err := fleetbackup.PastRuns(before, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "history", "Could not read the backup history.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"runs": rows, "more": more})
}
