package session

import (
	"log/slog"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// noteForkHook records a hook from a Claude Code fork child in its parent's
// fork ledger (db.ForkSet, sessions.forks_json): that the fork exists, its
// name and process, and whether it is working, idle or waiting on a prompt.
// Its SessionEnd removes it.
//
// The parent is the session whose conversation the fork was copied from,
// read from the fork transcript's derived-from record. It is not the session
// the hook arrived under: a fork inherits the environment of whatever process
// spawned its Claude Code daemon's spare, which can be another agent's. A
// fork recognised by its process alone, with no derived-from record to read
// (its /clear onto a fresh conv), updates the entry already listed under that
// process on the session it arrived under, if there is one. Once the parent's
// own conv has moved on (its /clear), the row whose ledger lists the fork
// stands in for the derived-from lookup.
//
// Best effort: a lost write is repaired by the fork's next event, and a
// missed end by the ledger's liveness and TTL checks.
func noteForkHook(state *SessionState, input HookCallbackInput, amb HookAmbient, head *convTranscriptHead) {
	pid := amb.HarnessPID()
	conv := input.ConvID
	parentID := ""
	if _, listed := state.Forks[conv]; listed {
		// Already on this row's ledger, the common case for every hook
		// after the fork's first: no transcript to read.
		parentID = state.ID
		head = &convTranscriptHead{backgroundCopy: true, parentConv: state.ConvID}
	}
	if head == nil {
		h := readConvTranscriptHead(input, state)
		head = &h
	}
	if parentID == "" {
		switch {
		case head.parentConv == state.ConvID:
			parentID = state.ID
		case head.parentConv != "":
			if parent, err := db.FindSessionByConvID(head.parentConv); err == nil && parent != nil {
				parentID = parent.ID
			}
		}
	}
	if parentID == "" && head.parentConv != "" {
		// The parent's conv has moved on since the fork (its /clear): the
		// row that lists the fork is still its parent.
		if row, err := db.FindSessionListingFork(conv); err == nil && row != nil {
			parentID = row.ID
		}
	}
	if parentID == "" && head.parentConv == "" && pid > 0 {
		parentID = state.ID
	}
	if parentID == "" {
		return
	}
	status, ends := forkStatusFor(input)
	for range 3 {
		row, err := db.LoadSession(parentID)
		if err != nil || row == nil {
			return
		}
		set := db.ParseForkSet(row.ForksJSON)
		if _, listed := set[conv]; !listed && head.parentConv == "" {
			// Known by its process only: the fork moved to a fresh conv,
			// so its entry is the one listed under the same process.
			old := ""
			for c, fork := range set {
				if fork.PID == pid {
					old = c
				}
			}
			if old == "" {
				return
			}
			if old != conv {
				set[conv] = set[old]
				delete(set, old)
			}
		}
		changed := false
		if ends {
			changed = set.Remove(conv)
		} else {
			if status == "" {
				status = set[conv].Status
				if status == "" {
					status = db.ForkIdle
				}
			}
			set, changed = set.Note(conv, status, head.name, pid, time.Now())
		}
		if !changed {
			return
		}
		ok, err := db.SetSessionForksIfUnchanged(parentID, row.ForksJSON, set.Encode())
		if err != nil {
			slog.Debug("fork ledger: write failed", "session", parentID, "fork_conv", conv, "error", err, "module", "hooks")
			return
		}
		if ok {
			return
		}
	}
}

// forkStatusFor is what a fork's hook says about it: a status (one of
// db.ForkWorking, ForkIdle, ForkInput, or "" for an event that leaves the
// status as it was), or that the fork ended.
func forkStatusFor(input HookCallbackInput) (status string, ends bool) {
	switch input.HookEventName {
	case "SessionEnd":
		// A /clear or /resume ends the fork's conv, not the fork: its
		// next SessionStart moves the entry to the new conv by pid.
		return "", sessionEndIsExit(input.Reason)
	case "Stop", "StopFailure":
		return db.ForkIdle, false
	case "PermissionRequest":
		return db.ForkInput, false
	case "Notification":
		switch input.NotificationType {
		case "permission_prompt", "elicitation_dialog":
			return db.ForkInput, false
		case "idle_prompt":
			return db.ForkIdle, false
		}
		return "", false
	case "SessionStart", "PreCompact", "PostCompact":
		return "", false
	}
	return db.ForkWorking, false
}
