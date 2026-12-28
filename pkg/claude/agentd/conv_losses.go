package agentd

import (
	"encoding/json"
	"log/slog"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness/transcript"
	"github.com/tofutools/tclaude/pkg/paf"
)

// recordConvLosses stores what a conversion did to convID, on top of the
// report it arrived with. A nil report means convID holds the earlier
// conversation unchanged, so the earlier report stands. Best effort: the
// conversation is already in place, and the report only describes it.
func recordConvLosses(convID string, earlier *paf.Losses, report *transcript.LossReport) {
	var l paf.Losses
	switch {
	case report != nil:
		l = paf.ChainLosses(earlier, paf.LossesFromReport(report))
	case earlier != nil:
		l = *earlier
	default:
		return
	}
	raw, err := json.Marshal(l)
	if err == nil {
		err = db.SetConvLossReport(convID, raw)
	}
	if err != nil {
		slog.Warn("paf: record conversation loss report", "conv", short8(convID), "error", err)
	}
}
