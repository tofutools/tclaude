package chat

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// newTestDB gives the test an empty home with its own database.
func newTestDB(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
}

// Undecided is no yes, at either place that sees what the grants say rather than asks for a right.
func TestChat_UndecidedIsNoYes(t *testing.T) {
	newTestDB(t)
	inner := need
	t.Cleanup(func() { need = inner })
	var is core.PermResolution
	need.Rights.Verdict = func(*http.Request, string, string) core.PermResolution { return is }
	need.Rights.Unscoped = need.Rights.Verdict

	_, err := db.CreateAgentGroup("others", "")
	require.NoError(t, err)
	c := &db.ChatChannel{ID: "ch_x"}
	for _, conv := range []string{"conv-a", "conv-b"} {
		_, _, err = db.EnsureAgentForConv(conv, "test")
		require.NoError(t, err)
	}
	by, err := chatseam.AgentHereByConv("conv-a")
	require.NoError(t, err)
	require.True(t, by.Agent())
	for _, one := range []struct {
		is  core.PermResolution
		yes bool
	}{{core.PermAllow, true}, {core.PermUndecided, false}, {core.PermDeny, false}} {
		is = one.is
		groups, err := chatListedGroups(need.Who.AskAs("conv-a"), by)
		require.NoError(t, err)
		assert.Equal(t, one.yes, len(groups) > 0, "groups to look in, with %v", is)
		may, err := chatMayAsk(by.ID, "conv-b", false, c)
		require.NoError(t, err)
		assert.Equal(t, one.yes, may, "asking somebody in, with %v", is)
	}
}

// What the chat did not get is named by it, for serve to refuse.
func TestChat_NamesWhatItDidNotGet(t *testing.T) {
	got := need
	t.Cleanup(func() { need = got })
	require.Empty(t, ForAgentd().Missing())
	need.Rights.Denied = nil
	assert.Equal(t, []string{"Rights.Denied"}, ForAgentd().Missing())
}
