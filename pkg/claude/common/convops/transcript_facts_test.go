package convops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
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

// A chain of in-process rotations (A→B→C) copies each predecessor's
// entries into C, so C records every conv it continues; a session tracking
// B must admit C.
func TestScanTranscriptFacts_RotationChainRecordsEveryPredecessor(t *testing.T) {
	text := `{"type":"user","message":{"role":"user","content":"a"},"session_id":"conv-a","sessionId":"conv-c"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":"b"},"session_id":"conv-b","sessionId":"conv-c"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":"a2"},"session_id":"conv-a","sessionId":"conv-c"}` + "\n"
	facts, err := ScanTranscriptFacts(strings.NewReader(text), "conv-c")
	require.NoError(t, err)
	assert.Equal(t, "conv-a conv-b", facts.ContinuesFrom)
	assert.True(t, facts.ContinuesFromConv("conv-b"))
	assert.True(t, facts.ContinuesFromConv("conv-a"))
	assert.False(t, facts.ContinuesFromConv("conv-c"))
	assert.False(t, facts.ContinuesFromConv(""))
}

// The daemon's follower folds incrementally: a boundary appended after a
// first fold is recorded at its line start, past the offset a hold took
// from that first fold, and the recorded-facts callback fires.
func TestConvFollower_RecordsFactsIncrementally(t *testing.T) {
	setupTestDB(t)
	var recorded []string
	prev := OnTranscriptFactsRecorded
	OnTranscriptFactsRecorded = func(convID string) { recorded = append(recorded, convID) }
	t.Cleanup(func() { OnTranscriptFactsRecorded = prev })

	path := filepath.Join(t.TempDir(), followerTestConvID+".jsonl")
	first := userLine("main", "2026-03-01T10:00:00Z", "hello")
	require.NoError(t, os.WriteFile(path, []byte(first), 0o600))
	f := NewConvFollower(path)
	require.NotNil(t, f.ReindexFile(path))
	facts, err := db.GetConvTranscriptFacts(followerTestConvID)
	require.NoError(t, err)
	require.NotNil(t, facts)
	holdAt := facts.FoldedOffset
	assert.EqualValues(t, len(first), holdAt)
	assert.EqualValues(t, -1, facts.CompactBoundaryOffset)

	boundary := `{"type":"system","subtype":"compact_boundary","sessionId":"` + followerTestConvID + `","timestamp":"2026-03-01T10:01:00Z"}` + "\n"
	appendFile(t, path, boundary)
	require.NotNil(t, f.ReindexFile(path))
	facts, err = db.GetConvTranscriptFacts(followerTestConvID)
	require.NoError(t, err)
	assert.Equal(t, holdAt, facts.CompactBoundaryOffset, "the boundary starts where the first fold ended")
	assert.EqualValues(t, len(first)+len(boundary), facts.FoldedOffset)
	assert.Equal(t, []string{followerTestConvID, followerTestConvID}, recorded)

	// Nothing new: no write, no callback.
	require.NotNil(t, f.ReindexFile(path))
	assert.Len(t, recorded, 2)
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	_, err = file.WriteString(text)
	require.NoError(t, err)
}
