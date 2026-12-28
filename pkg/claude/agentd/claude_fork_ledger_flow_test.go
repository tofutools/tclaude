package agentd_test

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// A Claude Code /fork leaves a background session running beside the agent,
// in its own process. The fork's hooks never drive the agent's own row (see
// claude_fork_flow_test.go); they keep the agent's fork ledger instead, which
// the dashboard shows as a ⑂ badge. Only a fork at work keeps the agent from
// reading as idle.

// forkHook fires one of the fork's own hooks: its conv and transcript, under
// envSessionID, the session whose environment the fork inherited.
func forkHook(t *testing.T, cc *testharness.CCSim, envSessionID, fork, event string, amb session.HookAmbient) {
	t.Helper()
	_ = session.DispatchHookEvent(context.Background(), session.HookCallbackInput{
		ConvID: fork, HookEventName: event, Cwd: cc.Cwd,
		TranscriptPath: filepath.Join(filepath.Dir(cc.JsonlPath), fork+".jsonl"),
	}, envSessionID, amb, io.Discard)
}

func clearAgentMember(t *testing.T, conv string) *dashMember {
	t.Helper()
	m := findDashMember(fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest()), clearGroup, conv)
	require.NotNil(t, m, "agent %s missing from group %s", conv, clearGroup)
	return m
}

func TestClaudeFork_LedgerFollowsTheForksOwnHooks(t *testing.T) {
	t.Cleanup(agentd.ResetBgShellReconcileCacheForTest)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	none := session.HookAmbient{}

	// The agent finishes its own turn; then it forks. The fork's first turn
	// runs and ends (CCSim.Fork), so it is listed, idle, and does not keep
	// the agent busy.
	dispatchHook(t, cc, session.HookCallbackInput{ConvID: clearAgentConv, HookEventName: "Stop"}, none)
	fork := cc.Fork(cc.SessionID, none)
	require.NotEmpty(t, fork)
	m := clearAgentMember(t, clearAgentConv)
	require.Len(t, m.State.Forks, 1, "the fork is listed on its parent")
	assert.Equal(t, "proj-3b ⑂ Reply with just the word FORK-OK.", m.State.Forks[0].Name,
		"named as Claude Code names it")
	assert.Equal(t, db.ForkIdle, m.State.Forks[0].Status)
	assert.Zero(t, m.State.ForkWorkingCount)
	assert.Equal(t, session.StatusIdle, m.State.Status, "an idle fork does not keep its parent busy")

	// The operator gives the fork more work: it is at work, and the agent
	// reads as waiting on it.
	forkHook(t, cc, cc.SessionID, fork, "UserPromptSubmit", none)
	forkHook(t, cc, cc.SessionID, fork, "PreToolUse", none)
	m = clearAgentMember(t, clearAgentConv)
	require.Len(t, m.State.Forks, 1)
	assert.Equal(t, db.ForkWorking, m.State.Forks[0].Status)
	assert.Equal(t, 1, m.State.ForkWorkingCount)
	assert.Equal(t, session.StatusMainAgentIdle, m.State.Status, "a working fork holds its parent")
	assert.Equal(t, "1 fork running", m.State.StatusDetail)

	// Its turn ends: idle again, and so is the agent.
	forkHook(t, cc, cc.SessionID, fork, "Stop", none)
	m = clearAgentMember(t, clearAgentConv)
	require.Len(t, m.State.Forks, 1)
	assert.Equal(t, db.ForkIdle, m.State.Forks[0].Status)
	assert.Equal(t, session.StatusIdle, m.State.Status)

	// It is stopped: gone from the ledger.
	forkHook(t, cc, cc.SessionID, fork, "SessionEnd", none)
	assert.Empty(t, clearAgentMember(t, clearAgentConv).State.Forks)
}

// Scenario: another agent's fork reports under THIS agent's environment (the
// spare that hosts it was spawned by this agent's Claude Code daemon). It is
// listed on the agent it was forked from, which its transcript names.
func TestClaudeFork_ListedOnTheAgentItWasForkedFrom(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	setupClearedAgent(t, f)
	host := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, host)
	const otherConv, otherLabel = "07e40000-1111-2222-3333-666666666666", "spwn-other-001"
	f.HaveAliveSession(otherConv, otherLabel, "tclaude-spwn-other-001", f.World.HomeDir)
	f.HaveMember(clearGroup, otherConv)
	other := f.World.CCs.GetByLabel(otherLabel)
	require.NotNil(t, other)

	fork := other.Fork(host.SessionID, session.HookAmbient{})
	require.NotEmpty(t, fork)

	assert.Empty(t, clearAgentMember(t, clearAgentConv).State.Forks,
		"not on the agent whose environment it carries")
	assert.Len(t, clearAgentMember(t, otherConv).State.Forks, 1, "on the agent it was forked from")
}

