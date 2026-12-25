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
	// State is "off", "ok", "warn" (the operator should look), "never" (on,
	// but no backup has worked yet) or "held" (after a restore).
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

func dashboardBackupStatus(cfg *config.Config, now time.Time) *dashboardBackup {
	b := cfg.BackupSettings()
	g := b.GitSettings()
	out := &dashboardBackup{State: "off"}
	var states [2]string
	out.Encrypted, states[0] = dashboardBackupFormStatus(fleetbackup.Encrypted, b.Enabled, b.EveryDuration(), now)
	out.Git, states[1] = dashboardBackupFormStatus(fleetbackup.GitForm, g.Enabled, g.EveryDuration(), now)
	if b.Enabled {
		out.Encrypted.Address = fleetbackup.HideLogins(b.Repository)
	}
	// The worst one counts, and the full backup before the readable copy.
	for _, state := range []string{"never", "warn", "ok"} {
		if i := slices.Index(states[:], state); i >= 0 {
			out.State, out.About = state, [2]string{"encrypted", "git"}[i]
			break
		}
	}
	if restorehold.Held() {
		out.State, out.About = "held", ""
		info, _ := restorehold.Load()
		out.Held = &dashboardBackupHold{Host: info.Host, BackupTime: info.BackupTime}
	}
	return out
}

func dashboardBackupFormStatus(kind fleetbackup.Kind, on bool, every time.Duration, now time.Time) (dashboardBackupForm, string) {
	if !on {
		return dashboardBackupForm{}, "off"
	}
	s, _ := fleetbackup.LoadState(kind) // An unreadable record is none: "never".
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
	switch {
	case s.LastSuccess.IsZero():
		return form, "never"
	case fleetbackup.Overdue(every, s, now) != "":
		return form, "warn"
	}
	return form, "ok"
}

// hideForPeer leaves out where the backups go, also as an error names it.
func (b *dashboardBackup) hideForPeer() {
	b.Encrypted.Address = ""
	b.Encrypted.Error, b.Git.Error = "", ""
}
