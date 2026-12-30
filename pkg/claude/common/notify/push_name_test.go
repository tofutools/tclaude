package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// A push calls an agent by its name when that is one word, else by its folder.
func TestPushName(t *testing.T) {
	setupDelivery(t, config.NotifyDeliveryBrowser)
	const conv = "conv-name"
	require.NoError(t, db.SaveSession(&db.SessionRow{ID: "sess-name", ConvID: conv, Cwd: "/work/shop"}))
	agent, _, err := db.EnsureAgentForConv(conv, "spawn")
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		row           db.ConvIndexRow
		pending, want string
	}{
		"given":                {db.ConvIndexRow{CustomTitle: "dora", FirstPrompt: "dora, look into it"}, "", "dora"},
		"given at the start":   {db.ConvIndexRow{FirstPrompt: "Look into it"}, "shop-tests", "shop-tests"},
		"a prompt":             {db.ConvIndexRow{FirstPrompt: "Look into it"}, "", "shop"},
		"a summary":            {db.ConvIndexRow{Summary: "Looking into it"}, "", "shop"},
		"a sentence":           {db.ConvIndexRow{CustomTitle: "look into it-x", FirstPrompt: "Go on"}, "look into it-c-1", "shop"},
		"made from the time":   {db.ConvIndexRow{FirstPrompt: "Look into it"}, "20261230-1255-c4e1e98b", "shop"},
		"with an accent":       {db.ConvIndexRow{CustomTitle: "söka-2"}, "", "söka-2"},
		"a link":               {db.ConvIndexRow{CustomTitle: "https://example.com/plan-x"}, "", "shop"},
		"a path":               {db.ConvIndexRow{CustomTitle: "/work/plan-x"}, "", "shop"},
		"without spaces":       {db.ConvIndexRow{CustomTitle: "計画を調べてください-x"}, "", "shop"},
		"no name, spelled out": {db.ConvIndexRow{CustomTitle: "(unknown)"}, "", "shop"},
	} {
		tc.row.ConvID, tc.row.IndexedAt = conv, time.Now()
		require.NoError(t, db.UpsertConvIndex(&tc.row))
		require.NoError(t, db.SetAgentPendingName(agent, tc.pending))
		assert.Equal(t, tc.want, Sender{Conv: conv, Title: "whatever the desktop says"}.PushName(), name)
	}
	// The cases run in any order, so take away the name that the last one left.
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: conv, FirstPrompt: "Look into it", IndexedAt: time.Now()}))
	require.NoError(t, db.SetAgentPendingName(agent, ""))
	assert.Equal(t, "shop", Sender{Conv: conv, Title: "agt_0123 is stuck"}.PushName(), "not its own id")
	assert.Equal(t, agent, Sender{Conv: conv, Title: agent}.PushName(), "a name that passes for the operator's stays out")
	assert.Equal(t, "An agent", Sender{Conv: "conv-unknown", Title: "Look into it"}.PushName())
	assert.Equal(t, "An agent", Sender{}.PushName())
	assert.Equal(t, "Usage limits", Sender{Title: "Usage limits"}.PushName(), "no agent")
}