// Scenario: the fork's process is killed, so no SessionEnd ever arrives. The
// dashboard's reconcile drops it once its recorded process is gone.
func TestClaudeFork_KilledForkLeavesTheLedger(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)

	sleep := exec.Command("sleep", "300")
	require.NoError(t, sleep.Start())
	t.Cleanup(func() { _ = sleep.Process.Kill(); _ = sleep.Wait() })
	fork := cc.Fork(cc.SessionID, session.HookAmbient{})
	require.NotEmpty(t, fork)
	forkHook(t, cc, cc.SessionID, fork, "UserPromptSubmit", session.HookAmbientWithHarnessPIDForTest(sleep.Process.Pid))
	require.Len(t, clearAgentMember(t, clearAgentConv).State.Forks, 1)

	require.NoError(t, sleep.Process.Kill())
	_ = sleep.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for len(clearAgentMember(t, clearAgentConv).State.Forks) != 0 {
		require.True(t, time.Now().Before(deadline), "a killed fork must leave the ledger")
		time.Sleep(20 * time.Millisecond)
	}
	row, err := db.LoadSession(clearAgentLabel)
	require.NoError(t, err)
	assert.Empty(t, row.ForksJSON, "the reconcile prunes storage too")
}

// Scenario: the fork /clears. Claude Code ends its old conv (SessionEnd,
// reason clear) and starts a fresh one with no derived-from record; the
// fork stays listed, under its new conv, known by its process.
func TestClaudeFork_ForkClearKeepsItListed(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	amb := session.HookAmbientWithHarnessPIDForTest(liveClaudeProcess(t))
	setRowPID(t, clearAgentLabel, liveClaudeProcess(t))

	fork := cc.Fork(cc.SessionID, amb)
	require.NotEmpty(t, fork)
	require.Len(t, clearAgentMember(t, clearAgentConv).State.Forks, 1)

	_ = session.DispatchHookEvent(context.Background(), session.HookCallbackInput{
		ConvID: fork, HookEventName: "SessionEnd", Reason: "clear", Cwd: cc.Cwd,
	}, cc.SessionID, amb, io.Discard)
	const cleared = "f0c1ea00-1111-2222-3333-888888888888"
	forkHook(t, cc, cc.SessionID, cleared, "SessionStart", amb)
	forkHook(t, cc, cc.SessionID, cleared, "UserPromptSubmit", amb)

	m := clearAgentMember(t, clearAgentConv)
	require.Len(t, m.State.Forks, 1, "the fork is still listed after its /clear")
	assert.Equal(t, db.ForkWorking, m.State.Forks[0].Status)
	row, err := db.LoadSession(clearAgentLabel)
	require.NoError(t, err)
	assert.Contains(t, row.ForksJSON, cleared, "listed under its new conv")
}

// Scenario: the agent /clears after forking, so the fork's derived-from conv
// no longer names its row. The fork's later events still reach it: a fork
// that stopped working must not hold the agent busy.
func TestClaudeFork_ParentClearKeepsFollowingTheFork(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	none := session.HookAmbient{}

	fork := cc.Fork(cc.SessionID, none)
	require.NotEmpty(t, fork)
	forkHook(t, cc, cc.SessionID, fork, "UserPromptSubmit", none)
	newConv := f.Clear(clearAgentLabel).NewConv
	require.NotEqual(t, clearAgentConv, newConv)

	forkHook(t, cc, cc.SessionID, fork, "Stop", none)
	m := clearAgentMember(t, newConv)
	require.Len(t, m.State.Forks, 1)
	assert.Equal(t, db.ForkIdle, m.State.Forks[0].Status, "the fork's Stop reached the agent after its /clear")
	forkHook(t, cc, cc.SessionID, fork, "SessionEnd", none)
	assert.Empty(t, clearAgentMember(t, newConv).State.Forks)
}
