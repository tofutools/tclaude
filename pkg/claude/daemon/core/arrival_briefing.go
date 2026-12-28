package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func ArrivalTrigger(caller, source string, human bool) string {
	if human {
		return "operator"
	}
	if caller == source {
		return "agent itself"
	}
	if id, _ := db.AgentIDForConv(caller); id != "" {
		return "agent " + id
	}
	return "another agent"
}
