package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ActiveGroupMember returns the agent's live conv when agentID is an active,
// non-retired member of g, "" otherwise.
func ActiveGroupMember(g *db.AgentGroup, agentID string) string {
	if g == nil || g.IsArchived() || agentID == "" {
		return ""
	}
	members, err := db.ListAgentGroupMembers(g.ID)
	if err != nil {
		return ""
	}
	for _, m := range members {
		id, err := db.AgentIDForConv(m.ConvID)
		if err != nil || id != agentID {
			continue
		}
		if state, err := db.AgentState(m.ConvID); err != nil || state == db.AgentStateRetired {
			return ""
		}
		return m.ConvID
	}
	return ""
}

const PermTaskboardAssign = "taskboard.assign"
