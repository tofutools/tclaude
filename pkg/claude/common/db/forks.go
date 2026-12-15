package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ForkSet is the per-session ledger of Claude Code FORKS: background sessions
// that /fork copied this session's conversation into (Claude Code 2.1.212+).
// It is keyed by the fork's own conv-id and persisted as JSON in
// sessions.forks_json on the PARENT's row. It is the source of truth behind
// the dashboard's "⑂+N" badge.
//
// It is a sibling of SubagentSet, BgShellSet and MonitorSet with one
// difference that shapes everything below: a fork is not part of its
// parent at all. It runs in its own process, which the Claude Code daemon
// hosts. It keeps running after the parent's turn, and after the parent
// itself has exited. The parent's hooks therefore never mention it. Its own
// hooks do: they arrive under the parent's env session (the fork inherits
// the pane's environment) and the hook path records them here instead of
// letting them near the parent's row (see session.admitHookConv).
//
// The ledger stays honest by, in order of authority:
//
//   - the fork's own events: its turns mark it working, its Stop idle, a
//     prompt needing an answer input, and its SessionEnd removes it;
//   - PROCESS LIVENESS: an entry with a recorded pid is dropped at read
//     time once that process is gone (a killed fork fires no SessionEnd);
//   - ForkTTL, the backstop for an entry with no pid to check (a harness
//     whose pid tclaude cannot read); see Live.
//
// It is written only through SetSessionForksIfUnchanged, never by
// SaveSession's upsert: the fork's hooks and the parent's own run in
// different processes, so a parent hook re-saving the row it loaded must
// not put back a ledger the fork has since changed.
type ForkSet map[string]ForkSeen

// Fork statuses, from the fork's own most recent event.
const (
	ForkWorking = "working"
	ForkIdle    = "idle"
	ForkInput   = "input" // waiting on a permission or input prompt
)

// ForkSeen is one ledger entry.
type ForkSeen struct {
	// Name is the fork's session name as Claude Code titles it
	// ("<parent name> ⑂ <prompt>"), for the badge tooltip.
	Name string `json:"name,omitempty"`
	// Status is one of ForkWorking, ForkIdle, ForkInput.
	Status string `json:"status"`
	// PID is the fork's harness process, or 0 when it was not readable.
	PID int `json:"pid,omitempty"`
	// Seen is when the fork's last event arrived.
	Seen time.Time `json:"seen"`
}

// ForkTTL is how long an entry WITHOUT a pid survives with no event from the
// fork. A BACKSTOP, as for the other ledgers: an idle fork sends no events at
// all while it waits, so the TTL bounds how long a fork whose pid tclaude
// cannot check (and whose end it missed) stays listed.
const ForkTTL = 2 * time.Hour

// ForkPIDTTL bounds an entry whose process is still alive, against that pid
// having been reused by something else.
const ForkPIDTTL = 7 * 24 * time.Hour

// ForkStaleWorking is how long a "working" entry without a pid may go
// without an event before it reads as idle (see Live).
const ForkStaleWorking = 15 * time.Minute

// forkNameMax bounds the name kept per entry: the ledger is stored inline
// on the sessions row.
const forkNameMax = 160

// ParseForkSet decodes a sessions.forks_json value. "" and malformed JSON
// read as an empty ledger.
func ParseForkSet(s string) ForkSet {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var set ForkSet
	if err := json.Unmarshal([]byte(s), &set); err != nil {
		return nil
	}
	return set
}

// Encode serialises the ledger; an empty one is "".
func (set ForkSet) Encode() string {
	if len(set) == 0 {
		return ""
	}
	b, err := json.Marshal(set)
	if err != nil {
		return ""
	}
	return string(b)
}

