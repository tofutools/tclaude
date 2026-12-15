package agentd_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// Claude Code 2.1.212+ /fork copies the conversation into a NEW background
// session: a separate process the Claude Code daemon hosts, beside the
// original, which keeps working. The fork inherits the parent pane's
// environment (TCLAUDE_SESSION_ID included), so its hooks arrive under the
// parent's session row; and its transcript is a copy of the parent's, so it
// carries the very lineage marker the /remote-control handoff is accepted on.
// Adopted, it moved the agent onto the fork's conversation (conv advance,
// identity rotation, a /rename typed into the parent's pane), and the
// parent's own hooks were dropped as foreign from then on.
//
// A fork child is told apart by its process when the harness pid is known,
// else by the `derived-from` record (via "background") at its transcript's
// head. Its hooks are dropped like a foreign process's: the row, the agent
// and the fork's conv are all left as they were.

// assertAgentUntouchedByFork checks the agent kept its own conversation and
// identity, the row kept its status, and the fork's conv got nothing.
func assertAgentUntouchedByFork(t *testing.T, f *testharness.Flow, groupName, label, conv, status, fork string) {
	t.Helper()
	require.NotEmpty(t, fork, "the fork was created")
	members := f.ListGroupMembers(groupName)
	require.NotNil(t, findMember(members, conv),
		"the agent must remain a member under its own conv-id; got %+v", members)
	assert.Nil(t, findMember(members, fork), "the fork's conv must not become a member")

	agentState, err := db.AgentState(conv)
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateActive, agentState, "the agent stays active on its own conv")
	succ, err := db.GetConvSuccessor(conv)
	require.NoError(t, err)
	assert.Empty(t, succ, "no succession edge onto the fork: identity was not rotated")
	forkState, err := db.AgentState(fork)
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateNone, forkState, "the fork's conv is not enrolled")

	state, err := session.LoadSessionState(label)
	require.NoError(t, err)
	assert.Equal(t, conv, state.ConvID, "the session row keeps tracking the agent's own conv")
	assert.Equal(t, status, state.Status, "the fork's turn does not drive the parent's status")
	pending, err := db.GetSessionPendingConv(label)
	require.NoError(t, err)
	assert.NotEqual(t, fork, pending, "the fork is never recorded as a pending rotation")
}

func rowStatus(t *testing.T, label string) string {
	t.Helper()
	state, err := session.LoadSessionState(label)
	require.NoError(t, err)
	return state.Status
}

// setRowPID records the session row's harness pid, as the first hook of a
// recognised harness does.
func setRowPID(t *testing.T, label string, pid int) {
	t.Helper()
	state, err := session.LoadSessionState(label)
	require.NoError(t, err)
	state.PID = pid
	require.NoError(t, session.SaveSessionState(state))
}

