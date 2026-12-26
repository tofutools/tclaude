package agentd_test

import (
	"bufio"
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

// harnessStandInEnv makes the test binary, re-executed, a do-nothing process
// that lives until its stdin closes (see TestMain).
const harnessStandInEnv = "TCLAUDE_AGENTD_TEST_HARNESS_STANDIN"

// harnessStandInUp is the line that the stand-in prints first.
const harnessStandInUp = "stand-in up"

// liveClaudeProcess starts a live process whose executable is named
// "claude", so it reads as a running Claude Code harness. It is this test
// binary, hard-linked (or copied) under that name and re-executed as a
// stand-in: a copy of a system binary such as /bin/sleep is killed at exec on
// macOS and left as a <defunct> zombie, which still answers signal 0.
//
// It waits for the stand-in's first line: on a busy Linux machine /proc has the name and
// the executable from before the exec for some milliseconds after Start has returned.
func liveClaudeProcess(t *testing.T) int {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	bin := filepath.Join(t.TempDir(), "claude")
	if os.Link(self, bin) != nil {
		data, err := os.ReadFile(self)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(bin, data, 0o755))
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), harnessStandInEnv+"=1")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	up, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err, "the stand-in must say that it is up")
	require.Equal(t, harnessStandInUp+"\n", up)
	pid := cmd.Process.Pid
	name := session.GetProcessName(pid)
	require.True(t, session.IsProcessAlive(pid) && session.IsHarnessProcessAt(pid, name),
		"the fixture must read as a live harness: alive=%v name=%q exe=%q",
		session.IsProcessAlive(pid), name, session.GetProcessExePath(pid))
	return pid
}

// Scenario: the agent runs /fork and the hook carries no harness pid (pid 0,
// unknown), so the transcript decides.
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

func dispatchHook(t *testing.T, cc *testharness.CCSim, in session.HookCallbackInput, amb session.HookAmbient) {
	t.Helper()
	if in.Cwd == "" {
		in.Cwd = cc.Cwd
	}
	_ = session.DispatchHookEvent(context.Background(), in, cc.SessionID, amb, io.Discard)
}

// Scenario: the fork, its own process, /clears onto a fresh conversation.
// The new transcript has no derived-from record and no lineage marker; only
// its process gives it away.
func TestClaudeFork_ChildClearCaughtByProcess(t *testing.T) {
	f := newFlow(t)
	g := setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	setRowPID(t, clearAgentLabel, liveClaudeProcess(t))
	before := rowStatus(t, clearAgentLabel)

	const forkClear = "f0c1ea00-1111-2222-3333-777777777777"
	dispatchHook(t, cc, session.HookCallbackInput{ConvID: forkClear, HookEventName: "SessionStart", Source: "clear"},
		session.HookAmbientWithHarnessPIDForTest(os.Getpid()))
	dispatchHook(t, cc, session.HookCallbackInput{ConvID: forkClear, HookEventName: "UserPromptSubmit"},
		session.HookAmbientWithHarnessPIDForTest(os.Getpid()))

	assertAgentUntouchedByFork(t, f, g.Name, clearAgentLabel, clearAgentConv, before, forkClear)
}

// Scenario: the row's recorded pid is no live harness (the pane shell
// before the first correction, or a harness that has since exited), and the
// agent's /clear arrives from its harness. The process rule needs proof on
// both sides, so the /clear is followed as always.
func TestClaudeClear_FollowedWhenRowPIDIsNoLiveHarness(t *testing.T) {
	for _, tc := range []struct {
		name string
		pid  func(t *testing.T) int
	}{
		{"not a harness", func(*testing.T) int { return os.Getpid() }},
		{"exited", func(t *testing.T) int {
			cmd := exec.Command("true")
			require.NoError(t, cmd.Run())
			return cmd.Process.Pid
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFlow(t)
			setupClearedAgent(t, f)
			cc := f.World.CCs.GetByLabel(clearAgentLabel)
			require.NotNil(t, cc)
			setRowPID(t, clearAgentLabel, tc.pid(t))

			const next = "c1ea0001-1111-2222-3333-888888888888"
			dispatchHook(t, cc, session.HookCallbackInput{ConvID: next, HookEventName: "SessionStart", Source: "clear"},
				session.HookAmbientWithHarnessPIDForTest(liveClaudeProcess(t)))

			state, err := session.LoadSessionState(clearAgentLabel)
			require.NoError(t, err)
			assert.Equal(t, next, state.ConvID, "the agent's /clear is followed")
		})
	}
}

// Scenario: the fork compacts. Its PostCompact carries the fork's conv and
// must not reach the parent's row (the exemption PostCompact has for a
// rotated conv is for the agent's own compaction).
func TestClaudeFork_ChildPostCompactLeavesParentAlone(t *testing.T) {
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	fork := cc.Fork(cc.SessionID, session.HookAmbient{})
	require.NotEmpty(t, fork)
	before, err := session.LoadSessionState(clearAgentLabel)
	require.NoError(t, err)

	dispatchHook(t, cc, session.HookCallbackInput{ConvID: fork, HookEventName: "PostCompact", Trigger: "auto",
		TranscriptPath: filepath.Join(filepath.Dir(cc.JsonlPath), fork+".jsonl")}, session.HookAmbient{})

	after, err := session.LoadSessionState(clearAgentLabel)
	require.NoError(t, err)
	assert.Equal(t, before.LastHook, after.LastHook, "the fork's PostCompact does not stamp the parent's last hook")
	assert.Equal(t, before.Status, after.Status)
	assert.Equal(t, clearAgentConv, after.ConvID)
}

// Scenario: the agent itself /resumes a conversation that began as a
// background copy (a fork it made earlier). With no pid to compare, the
// derived-from record must not refuse its own switch.
func TestClaudeResume_OntoAnEarlierForkIsFollowed(t *testing.T) {
	f := newFlow(t)
	setupClearedAgent(t, f)
	cc := f.World.CCs.GetByLabel(clearAgentLabel)
	require.NotNil(t, cc)
	fork := cc.Fork(cc.SessionID, session.HookAmbient{})
	require.NotEmpty(t, fork)
	transcript := filepath.Join(filepath.Dir(cc.JsonlPath), fork+".jsonl")

	dispatchHook(t, cc, session.HookCallbackInput{ConvID: fork, HookEventName: "SessionStart", Source: "resume",
		TranscriptPath: transcript}, session.HookAmbient{})
	dispatchHook(t, cc, session.HookCallbackInput{ConvID: fork, HookEventName: "UserPromptSubmit",
		TranscriptPath: transcript}, session.HookAmbient{})

	state, err := session.LoadSessionState(clearAgentLabel)
	require.NoError(t, err)
	assert.Equal(t, fork, state.ConvID, "the agent's own /resume is followed")
	assert.Equal(t, session.StatusWorking, state.Status, "and its later hooks are processed")
}
