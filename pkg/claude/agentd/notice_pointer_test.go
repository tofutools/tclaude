package agentd

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func TestNoticePointer(t *testing.T) {
	setupTestDB(t)
	t.Cleanup(SetNoticeGapForTest(3 * time.Second))
	require.False(t, needsNoticePointer(strings.Repeat("x", 150)))
	for _, text := range []string{"a\n\nb", "a\tb", strings.Repeat("x", 151), strings.Repeat("x", 240), strings.Repeat("x", 2000)} {
		require.True(t, needsNoticePointer(text))
	}
	msgs := []*db.AgentMessage{{ID: 42, FromConv: "one", Body: "foo"}, {ID: 45, FromConv: "two", Body: "bar"}}
	require.Contains(t, noticePointer(msgs[:1]), "tclaude agent inbox read 42")
	require.Contains(t, noticePointer(msgs), "tclaude agent inbox status")

	text := unreadReminderText(msgs)
	pointer, short := compactNotice(&db.SessionRow{Harness: "opencode2"}, msgs, text)
	require.True(t, short)
	require.Equal(t, noticePointer(msgs), pointer)
	original, short := compactNotice(&db.SessionRow{Harness: "opencode"}, msgs, text)
	require.False(t, short)
	require.Equal(t, text, original)
}
