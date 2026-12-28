package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// NormalizeMemberStatus folds a member's (online, hook-status) pair into
// the single token the retire filter keys on — the SAME mapping the
// dashboard snapshot renders, so a "retire idle agents" palette command
// retires exactly the rows the human sees marked idle. An offline member
// (no live session) is "offline" regardless of its frozen hook status;
// an online member reports its hook status, with the two awaiting_*
// variants collapsed to "awaiting".
func NormalizeMemberStatus(online bool, status string) string {
	if !online {
		return "offline"
	}
	switch status {
	case session.StatusAwaitingPermission, session.StatusAwaitingInput:
		return "awaiting"
	default:
		return status
	}
}

// ConvLiveStatus resolves a conv's (online, hook-status) from the
// pre-fetched alive set — the snapshot-shaped twin of isConvOnlineIn /
// stateForConvIn used by the retire status filter. online is true when
// any of the conv's session rows names a live tmux session; status is
// that live row's hook status (empty for an offline conv).
func ConvLiveStatus(convID string, alive map[string]struct{}) (bool, string) {
	rows, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return false, ""
	}
	for _, r := range rows {
		if r.TmuxSession == "" {
			continue
		}
		if _, ok := alive[r.TmuxSession]; ok {
			return true, r.Status
		}
	}
	return false, ""
}
