package agentd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// A notice that could not be sent does not end the wait for the one before it, and
// starts no gap of its own.
func TestNoticeGap_FailedSendKeepsTheLastNotice(t *testing.T) {
	setupTestDB(t)
	t.Cleanup(SetNoticeGapForTest(3 * time.Second))
	now := time.Now()
	t.Cleanup(SetNoticeClockForTest(func() time.Time { return now }, func(time.Duration, func()) {}))
	id, err := db.InsertAgentMessage(&db.AgentMessage{FromConv: "peer", ToConv: "me", Body: "x"})
	require.NoError(t, err)
	refuse := func(*db.AgentMessage, string) bool { return false }

	require.Zero(t, drainExactConv("me", refuse))
	last, err := db.LastAgentNotice("me")
	require.NoError(t, err)
	assert.Nil(t, last, "none was sent")

	require.NoError(t, db.SetAgentNotice("me", 7, now.Add(-2*noticeTakenMax)))
	m, err := db.GetAgentMessage(id)
	require.NoError(t, err)
	require.Zero(t, deliverNotice("me", []*db.AgentMessage{m}, true, refuse, func([]*db.AgentMessage) (string, bool) { return "x", false }))
	last, err = db.LastAgentNotice("me")
	require.NoError(t, err)
	require.NotNil(t, last)
	assert.EqualValues(t, 7, last.MessageID)
	assert.True(t, last.TakenAt.IsZero(), "still not taken")
}

func TestHarnessStarting(t *testing.T) {
	t.Cleanup(SetNoticeGapForTest(3 * time.Second))
	t.Cleanup(SetNoticeStartMaxForTest(30 * time.Second))
	started := time.Now()
	for name, x := range map[string]struct {
		hook, now time.Duration // from the start; hook 0 is none
		want      bool
	}{
		"just started":                     {0, time.Second, true},
		"reported":                         {time.Second, 2 * time.Second, false},
		"resumed, reported before":         {-time.Hour, time.Second, true},
		"never reports":                    {0, 31 * time.Second, false},
		"never reports, a turn much later": {0, time.Hour, false},
		"the clock was set back":           {0, -time.Hour, false},
	} {
		sess := &db.SessionRow{CreatedAt: started}
		if x.hook != 0 {
			sess.LastHook = started.Add(x.hook)
		}
		if got := core.HarnessStarting(sess, started.Add(x.now)); got != x.want {
			t.Errorf("%s: %t, want %t", name, got, x.want)
		}
	}
}
