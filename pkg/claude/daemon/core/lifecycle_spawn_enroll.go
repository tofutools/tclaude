package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// LiveConvForActor returns the actor's current live generation when the stable
// agent_id companion is known (JOH-321 F2) — so routing/attribution survives a
// rotation that happened while a spawn sat pending — falling back to the
// recorded conv snapshot when the companion is empty (synchronous path / old
// rows / a non-actor conv) or the agent has since vanished.
func LiveConvForActor(convSnapshot, agentID string) string {
	if agentID == "" {
		return convSnapshot
	}
	if cur, err := db.CurrentConvForAgent(agentID); err == nil && cur != "" {
		return cur
	}
	return convSnapshot
}
