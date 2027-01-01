package agentd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func TestNoticePointer(t *testing.T) {
	require.False(t, needsNoticePointer(strings.Repeat("x", 240)))
	for _, text := range []string{"a\n\nb", "a\tb", strings.Repeat("x", 241), strings.Repeat("x", 2000)} {
		require.True(t, needsNoticePointer(text))
	}
	msgs := []*db.AgentMessage{{ID: 42}, {ID: 45}}
	require.Contains(t, noticePointer(msgs[:1]), "tclaude agent inbox read 42")
	require.Contains(t, noticePointer(msgs), "tclaude agent inbox status")
}
