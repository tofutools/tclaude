package agentd_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
)

// The snapshot says since when an agent waits in its terminal, and only while it does.
func TestDashboardSnapshot_SaysSinceWhenAnAgentWaits(t *testing.T) {
	const conv = "awaiting-since-conv"
	f := newFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f.HaveGroup("alpha")
	f.HaveConvWithTitle(conv, "worker")
	f.HaveMember("alpha", conv)
	f.HaveAliveSession(conv, "awaiting-since", "tmux-awaiting-since", f.TestCwd("worker"))
	since := func(status string) string {
		t.Helper()
		f.SetSessionStatus(conv, status)
		snap := fetchSnapshotOnly(t, agentd.BuildDashboardHandlerForTest())
		require.Len(t, snap.Agents, 1)
		require.Equal(t, status, snap.Agents[0].State.Status)
		require.Equal(t, snap.Agents[0].State.AwaitingSince, findDashMember(snap, "alpha", conv).State.AwaitingSince)
		return snap.Agents[0].State.AwaitingSince
	}
	assert.Empty(t, since("working"))
	began := time.Now().Truncate(time.Second)
	first := since("awaiting_permission")
	at, err := time.Parse(time.RFC3339, first)
	require.NoError(t, err)
	assert.False(t, at.Before(began), first)
	assert.False(t, at.After(time.Now()), first)
	assert.Equal(t, first, since("awaiting_input"), "it waits still")
	assert.Empty(t, since("working"))

	// Who died while it waited is not waiting.
	since("awaiting_input")
	f.World.Tmux.KillBySignalForTest("tmux-awaiting-since")
	snap := fetchSnapshotOnly(t, agentd.BuildDashboardHandlerForTest())
	assert.Equal(t, "exited", snap.Agents[0].State.Status)
	assert.Empty(t, snap.Agents[0].State.AwaitingSince)
}
