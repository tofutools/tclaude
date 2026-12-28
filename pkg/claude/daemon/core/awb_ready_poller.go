package core

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

func LiveAWBReadyAgentSettled(agentID string) (bool, error) {
	a, err := db.GetAgent(agentID)
	if err != nil {
		return false, err
	}
	if a == nil {
		pending, err := db.GetPendingSpawnByAgentID(agentID)
		if err != nil {
			return false, err
		}
		return pending == nil, nil
	}
	if !a.Active() {
		return true, nil
	}
	if a.CurrentConvID == "" {
		return false, nil
	}
	row, err := db.FindSessionByConvID(a.CurrentConvID)
	if err != nil {
		return false, err
	}
	return row == nil || row.Status == session.StatusIdle || row.Status == session.StatusExited, nil
}

func ContainsFold(values []string, want string) bool {
	for _, v := range values {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}
