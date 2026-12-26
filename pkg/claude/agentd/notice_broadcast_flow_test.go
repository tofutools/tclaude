package agentd_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
)

// Scenario: two broadcasts to a group, one right after the other. Every member gets
// each of them once: the first at once, the second when the gap is over.
func TestNoticeGap_BroadcastReachesEachMemberOnce(t *testing.T) {
	f := newFlow(t)
	var mu sync.Mutex
	now := time.Now()
	var later []func()
	t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
	t.Cleanup(agentd.SetNoticeClockForTest(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}, func(_ time.Duration, run func()) {
		mu.Lock()
		defer mu.Unlock()
		later = append(later, run)
	}))
	// pass moves the clock, and runs what waited for it.
	pass := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		due := later
		later = nil
		mu.Unlock()
		for _, run := range due {
			run()
		}
		agentd.WaitForBackgroundForTest()
	}

	const sender = "nb01-send-bbbb-cccc-000000000001"
	members := map[string]string{
		"nb01-aaaa-bbbb-cccc-000000000002": "tclaude-spwn-nb01-a",
		"nb01-bbbb-bbbb-cccc-000000000003": "tclaude-spwn-nb01-b",
		"nb01-cccc-bbbb-cccc-000000000004": "tclaude-spwn-nb01-c",
	}
	f.HaveGroup("team")
	f.HaveMember("team", sender)
	for conv, pane := range members {
		f.HaveMember("team", conv)
		f.HaveAliveSession(conv, strings.TrimPrefix(pane, "tclaude-"), pane, f.TestCwd("work"))
	}
	mu.Lock()
	now = time.Now() // after the sessions were started
	mu.Unlock()
	broadcast := func(text string) {
		t.Helper()
		rec := postMessage(t, f, sender, map[string]any{"to": "group:team", "body": text})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		agentd.WaitForBackgroundForTest()
	}
	// times counts how often the member's session was sent the text.
	times := func(pane, text string) (n int) {
		for _, sent := range f.World.Tmux.Sent() {
			if strings.HasPrefix(sent.Target, pane) && strings.Contains(sent.Text, text) {
				n++
			}
		}
		return n
	}

	broadcast("ship it")
	for _, pane := range members {
		f.AssertSentContains(pane+":0.0", "ship it", 10*time.Second)
	}
	broadcast("and tell me")
	for _, pane := range members {
		assert.Zero(t, times(pane, "and tell me"), "within the gap: %s", pane)
	}
	pass(2 * time.Minute)
	for _, pane := range members {
		f.AssertSentContains(pane+":0.0", "and tell me", 10*time.Second)
	}
	pass(2 * time.Minute)
	for _, pane := range members {
		assert.Equal(t, 1, times(pane, "ship it"), pane)
		assert.Equal(t, 1, times(pane, "and tell me"), pane)
	}
}
