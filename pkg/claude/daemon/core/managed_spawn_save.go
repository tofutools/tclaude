package core

import (
	"strconv"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Unstartable is why something that starts agents could not as things are.
type Unstartable struct{ Kind, Detail string }

func (u *Unstartable) Warning() string {
	return "it can't start agents as things are, and each run is refused until that changes: " + u.Detail
}

// ApprovedWarning is the answer to an agent whose operator let it be saved.
func (u *Unstartable) ApprovedWarning() string {
	return "the operator let this be saved, not run: " + u.Warning() + " " + OperatorOwnsIt
}

const OperatorOwnsIt = "To have it run as it is, the operator has to own it."

func GroupNameByID(id int64) string {
	if g, _ := db.GetAgentGroupByID(id); g != nil {
		return g.Name
	}
	return "#" + strconv.FormatInt(id, 10)
}

// ProcessUnstartableError is a run that can't have a worker spawned that it needs.
type ProcessUnstartableError struct{ *Unstartable }

func (e *ProcessUnstartableError) Error() string { return e.Detail }