// liveClaudeProcess starts a process whose executable is named "claude", so
// tclaude recognises it as a running Claude Code harness.
func liveClaudeProcess(t *testing.T) int {
	t.Helper()
	sleep, err := exec.LookPath("sleep")
	require.NoError(t, err)
	data, err := os.ReadFile(sleep)
	require.NoError(t, err)
	bin := filepath.Join(t.TempDir(), "claude")
	require.NoError(t, os.WriteFile(bin, data, 0o755))
	cmd := exec.Command(bin, "300")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

// Scenario: the agent runs /fork on a native Claude Code install, whose
// harness pid tclaude cannot read (its executable is named after its
// version), so the transcript decides.
func TestClaudeFork_ChildDoesNotTakeOverAgent(t *testing.T) {
	f := newFlow(t)
	g := setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	before := rowStatus(t, clearAgentLabel)

	fork := cc.Fork(cc.SessionID, session.HookAmbient{})

	assertAgentUntouchedByFork(t, f, g.Name, clearAgentLabel, clearAgentConv, before, fork)
}

// Scenario: the fork, a separate harness process, compacts. Its
// SessionStart(source=compact) is a transition by source, but it comes from
// another live harness than the row's (or, with no pid, from a background
// copy), so it must not be taken for the agent's own.
func TestClaudeFork_ChildCompactionIsNotAdopted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		knowPID bool
	}{{"harness pid known", true}, {"harness pid unknown", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFlow(t)
			g := setupClearedAgent(t, f)
			cc := f.World.CCs.GetByLabel(clearAgentLabel)
			require.NotNil(t, cc)
			amb := session.HookAmbient{}
			if tc.knowPID {
				setRowPID(t, clearAgentLabel, liveClaudeProcess(t))
				amb = session.HookAmbientWithHarnessPIDForTest(os.Getpid())
			}
			before := rowStatus(t, clearAgentLabel)

			fork := cc.Fork(cc.SessionID, amb)
			_ = session.DispatchHookEvent(context.Background(), session.HookCallbackInput{
				ConvID: fork, HookEventName: "SessionStart", Source: "compact", Cwd: cc.Cwd,
				TranscriptPath: filepath.Join(filepath.Dir(cc.JsonlPath), fork+".jsonl"),
			}, cc.SessionID, amb, io.Discard)

			assertAgentUntouchedByFork(t, f, g.Name, clearAgentLabel, clearAgentConv, before, fork)
		})
	}
}

// Scenario: another agent's fork runs in a spare that THIS agent's Claude
// Code daemon spawned, so its hooks carry this agent's TCLAUDE_SESSION_ID.
// Neither agent is touched.
func TestClaudeFork_OtherAgentsForkUnderThisEnvIsDropped(t *testing.T) {
	f := newFlow(t)
	g := setupClearedAgent(t, f)
	host := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, host)
	const otherConv, otherLabel = "07e40000-1111-2222-3333-666666666666", "spwn-other-001"
	f.HaveAliveSession(otherConv, otherLabel, "tclaude-spwn-other-001", f.World.HomeDir)
	f.HaveMember(clearGroup, otherConv)
	other := f.World.CCs.GetByLabel(otherLabel)
	require.NotNil(t, other)
	hostBefore, otherBefore := rowStatus(t, clearAgentLabel), rowStatus(t, otherLabel)

	fork := other.Fork(host.SessionID, session.HookAmbient{})

	assertAgentUntouchedByFork(t, f, g.Name, clearAgentLabel, clearAgentConv, hostBefore, fork)
	assertAgentUntouchedByFork(t, f, g.Name, otherLabel, otherConv, otherBefore, fork)
}

// Scenario: /branch, the in-process copy, reports SessionStart(source=fork)
// from the agent's own harness process. The agent follows its operator onto
// the branch, as across /resume.
func TestClaudeBranch_SameHarnessFollows(t *testing.T) {
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	const pid = 424242
	setRowPID(t, clearAgentLabel, pid)

	branch := cc.Branch(session.HookAmbientWithHarnessPIDForTest(pid))

	state, err := session.LoadSessionState(clearAgentLabel)
	require.NoError(t, err)
	assert.Equal(t, branch, state.ConvID, "the row follows the agent onto its branch")
	succ, err := db.GetConvSuccessor(clearAgentConv)
	require.NoError(t, err)
	assert.Equal(t, branch, succ, "the agent's identity moved onto the branch")
	agentState, err := db.AgentState(branch)
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateActive, agentState)
}

// Scenario: the /remote-control bridge handoff, an unannounced in-process
// rotation verified by transcript lineage, still carries the agent along.
func TestClaudeRemoteControlHandoff_StillFollows(t *testing.T) {
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)

	next := cc.RemoteControlHandoff()

	state, err := session.LoadSessionState(clearAgentLabel)
	require.NoError(t, err)
	assert.Equal(t, next, state.ConvID, "the row follows the handoff's conv")
	succ, err := db.GetConvSuccessor(clearAgentConv)
	require.NoError(t, err)
	assert.Equal(t, next, succ, "the agent's identity moved with the handoff")
}
