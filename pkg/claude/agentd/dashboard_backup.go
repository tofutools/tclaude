package agentd

import (
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
)

// dashboardBackup is what the dashboard shows of this machine's backups
// (docs/backup.md). It rides on the poll, so it is read from the settings and
// the record that each pass leaves; no restic or Git runs for it.
type dashboardBackup struct {
	ManualEncrypted bool           `json:"manual_encrypted,omitempty"`
	Run             *backupReceipt `json:"run,omitempty"`
	// State is "off", "ok", "warn" (the operator should look), "held" (after a
	// restore), "broken" (no settings to read, so none are taken) or, before the first good backup, "running", "waiting" (about to
	// start) or "never" (it failed, or did not start in time).
	State string `json:"state"`
	// About is the form that State is about: "encrypted" or "git".
	About     string               `json:"about,omitempty"`
	Held      *dashboardBackupHold `json:"held,omitempty"`
	Encrypted dashboardBackupForm  `json:"encrypted"`
	Git       dashboardBackupForm  `json:"git"`
}

// dashboardBackupHold says where a held machine's state came from; empty when
// its record cannot be read.
type dashboardBackupHold struct {
	Host       string    `json:"host,omitempty"`
	BackupTime time.Time `json:"backup_time,omitzero"`
}

// dashboardBackupForm is one of the two forms of backup. All but On and
// EverySeconds is left out while it is off.
type dashboardBackupForm struct {
	On           bool      `json:"on"`
	EverySeconds int64     `json:"every_seconds,omitempty"`
	LastSuccess  time.Time `json:"last_success,omitzero"`
	LastAttempt  time.Time `json:"last_attempt,omitzero"`
	Started      time.Time `json:"started,omitzero"` // While a pass runs.
	Files        int64     `json:"files,omitempty"`
	Bytes        int64     `json:"bytes,omitempty"`
	Seconds      float64   `json:"seconds,omitempty"`
	Failures     int       `json:"failures,omitempty"`
	Credentials  int       `json:"credentials,omitempty"`
	Warnings     int       `json:"warnings,omitempty"`
	// Address and Error never carry a login, and a peer gets neither.
	Address string `json:"address,omitempty"`
	Error   string `json:"error,omitempty"`
}

// fleetBackupStale is when a pass that is said to run is taken for one that
// was killed. The next pass of the daemon corrects it much sooner.
const fleetBackupStale = 24 * time.Hour

func dashboardBackupStatus(cfg *config.Config, cfgErr error, now time.Time) *dashboardBackup {
	b := cfg.BackupSettings()
	g := b.GitSettings()
	out := &dashboardBackup{State: "off", Run: machineBackups.status(), ManualEncrypted: canRunEncrypted(b)}
	var states [2]string
	out.Encrypted, states[0] = dashboardBackupFormStatus(fleetbackup.Encrypted, b.Enabled, b.Repository, b.EveryDuration(), now)
	out.Git, states[1] = dashboardBackupFormStatus(fleetbackup.GitForm, g.Enabled, g.Repository, g.EveryDuration(), now)
	if b.Enabled {
		out.Encrypted.Address = fleetbackup.HideAddressLogin(b.Repository)
	}
	if states[1] == "never" && out.Git.Failures == 0 && !out.Encrypted.Started.IsZero() {
		states[1] = "waiting" // For the full backup: one runs at a time.
	}
	// The worst one counts, and the full backup before the readable copy.
	for _, state := range []string{"never", "warn", "running", "waiting", "ok"} {
		if i := slices.Index(states[:], state); i >= 0 {
			out.State, out.About = state, [2]string{"encrypted", "git"}[i]
			break
		}
	}
	if cfgErr != nil && fleetBackupsWereTaken() {
		out.State = "broken"
	}
	if restorehold.Held() {
		out.State, out.About = "held", ""
		info, _ := restorehold.Load()
		out.Held = &dashboardBackupHold{Host: info.Host, BackupTime: info.BackupTime}
	}
	return out
}

func dashboardBackupFormStatus(kind fleetbackup.Kind, on bool, address string, every time.Duration, now time.Time) (dashboardBackupForm, string) {
	since := noteFleetBackup(kind, on, address, now)
	if !on {
		return dashboardBackupForm{}, "off"
	}
	s, _ := fleetbackup.LoadStateFor(kind, address) // An unreadable record is none: "never".
	form := dashboardBackupForm{
		On: true, EverySeconds: int64(every / time.Second),
		LastSuccess: s.LastSuccess, LastAttempt: s.LastAttempt, Files: s.Files, Bytes: s.Bytes, Seconds: s.Seconds,
		Failures: s.Failures, Error: fleetbackup.HideLogins(s.LastError),
	}
	for _, kinds := range s.Credentials {
		for _, n := range kinds {
			form.Credentials += n
		}
	}
	for _, w := range s.Warnings {
		if form.Credentials == 0 || !strings.Contains(w, "look like a credential") {
			form.Warnings++
		}
	}
	if now.Sub(s.Started) < fleetBackupStale {
		form.Started = s.Started
	}
	if s.LastAttempt.After(since) {
		since = s.LastAttempt // Stopped, with the daemon say; the next is due after every.
	}
	switch {
	case s.LastSuccess.IsZero() && s.Failures > 0:
		return form, "never"
	case s.LastSuccess.IsZero() && !form.Started.IsZero():
		return form, "running"
	case s.LastSuccess.IsZero() && now.Sub(since) <= every+2*fleetBackupTick:
		return form, "waiting"
	case s.LastSuccess.IsZero():
		return form, "never"
	case fleetbackup.Overdue(every, s, now) != "":
		return form, "warn"
	}
	return form, "ok"
}

// fleetBackupsWereTaken tells whether this machine has a record of any.
func fleetBackupsWereTaken() bool {
	for _, kind := range []fleetbackup.Kind{fleetbackup.Encrypted, fleetbackup.GitForm} {
		if s, err := fleetbackup.LoadState(kind); err != nil || !s.LastAttempt.IsZero() || !s.Started.IsZero() {
			return true
		}
	}
	return false
}

// hideForPeer leaves out where the backups go, also as an error names it.
func (b *dashboardBackup) hideForPeer() {
	b.ManualEncrypted = false
	b.Run = nil
	b.Encrypted.Address = ""
	b.Encrypted.Error, b.Git.Error = "", ""
}
