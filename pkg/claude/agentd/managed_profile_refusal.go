package agentd

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// An unattended trigger, schedule or process whose workers are refused for a
// reason that stays stops doing its work without anyone having asked it to. The
// refusal is recorded where that automation's runs show (the firing's action
// outcome, the schedule run, the process node), and the first one of each
// reason is also sent to the automation's owner and to the operator, so a
// stopped automation is not silent. Later identical refusals only record; a
// successful spawn from the same source re-arms the notice, as does a daemon
// restart.

var (
	managedRefusalMu       sync.Mutex
	managedRefusalNotified = map[string]bool{}
)

// managedRefusalSource names the automation a refusal stopped.
type managedRefusalSource struct {
	// Key identifies the automation for the first-refusal latch, e.g.
	// "trigger:12", "cron:3" or "process:<run id>".
	Key string
	// Label is how the notice names it, e.g. `trigger "pr-review"`.
	Label     string
	OwnerConv string
	// Process links the operator notice to its run, when set.
	RunID, NodeID, CommandID string
}

// managedRefusalRemedy says for a refusal that repeats on every run what can be
// done about it, as far as its detail doesn't. repeats is false for one that can
// pass by itself: a full group, the rate, a worker that still runs, an error.
func managedRefusalRemedy(kind string) (remedy string, repeats bool) {
	switch kind {
	case "profile_disabled", "profile_operator_only", "profile_not_found":
		return "Change the profile, or point this at another one.", true
	case "permission_denied":
		return "Its owner needs that right, or the operator has to own this.", true
	case "invalid_cwd":
		return "Set another folder for the group (its default directory), or make this one.", true
	case launchDirRestrictedKind, trustDirRestrictedKind:
		return "", true // the detail says it
	case "invalid_role", "spawn_failed":
		return "Change what it starts: the spawn profile, its roles or its sandbox.", true
	}
	return "", false
}

// announceManagedRefusal sends the first refusal of each reason that stays,
// from source to its owner (when an agent owns it) and to the operator. It
// reports whether it sent anything.
func announceManagedRefusal(source managedRefusalSource, kind, detail string) bool {
	remedy, repeats := managedRefusalRemedy(kind)
	if !repeats {
		return false
	}
	if !latchManagedRefusal(source.Key, kind, detail) {
		return false
	}
	subject := source.Label + " stopped: it can't start its agent"
	switch kind {
	case "profile_disabled":
		subject = source.Label + " stopped: a spawn profile is disabled"
	case "profile_operator_only":
		subject = source.Label + " stopped: a spawn profile is operator-only"
	}
	if remedy != "" {
		remedy = "\n\n" + remedy
	}
	body := fmt.Sprintf("%s could not spawn its worker: %s.%s\n\n"+
		"Every run is refused the same way until that changes. "+
		"This notice is sent once; later refusals show only in the run history.", source.Label, strings.TrimSuffix(detail, "."), remedy)
	sendRefusal(source, subject, body)
	return true
}

func latchManagedRefusal(key, kind, detail string) bool {
	latch := key + "\x00" + kind + "\x00" + detail
	managedRefusalMu.Lock()
	defer managedRefusalMu.Unlock()
	if managedRefusalNotified[latch] {
		return false
	}
	managedRefusalNotified[latch] = true
	return true
}

// announceManagedLaunchFailure tells of the first launch that failed after its
// checks, until one succeeds. A node that has no room, or a usage limit, passes
// by itself.
func announceManagedLaunchFailure(source managedRefusalSource, fail *spawnFailure) bool {
	switch fail.Kind {
	case core.FedCodeNodeBusy, "node_capacity_unknown", "usage_limit_reached":
		return false
	}
	if !latchManagedRefusal(source.Key, "launch_failed", "") {
		return false
	}
	sendRefusal(source, source.Label+": its agent didn't start", fmt.Sprintf("%s could not start its agent: %s\n\n"+
		"The next run tries it again. This notice is sent once, until an agent has started; later failures show only in the run history.",
		source.Label, fail.Msg))
	return true
}

// ownerRefusal is why an automation's owner may not run it, as opposed to an
// error on the way to find out.
type ownerRefusal string

func (r ownerRefusal) Error() string { return string(r) }

// announceOwnerRefusal is announceManagedRefusal for err, of an automation that
// ownerAgent owns. An owner that is retired isn't told.
func announceOwnerRefusal(source managedRefusalSource, ownerAgent string, err error) {
	var refusal ownerRefusal
	if !errors.As(err, &refusal) {
		return
	}
	if owner, err := db.GetAgent(ownerAgent); err == nil && owner.Active() {
		source.OwnerConv, _ = db.CurrentConvForAgent(ownerAgent)
	}
	announceManagedRefusal(source, "permission_denied", refusal.Error())
}

// sendRefusal sends a notice to the automation's owner, when an agent owns it, and to
// the operator.
func sendRefusal(source managedRefusalSource, subject, body string) {
	if source.OwnerConv != "" {
		if _, err := queueAgentMessage(&db.AgentMessage{ToConv: source.OwnerConv, Subject: subject, Body: body}); err != nil {
			slog.Warn("managed workers: refusal notice to owner not sent", "source", source.Key, "error", err)
		}
	}
	if _, err := recordHumanMessageWithProcess("", subject, body, source.RunID, source.NodeID, source.CommandID); err != nil {
		slog.Warn("managed workers: refusal notice to operator not sent", "source", source.Key, "error", err)
	}
}

// rearmManagedRefusal clears source's latch after it spawned a
// worker, so a later refusal is announced again.
func rearmManagedRefusal(key string) {
	managedRefusalMu.Lock()
	defer managedRefusalMu.Unlock()
	for latch := range managedRefusalNotified {
		if strings.HasPrefix(latch, key+"\x00") {
			delete(managedRefusalNotified, latch)
		}
	}
}
