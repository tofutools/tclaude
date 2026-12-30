package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// A push calls an agent by a name that it was given, else by its folder.
func TestPushName(t *testing.T) {
	setupDelivery(t, config.NotifyDeliveryBrowser)
	const conv = "conv-name"
	require.NoError(t, db.SaveSession(&db.SessionRow{ID: "sess-name", ConvID: conv, Cwd: "/work/shop"}))
	for name, tc := range map[string]struct {
		row  db.ConvIndexRow
		want string
	}{
		"given":              {db.ConvIndexRow{CustomTitle: "dora", FirstPrompt: "dora, look into it"}, "dora"},
		"a prompt":           {db.ConvIndexRow{FirstPrompt: "Look into it"}, "shop"},
		"a summary":          {db.ConvIndexRow{Summary: "Looking into it"}, "shop"},
		"a shortened prompt": {db.ConvIndexRow{CustomTitle: "Look  into it…", FirstPrompt: "look into it today"}, "shop"},
		"longer than ours":   {db.ConvIndexRow{CustomTitle: "Look into it today", FirstPrompt: "Look into"}, "shop"},
		"several words":      {db.ConvIndexRow{CustomTitle: "The searcher", FirstPrompt: "Look into it"}, "The searcher"},
	} {
		tc.row.ConvID, tc.row.IndexedAt = conv, time.Now()
		require.NoError(t, db.UpsertConvIndex(&tc.row))
		assert.Equal(t, tc.want, Sender{Conv: conv, Title: "whatever the desktop says"}.PushName(), name)
	}
	assert.Equal(t, "An agent", Sender{Conv: "conv-unknown", Title: "Look into it"}.PushName())
	assert.Equal(t, "An agent", Sender{}.PushName())
	assert.Equal(t, "Usage limits", Sender{Title: "Usage limits"}.PushName(), "no agent")
	assert.Equal(t, "agt_0123", Sender{Conv: conv, Title: "agt_0123"}.PushName(), "a name that passes for the operator's stays out")

	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: conv, FirstPrompt: "Look into it", IndexedAt: time.Now()}))
	about := Sender{Title: "Usage limits", About: conv, AboutTitle: "Look into it"}
	assert.Equal(t, `Stopped shop again: "day"`, about.pushSubject(`Stopped Look into it again: "day"`))
	assert.Equal(t, "Group crew", Sender{Title: "Usage limits"}.pushSubject("Group crew"))
}
