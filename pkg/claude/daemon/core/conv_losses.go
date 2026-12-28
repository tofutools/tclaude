package core

import (
	"encoding/json"
	"log/slog"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/paf"
)

// StoredConvLosses is the loss report of the conversion that produced convID,
// or nil when it has none. An unreadable report only shortens the chain.
func StoredConvLosses(convID string) *paf.Losses {
	raw, err := db.ConvLossReport(convID)
	if err != nil {
		slog.Warn("paf: read conversation loss report", "conv", Short8(convID), "error", err)
		return nil
	}
	if raw == nil {
		return nil
	}
	l := &paf.Losses{}
	if err := json.Unmarshal(raw, l); err != nil {
		slog.Warn("paf: decode conversation loss report", "conv", Short8(convID), "error", err)
		return nil
	}
	return l
}
