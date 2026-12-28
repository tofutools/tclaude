package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// IsConvOnline reports whether any tmux session registered for this conv-id
// is currently alive. Same alive-check the queue delivery path uses.
//
// Single-target callers (delivery, lifecycle, reaper) use this — one
// conv at a time, one `tmux has-session` subprocess at most. For
// snapshot-shaped callers iterating many convs, use isConvOnlineIn
// with a pre-fetched alive set: O(N) subprocesses collapses to one.
func IsConvOnline(convID string) bool {
	candidates, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return false
	}
	for _, c := range candidates {
		if c.TmuxSession != "" && session.IsTmuxSessionAlive(c.TmuxSession) {
			return true
		}
	}
	return false
}

// IsConvOnlineIn is the snapshot-shaped variant of isConvOnline. It
// takes a pre-fetched alive set (e.g. from clcommon.Default.ListSessions
// at the top of an HTTP handler) and does the per-row check via map
// lookup instead of per-row subprocess. Callers MUST fetch the set
// once per request and pass the SAME map to every call — passing nil
// (or fetching afresh per call) defeats the purpose and is the worst
// of both worlds.
func IsConvOnlineIn(convID string, alive map[string]struct{}) bool {
	candidates, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return false
	}
	return IsConvOnlineInSessions(candidates, alive)
}

// IsConvOnlineInSessions is isConvOnlineIn over an already-fetched session
// slice (current launch first, as FindSessionsByConvID returns). The dashboard
// snapshot's per-request batch loader (TCL-368) resolves liveness through it so
// a conv's rows are read once for the whole poll instead of per surface.
func IsConvOnlineInSessions(candidates []*db.SessionRow, alive map[string]struct{}) bool {
	for _, c := range candidates {
		if c.TmuxSession == "" {
			continue
		}
		if _, ok := alive[c.TmuxSession]; ok {
			return true
		}
	}
	return false
}