// Note records an event from the fork: its status, and its name and pid when
// known. It reports whether anything changed that is worth a write: a new
// entry, a status or name or pid change, or a Seen older than a minute.
// Refreshing Seen on every tool call of a working fork would make every one
// a database write.
func (set ForkSet) Note(conv, status, name string, pid int, now time.Time) (ForkSet, bool) {
	if set == nil {
		set = ForkSet{}
	}
	if len(name) > forkNameMax {
		name = name[:forkNameMax]
	}
	prev, ok := set[conv]
	next := prev
	next.Status = status
	if name != "" {
		next.Name = name
	}
	if pid > 0 {
		next.PID = pid
	}
	changed := !ok || next.Status != prev.Status || next.Name != prev.Name || next.PID != prev.PID ||
		now.Sub(prev.Seen) >= time.Minute
	if changed {
		next.Seen = now
		set[conv] = next
	}
	return set, changed
}

// Remove drops a fork that ended. Reports whether it was listed.
func (set ForkSet) Remove(conv string) bool {
	if _, ok := set[conv]; !ok {
		return false
	}
	delete(set, conv)
	return true
}

// Live returns the entries still believed to be running at now.
//
// An entry with a recorded pid lives as long as that process does, when
// alive is given: an idle fork can wait in Claude Code's agent view for
// hours, and a working one can sit in one long tool call. ForkPIDTTL only
// guards against the pid being reused. An entry without a pid is judged on
// ForkTTL, and one that says it is working but has sent nothing for
// ForkStaleWorking reads as idle: a working fork reports every tool call, so
// one this quiet was most likely killed mid-turn, and it must not hold its
// parent busy until the TTL.
func (set ForkSet) Live(now time.Time, alive func(pid int) bool) ForkSet {
	out := ForkSet{}
	for conv, fork := range set {
		age := now.Sub(fork.Seen)
		if fork.PID > 0 && alive != nil {
			if age > ForkPIDTTL || !alive(fork.PID) {
				continue
			}
		} else {
			if age > ForkTTL {
				continue
			}
			if fork.Status == ForkWorking && age > ForkStaleWorking {
				fork.Status = ForkIdle
			}
		}
		out[conv] = fork
	}
	return out
}

// Working counts the entries whose last event says they are at work.
func (set ForkSet) Working() int {
	n := 0
	for _, fork := range set {
		if fork.Status == ForkWorking {
			n++
		}
	}
	return n
}

// Sorted lists the entries for display: working first, then by name.
func (set ForkSet) Sorted() []ForkSeen {
	out := make([]ForkSeen, 0, len(set))
	for _, fork := range set {
		out = append(out, fork)
	}
	sort.SliceStable(out, func(i, j int) bool {
		wi, wj := out[i].Status == ForkWorking, out[j].Status == ForkWorking
		if wi != wj {
			return wi
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// SetSessionForksIfUnchanged writes a session's fork ledger, but only while
// the stored value still matches prev: the fork's hooks (one process per
// fork) and the dashboard's liveness reconcile can write it concurrently.
// Reports whether the write landed; false is normal contention.
func SetSessionForksIfUnchanged(sessionID, prev, next string) (bool, error) {
	if sessionID == "" || prev == next {
		return false, nil
	}
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(
		`UPDATE sessions SET forks_json = ? WHERE id = ? AND forks_json = ?`,
		next, sessionID, prev)
	if err != nil {
		return false, fmt.Errorf("set forks_json: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// FindSessionListingFork returns the session whose fork ledger lists conv,
// or nil. It finds a fork's parent once the parent's own conv has moved on
// (its /clear), so the derived-from conv no longer names a row.
func FindSessionListingFork(conv string) (*SessionRow, error) {
	if conv == "" || strings.ContainsAny(conv, `"%_\\`) {
		return nil, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var id string
	err = d.QueryRow(
		`SELECT id FROM sessions WHERE forks_json LIKE ? ORDER BY updated_at DESC LIMIT 1`,
		`%"`+conv+`":%`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find session listing fork: %w", err)
	}
	return LoadSession(id)
}
