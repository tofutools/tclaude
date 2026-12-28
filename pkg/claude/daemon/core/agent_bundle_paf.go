package core

import (
	"log/slog"

	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/harness/transcript"
)

// neutralContextMaxHistory is the largest native history a transfer decodes
// into a neutral context.
const neutralContextMaxHistory = 256 << 20

// PafContextRecordLimit bounds one PAF context line on import. Validating a
// line costs several times its size, so it is held below the native
// history record limit that the bundle itself enforces. Senders hold their
// context lines to the same bound.
func PafContextRecordLimit() int { return min(AgentRecordLimit(), 64<<20) }

// NeutralContext decodes the bundle's native history into the neutral
// transcript, or returns nil when the harness has no codec or the history
// cannot be decoded. The native blob still travels either way.
func NeutralContext(b *agentbundle.Bundle) *transcript.Transcript {
	// The decoded transcript is held in memory and travels beside the
	// native history, so it is carried only for histories well inside the
	// transfer limit.
	if b.Manifest.History == nil || b.Manifest.History.Bytes > min(b.Limit()/3, neutralContextMaxHistory) {
		return nil
	}
	h, err := harness.Resolve(b.Manifest.Agent.Harness)
	if err != nil || h.Transcript == nil {
		return nil
	}
	r, err := b.OpenHistory()
	if err != nil {
		return nil
	}
	defer r.Close()
	t, err := h.Transcript.Decode(BoundedHistoryReader{r, AgentRecordLimit()}, b.Manifest.History.SourceConvID)
	if err != nil {
		slog.Warn("paf: neutral context not carried", "harness", h.Name, "error", err)
		return nil
	}
	return t
}
