package processes

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
)

// Who a step's worker is spawned for.

// processStepAuthor is who a step's worker is spawned for: whoever applied the newest amendment
// that decided on that worker, else the run's owner.
func processStepAuthor(runID, nodeID, owner string) (string, error) {
	applied, err := db.ListAppliedProcessRunAmendments(runID)
	if err != nil {
		return "", err
	}
	for _, a := range applied {
		var summary engine.AmendSummary
		if err := json.Unmarshal(a.SummaryJSON, &summary); err != nil {
			return "", fmt.Errorf("amendment %d of run %s cannot be read: %w", a.ID, runID, err)
		}
		if slices.Contains(summary.Workers, nodeID) {
			return a.DecidedBy, nil
		}
	}
	return owner, nil
}
