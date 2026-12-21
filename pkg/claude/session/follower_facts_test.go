package session

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// recordFollowerFacts models agentd's transcript follower catching up with
// path: it records the facts hooks read in place of the transcript.
func recordFollowerFacts(t *testing.T, convID, path string) {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	facts, err := convops.ScanTranscriptFacts(f, convID)
	require.NoError(t, err)
	require.NoError(t, db.UpsertConvTranscriptFacts(facts))
}
