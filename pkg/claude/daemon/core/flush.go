package core

import (
	"errors"
	"log/slog"
	"time"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Failed first-delivery nudges retry exponentially per message, capped so a
// broken pane remains observable/recoverable without being spammed. Attempt
// metadata is durable on agent_messages; these are policy timings only.
var NudgeRetryBase = 30 * time.Second

var NudgeRetryMax = 5 * time.Minute

func NudgeRetryDue(m *db.AgentMessage, now time.Time) bool {
	if m.NudgeAttempts <= 0 || m.NudgeAttemptedAt.IsZero() {
		return true
	}
	return !now.Before(m.NudgeAttemptedAt.Add(NudgeRetryDelay(m.NudgeAttempts)))
}

func NudgeRetryDelay(attempts int) time.Duration {
	if attempts <= 0 || NudgeRetryBase <= 0 {
		return 0
	}
	d := NudgeRetryBase
	for i := 1; i < attempts && d < NudgeRetryMax; i++ {
		if d > NudgeRetryMax/2 {
			return NudgeRetryMax
		}
		d *= 2
	}
	if d > NudgeRetryMax {
		return NudgeRetryMax
	}
	return d
}

// PickNudgeSession returns the most-recent row whose tmux pane answers the
// timeout-bounded delivery liveness probe. Keeping the gate and sender on one
// selector ensures the status checked before a claim belongs to the pane the
// nudge will target afterward.
func PickNudgeSession(convID string) *db.SessionRow {
	sess, _ := ProbeNudgeSession(convID)
	return sess
}

type nudgeSessionProbe int

const (
	NudgeSessionOffline nudgeSessionProbe = iota
	nudgeSessionAlive
	NudgeSessionIndeterminate
)

// ProbeNudgeSession distinguishes a positively absent pane from a probe that
// failed before it could establish liveness. Only the former is safe for the
// irreversible offline-notification suppression policy.
func ProbeNudgeSession(convID string) (*db.SessionRow, nudgeSessionProbe) {
	candidates, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return nil, NudgeSessionIndeterminate
	}
	indeterminate := false
	for _, c := range candidates {
		if c.TmuxSession == "" {
			continue
		}
		switch probeNudgeTmuxSession(c.TmuxSession) {
		case nudgeSessionAlive:
			return c, nudgeSessionAlive
		case NudgeSessionIndeterminate:
			indeterminate = true
		}
	}
	if indeterminate {
		return nil, NudgeSessionIndeterminate
	}
	return nil, NudgeSessionOffline
}

// probeNudgeTmuxSession is the delivery-specific liveness probe. It mirrors
// session.IsTmuxSessionAlive's exact target, but runs under the same deadline
// as send-keys so a stuck has-session cannot hold nudgeState.running forever.
func probeNudgeTmuxSession(sessionName string) nudgeSessionProbe {
	err := RunTmuxCommand("has-session", "-t", clcommon.ExactTarget(sessionName))
	if err == nil {
		return nudgeSessionAlive
	}
	if errors.Is(err, ErrTmuxCommandTimeout) {
		slog.Warn("nudge liveness probe timed out", "tmux", sessionName, "error", err)
		return NudgeSessionIndeterminate
	}
	// tmux ran has-session and said no: an exit status over exec, a %error
	// over control mode.
	if clcommon.IsTmuxCommandFailure(err) {
		return NudgeSessionOffline
	}
	slog.Warn("nudge liveness probe failed", "tmux", sessionName, "error", err)
	return NudgeSessionIndeterminate
}
