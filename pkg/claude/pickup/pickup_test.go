package pickup

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

func sampleList() agentwire.AWBPickupList {
	now := time.Now()
	return agentwire.AWBPickupList{Processes: []agentwire.AWBPickupProcess{
		{Process: "alpha", Workspace: "tcl", Configured: true, State: agentwire.AWBPickupStateStuck,
			Hint: "agent retired but the issue is still open",
			Dispatch: &agentwire.AWBPickupDispatch{IssueID: "tcl-1", Phase: "spawned", AgentID: "agt_1",
				CreatedAt: now.Add(-90 * time.Minute),
				Issue:     &agentwire.AWBPickupIssue{Status: "in_progress", Title: "Fix it"},
				Agent:     &agentwire.AWBPickupAgent{Exists: true, Name: "tcl-1", Retired: true}}},
		{Process: "beta", Workspace: "web", Configured: true, State: agentwire.AWBPickupStatePolling,
			LastPollAt: &now},
	}}
}

func TestRowForRendersLiveIssueAndAgent(t *testing.T) {
	list := sampleList()
	now := time.Now()
	r := rowFor(list.Processes[0], now)
	assert.Equal(t, "tcl-1", r.issue)
	assert.Equal(t, "in_progress", r.issueStatus)
	assert.Equal(t, "tcl-1", r.agent)
	assert.Equal(t, "retired", r.session)
	assert.Equal(t, "1h30m", r.since)

	idle := rowFor(list.Processes[1], now)
	assert.Equal(t, "-", idle.issue)
	assert.Equal(t, "polled 0s ago", idle.since)

	orphan := rowFor(agentwire.AWBPickupProcess{Process: "old", State: agentwire.AWBPickupStateOrphaned,
		Dispatch: &agentwire.AWBPickupDispatch{IssueID: "x-1", IssueError: "boom", CreatedAt: now}}, now)
	assert.Equal(t, "old (unconfigured)", orphan.process)
	assert.Equal(t, "unknown", orphan.issueStatus)
	assert.Equal(t, "AWB: boom", orphan.note)
}

func TestResetSummary(t *testing.T) {
	assert.Contains(t, resetSummary(agentwire.AWBPickupResetResponse{Process: "a"}), "nothing to reset")
	msg := resetSummary(agentwire.AWBPickupResetResponse{Process: "a", Reset: true,
		Dispatch: &agentwire.AWBPickupDispatch{IssueID: "tcl-1", Phase: "spawned", AgentID: "agt_1"}})
	assert.Contains(t, msg, "released issue tcl-1")
	assert.Contains(t, msg, "agt_1 was not touched")
}

func runCmd(t *testing.T, m tea.Model, cmd tea.Cmd) tea.Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	m, _ = m.Update(cmd())
	return m
}

func key(s string) tea.KeyPressMsg {
	if s == "down" {
		return tea.KeyPressMsg{Code: tea.KeyDown}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

func TestWatchResetConfirmsAndPinsIssue(t *testing.T) {
	list := sampleList()
	var resetCalls []resetTarget
	fetch := func() (agentwire.AWBPickupList, error) { return list, nil }
	reset := func(process, issueID string) (agentwire.AWBPickupResetResponse, error) {
		resetCalls = append(resetCalls, resetTarget{process, issueID})
		return agentwire.AWBPickupResetResponse{Process: process, Reset: true,
			Dispatch: &agentwire.AWBPickupDispatch{IssueID: issueID, Phase: "spawned"}}, nil
	}
	var m tea.Model = newWatchModel(fetch, reset, time.Second, newWatchStyles(""))
	m = runCmd(t, m, m.Init())
	view := m.View().Content
	assert.Contains(t, view, "alpha")
	assert.Contains(t, view, "Fix it", "the selected process shows its issue title")

	// Cancel first: any key other than y aborts.
	m, _ = m.Update(key("r"))
	assert.Contains(t, m.View().Content, "Reset alpha and release issue tcl-1?")
	m, _ = m.Update(key("n"))
	assert.Empty(t, resetCalls)

	m, _ = m.Update(key("r"))
	// A refresh landing while the prompt is up must not change the target.
	list.Processes[0].Dispatch.IssueID = "tcl-2"
	m, _ = m.Update(statusMsg{list: list})
	m, cmd := m.Update(key("y"))
	require.NotNil(t, cmd)
	m = runCmd(t, m, cmd)
	require.Len(t, resetCalls, 1)
	assert.Equal(t, resetTarget{"alpha", "tcl-1"}, resetCalls[0])
	assert.Contains(t, m.View().Content, "released issue tcl-1")
}

func TestWatchResetOnIdleProcessIsRefusedLocally(t *testing.T) {
	list := sampleList()
	called := false
	var m tea.Model = newWatchModel(
		func() (agentwire.AWBPickupList, error) { return list, nil },
		func(string, string) (agentwire.AWBPickupResetResponse, error) {
			called = true
			return agentwire.AWBPickupResetResponse{}, nil
		}, time.Second, newWatchStyles(""))
	m = runCmd(t, m, m.Init())
	m, _ = m.Update(key("down"))
	m, cmd := m.Update(key("r"))
	assert.Nil(t, cmd)
	assert.False(t, called)
	assert.Contains(t, m.View().Content, "nothing to reset")
}

func TestWatchShowsFetchError(t *testing.T) {
	var m tea.Model = newWatchModel(
		func() (agentwire.AWBPickupList, error) { return agentwire.AWBPickupList{}, errors.New("daemon down") },
		nil, time.Second, newWatchStyles(""))
	m = runCmd(t, m, m.Init())
	assert.True(t, strings.Contains(m.View().Content, "daemon down"))
}

func TestWatchManualRefreshDoesNotStackTimers(t *testing.T) {
	fetches := 0
	var m tea.Model = newWatchModel(func() (agentwire.AWBPickupList, error) {
		fetches++
		return sampleList(), nil
	}, nil, time.Second, newWatchStyles(""))
	m = runCmd(t, m, m.Init()) // first fetch; starts chain 1
	staleTick := tickMsg{gen: m.(watchModel).tickGen}
	m, cmd := m.Update(key("g")) // manual refresh
	m = runCmd(t, m, cmd)        // its result starts chain 2
	require.Equal(t, 2, fetches)

	m, cmd = m.Update(staleTick)
	assert.Nil(t, cmd, "the superseded chain's tick must not fetch or reschedule")
	m, cmd = m.Update(tickMsg{gen: m.(watchModel).tickGen})
	require.NotNil(t, cmd, "the current chain's tick fetches")
	runCmd(t, m, cmd)
	assert.Equal(t, 3, fetches)
}
