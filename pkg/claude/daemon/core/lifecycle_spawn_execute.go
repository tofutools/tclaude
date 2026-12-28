package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func SpawnGroupID(g *db.AgentGroup) int64 {
	if g == nil {
		return 0
	}
	return g.ID
}
