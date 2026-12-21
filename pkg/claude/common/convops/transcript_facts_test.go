package convops

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The follower folds what hooks need from a transcript into facts, so no
// hook reads the file: the in-process continuation marker, a background
// copy's derived-from source, the agent name, where the last compact
// boundary starts and how far it has folded.
func TestScanTranscriptFacts(t *testing.T) {
	lines := []string{
		`{"type":"derived-from","sessions":[{"id":"conv-parent","via":"background"}],"sessionId":"conv-new"}`,
		`{"type":"agent-name","agentName":"worker","sessionId":"conv-new"}`,
		`{"type":"user","message":{"role":"user","content":"hi"},"session_id":"conv-old","sessionId":"conv-new","timestamp":"2026-12-01T10:00:00Z"}`,
		`{"type":"system","subtype":"compact_boundary","sessionId":"conv-new","timestamp":"2026-12-01T10:05:00Z"}`,
		`{"type":"assistant","message":{"role":"assistant","content":"ok"},"sessionId":"conv-new","timestamp":"2026-12-01T10:06:00Z"}`,
	}
	text := strings.Join(lines, "\n") + "\n"
	facts, err := ScanTranscriptFacts(strings.NewReader(text), "conv-new")
	require.NoError(t, err)

	assert.Equal(t, "conv-new", facts.ConvID)
	assert.Equal(t, "conv-old", facts.ContinuesFrom)
	assert.True(t, facts.DerivedBackground)
	assert.Equal(t, "conv-parent", facts.DerivedFrom)
	assert.Equal(t, "worker", facts.AgentName)
	boundaryAt := int64(len(strings.Join(lines[:3], "\n")) + 1)
	assert.Equal(t, boundaryAt, facts.CompactBoundaryOffset, "the boundary's line start")
	assert.Equal(t, int64(len(text)), facts.FoldedOffset)
	assert.True(t, facts.LastRecordAt.Equal(time.Date(2026, 12, 1, 10, 6, 0, 0, time.UTC)))
}

// A transcript whose entries only ever name its own conv records no
// lineage, and one without a boundary records none (-1).
func TestScanTranscriptFacts_ForeignTranscriptProvesNothing(t *testing.T) {
	text := `{"type":"user","message":{"role":"user","content":"hi"},"session_id":"conv-x","sessionId":"conv-x"}` + "\n"
	facts, err := ScanTranscriptFacts(strings.NewReader(text), "conv-x")
	require.NoError(t, err)
	assert.Empty(t, facts.ContinuesFrom)
	assert.False(t, facts.DerivedBackground)
	assert.EqualValues(t, -1, facts.CompactBoundaryOffset)
}
