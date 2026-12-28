package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const processScopeNone = "none"

const ProcessScopeGroup = "group"

// ProcessRunScope is the slice of a run's persisted scope binding
// (db.ProcessRunScope) that dispatch needs.
type ProcessRunScope struct {
	Kind     string
	GroupID  int64
	AgentID  string
	Owner    string // "agent:<agent_id>" or "human:operator"
	Orphaned bool
	// Paused holds new agent turns: attempts already delivered keep going,
	// pending ones wait for the operator's resume.
	Paused bool
}

// ProcessOwnerOperator is the run owner for runs the operator started.
const ProcessOwnerOperator = "human:operator"

// ProcessRunScopeOf resolves a run's scope. It is a variable only so flow tests
// can bind a scope without going through run creation.
var ProcessRunScopeOf = defaultProcessRunScope

func defaultProcessRunScope(runID string) (ProcessRunScope, error) {
	stored, err := db.GetProcessRunScope(runID)
	if err != nil {
		return ProcessRunScope{Kind: processScopeNone, Owner: ProcessOwnerOperator}, err
	}
	scope := ProcessRunScope{Kind: stored.Kind, GroupID: stored.GroupID, AgentID: stored.AgentID,
		Owner: stored.Owner, Orphaned: stored.Orphaned(), Paused: stored.Paused()}
	if scope.Kind == "" {
		scope.Kind = processScopeNone
	}
	if scope.Owner == "" {
		scope.Owner = ProcessOwnerOperator
	}
	return scope, nil
}
