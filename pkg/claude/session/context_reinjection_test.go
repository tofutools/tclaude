package session

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/hookevents"
	"github.com/tofutools/tclaude/pkg/claude/startupctx"
)

func composeForTest(t *testing.T, boundary startupctx.Boundary) string {
	t.Helper()
	agentID, err := db.AgentIDForConv("conv-1")
	require.NoError(t, err)
	r, err := startupctx.ComposeReinjection(agentID, boundary)
	require.NoError(t, err)
	return r.Body
}

// reinjectionFixture is a spawned-looking agent: a session row, an actor, a
// spawn group with startup context, and a startup snapshot.
func reinjectionFixture(t *testing.T) (agentID string, groupID int64) {
	t.Helper()
	groupID = standingOrderFixture(t, harness.DefaultName)
	_, err := db.SetAgentGroupDefaultContext("tclaude", "Use git worktrees and PRs.")
	require.NoError(t, err)
	agentID, err = db.AgentIDForConv("conv-1")
	require.NoError(t, err)
	require.NoError(t, db.UpsertAgentStartupSnapshot(db.AgentStartupSnapshot{
		AgentID:             agentID,
		SpawnGroupID:        groupID,
		IncludeGroupContext: true,
		ProfileContext:      "You are a careful reviewer.",
		BriefMessageID:      4242,
	}))
	return agentID, groupID
}

func reinjectedMessages(t *testing.T) []*db.AgentMessage {
	t.Helper()
	msgs, err := db.ListAgentMessagesForConv("conv-1", 50)
	require.NoError(t, err)
	var out []*db.AgentMessage
	for _, m := range msgs {
		if db.IsReinjectedContextSubject(m.Subject) {
			out = append(out, m)
		}
	}
	return out
}

func TestContextReinjection_CompactQueuesIdentityContextsAndBriefPointer(t *testing.T) {
	reinjectionFixture(t)

	var buf bytes.Buffer
	require.NoError(t, DispatchHookEvent(context.Background(),
		sessionStart("compact"), "sess-1", LocalHookAmbient(), &buf))

	msgs := reinjectedMessages(t)
	require.Len(t, msgs, 1)
	body := msgs[0].Body
	assert.Contains(t, body, "Your context was compacted")
	assert.Contains(t, body, `in group "tclaude"`)
	assert.Contains(t, body, "(role: worker)")
	assert.Contains(t, body, "Use git worktrees and PRs.")
	assert.Contains(t, body, "You are a careful reviewer.")
	assert.Contains(t, body, "inbox message #4242")
	assert.NotContains(t, body, "Your task brief:", "the brief is referenced, never re-pasted")
}

func TestContextReinjection_GroupContextIsReadLive(t *testing.T) {
	reinjectionFixture(t)
	_, err := db.SetAgentGroupDefaultContext("tclaude", "Edited after spawn.")
	require.NoError(t, err)

	QueueContextReinjection(sessionStart("compact"), "sess-1")

	msgs := reinjectedMessages(t)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "Edited after spawn.")
	assert.NotContains(t, msgs[0].Body, "Use git worktrees and PRs.")
}

func TestContextReinjection_ClearIsIdentityOnly(t *testing.T) {
	reinjectionFixture(t)

	QueueContextReinjection(sessionStart("clear"), "sess-1")

	msgs := reinjectedMessages(t)
	require.Len(t, msgs, 1)
	body := msgs[0].Body
	assert.Contains(t, body, "Your conversation was cleared")
	assert.Contains(t, body, `in group "tclaude"`)
	assert.NotContains(t, body, "Use git worktrees and PRs.")
	assert.NotContains(t, body, "You are a careful reviewer.")
	assert.NotContains(t, body, "#4242")
}

func TestContextReinjection_PostCompactAndSessionStartQueueOnce(t *testing.T) {
	reinjectionFixture(t)

	QueueContextReinjection(HookCallbackInput{HookEventName: "PostCompact", ConvID: "conv-1"}, "sess-1")
	QueueContextReinjection(sessionStart("compact"), "sess-1")
	assert.Len(t, reinjectedMessages(t), 1)

	// A /clear right after is a different boundary and is not swallowed.
	QueueContextReinjection(sessionStart("clear"), "sess-1")
	assert.Len(t, reinjectedMessages(t), 2)
}

func TestContextReinjection_SpawnGroupLeftFallsBackToOldestJoined(t *testing.T) {
	_, spawnGroup := reinjectionFixture(t)
	older, err := db.CreateAgentGroup("older", "")
	require.NoError(t, err)
	_, err = db.SetAgentGroupDefaultContext("older", "Older group rules.")
	require.NoError(t, err)
	newer, err := db.CreateAgentGroup("newer", "")
	require.NoError(t, err)
	_, err = db.SetAgentGroupDefaultContext("newer", "Newer group rules.")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: older, ConvID: "conv-1"}))
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: newer, ConvID: "conv-1"}))

	// Still in the spawn group: its context wins, the others are named.
	QueueContextReinjection(sessionStart("compact"), "sess-1")
	msgs := reinjectedMessages(t)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "Use git worktrees and PRs.")
	assert.Contains(t, msgs[0].Body, `Also a member of: "older", "newer"`)

	// Left the spawn group: the oldest-joined remaining group takes over.
	require.NoError(t, db.RemoveAgentGroupMember(spawnGroup, "conv-1"))
	composed := composeForTest(t, startupctx.BoundaryCompact)
	assert.Contains(t, composed, "Older group rules.")
	assert.Contains(t, composed, `in group "older"`)
	assert.NotContains(t, composed, "Newer group rules.")
}

func TestContextReinjection_RespectsGroupContextOptOut(t *testing.T) {
	agentID, groupID := reinjectionFixture(t)
	require.NoError(t, db.UpsertAgentStartupSnapshot(db.AgentStartupSnapshot{
		AgentID: agentID, SpawnGroupID: groupID, IncludeGroupContext: false,
	}))

	assert.NotContains(t, composeForTest(t, startupctx.BoundaryCompact), "Use git worktrees and PRs.")
}

func TestContextReinjection_IgnoresSubagentAndForeignConv(t *testing.T) {
	reinjectionFixture(t)

	sub := sessionStart("compact")
	sub.AgentID = "subagent-1"
	QueueContextReinjection(sub, "sess-1")
	foreign := sessionStart("compact")
	foreign.ConvID = "conv-other"
	QueueContextReinjection(foreign, "sess-1")
	QueueContextReinjection(sessionStart("startup"), "sess-1")

	assert.Empty(t, reinjectedMessages(t))
}

func TestContextReinjection_PeerReusingSubjectDoesNotSuppress(t *testing.T) {
	reinjectionFixture(t)
	_, _, err := db.EnsureAgentForConv("conv-peer", "test")
	require.NoError(t, err)
	_, err = db.InsertAgentMessage(&db.AgentMessage{
		FromConv: "conv-peer", ToConv: "conv-1", ToRecipients: []string{"conv-1"},
		Subject: db.ReinjectedAfterCompactSubject, Body: "spoof",
	})
	require.NoError(t, err)

	QueueContextReinjection(sessionStart("compact"), "sess-1")

	assert.Len(t, reinjectedMessages(t), 2, "the real re-injection is still queued")
}

func TestContextReinjection_GroupModeIdentityAndOff(t *testing.T) {
	reinjectionFixture(t)

	_, err := db.SetAgentGroupReinjectAfterCompact("tclaude", db.ReinjectIdentity)
	require.NoError(t, err)
	body := composeForTest(t, startupctx.BoundaryCompact)
	assert.Contains(t, body, `in group "tclaude"`)
	assert.NotContains(t, body, "Use git worktrees and PRs.")
	assert.NotContains(t, body, "You are a careful reviewer.")
	assert.NotContains(t, body, "#4242")

	_, err = db.SetAgentGroupReinjectAfterCompact("tclaude", db.ReinjectOff)
	require.NoError(t, err)
	QueueContextReinjection(sessionStart("compact"), "sess-1")
	QueueContextReinjection(sessionStart("clear"), "sess-1")
	assert.Empty(t, reinjectedMessages(t))
}

// claudeTranscriptFixture gives the fixture session a launch directory and
// returns the main-thread transcript Claude Code would be appending to.
func claudeTranscriptFixture(t *testing.T) string {
	t.Helper()
	state, err := LoadSessionState("sess-1")
	require.NoError(t, err)
	state.Cwd = filepath.Join(t.TempDir(), "repo")
	require.NoError(t, SaveSessionState(state))
	path := filepath.Join(convops.GetClaudeProjectPath(state.Cwd), "conv-1.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(`{"type":"user"}`+"\n"), 0o644))
	recordFollowerFacts(t, "conv-1", path)
	return path
}

// appendCompactBoundary appends the main thread's compact boundary and lets
// the follower catch up with it.
func appendCompactBoundary(t *testing.T, path string) {
	t.Helper()
	appendTranscriptLine(t, path, `{"type":"system","subtype":"compact_boundary"}`)
	recordFollowerFacts(t, strings.TrimSuffix(filepath.Base(path), ".jsonl"), path)
}

// appendTranscriptLine appends a record the follower has not seen yet.
func appendTranscriptLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(line + "\n")
	require.NoError(t, err)
}

func fireHook(t *testing.T, input HookCallbackInput) {
	t.Helper()
	input.ConvID = "conv-1"
	var buf bytes.Buffer
	require.NoError(t, DispatchHookEvent(context.Background(), input, "sess-1", LocalHookAmbient(), &buf))
}

// autoCompactionHooks is what Claude Code 2.1.314 fires for an automatic
// compaction, in order. A subagent's compaction fires exactly these too, with
// the main session_id and no agent_id: nothing in them says whose it was.
func autoCompactionHooks(t *testing.T) {
	t.Helper()
	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "auto"})
	fireHook(t, HookCallbackInput{HookEventName: "SessionStart", Source: "compact"})
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "auto"})
}

func TestContextReinjection_SubagentCompactionDoesNotReachMainAgent(t *testing.T) {
	reinjectionFixture(t)
	claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1", AgentType: "general-purpose"})
	autoCompactionHooks(t)
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStop", AgentID: "sub-1", AgentType: "general-purpose"})
	fireHook(t, HookCallbackInput{HookEventName: "PostToolUse", ToolName: "Agent"})

	assert.Empty(t, reinjectedMessages(t))
}

func TestContextReinjection_MainCompactionBesideSubagentQueuesAtNextMainHook(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)
	assert.Empty(t, reinjectedMessages(t), "the hooks alone cannot say whose compaction this was")
	appendCompactBoundary(t, transcript)

	// A subagent's own activity is no evidence about the main thread.
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read", AgentID: "sub-1"})
	assert.Empty(t, reinjectedMessages(t))

	fireHook(t, HookCallbackInput{HookEventName: "UserPromptSubmit", Prompt: "next"})
	assert.Empty(t, reinjectedMessages(t), "a prompt does not prove the compaction finished")

	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})
	assert.Len(t, reinjectedMessages(t), 1)
}

func TestContextReinjection_ForeignHookDoesNotSettleAHold(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)
	appendCompactBoundary(t, transcript)

	QueueContextReinjection(HookCallbackInput{HookEventName: "Stop", ConvID: "conv-child"}, "sess-1")
	assert.Empty(t, reinjectedMessages(t))

	fireHook(t, HookCallbackInput{HookEventName: "Stop"})
	assert.Len(t, reinjectedMessages(t), 1)
}

func TestContextReinjection_ManualCompactBesideSubagentQueuesOnce(t *testing.T) {
	reinjectionFixture(t)
	claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	fireHook(t, HookCallbackInput{HookEventName: "SessionStart", Source: "compact"})
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "manual"})
	assert.Len(t, reinjectedMessages(t), 1)

	held, err := db.PeekHeldContextReinjection("sess-1")
	require.NoError(t, err)
	assert.Nil(t, held, "the manual compaction answered the hold")
}

func TestContextReinjection_UnreadableTranscriptStillQueues(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)
	require.NoError(t, os.Remove(transcript))
	require.NoError(t, db.DeleteConvTranscriptFacts("conv-1")) // the follower forgets a deleted transcript

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)

	assert.Len(t, reinjectedMessages(t), 1, "a spurious reminder beats a lost briefing")
}

func TestContextReinjection_TranscriptLostWhileHeldStillQueues(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)
	require.NoError(t, os.Remove(transcript))
	require.NoError(t, db.DeleteConvTranscriptFacts("conv-1")) // the follower forgets a deleted transcript
	fireHook(t, HookCallbackInput{HookEventName: "Stop"})

	assert.Len(t, reinjectedMessages(t), 1)
}

func TestContextReinjection_SubagentCompactionKeepsTheSubagentLedger(t *testing.T) {
	reinjectionFixture(t)
	claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)

	state, err := LoadSessionState("sess-1")
	require.NoError(t, err)
	assert.True(t, state.Subagents.Has("sub-1"))
}

func TestContextReinjection_OtherHarnessesStillResetTheLedgerOnCompact(t *testing.T) {
	standingOrderFixture(t, "codex")

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	fireHook(t, HookCallbackInput{HookEventName: "SessionStart", Source: "compact"})

	state, err := LoadSessionState("sess-1")
	require.NoError(t, err)
	assert.False(t, state.Subagents.Has("sub-1"))
}

// subagentCompactionFixture is a Claude agent with a subagent running, a main
// context well below the pre-compact guard's floor, and a nudge already sent.
func subagentCompactionFixture(t *testing.T) (transcript string) {
	t.Helper()
	reinjectionFixture(t)
	transcript = claudeTranscriptFixture(t)
	cfg := config.DefaultConfig()
	cfg.PreCompactGuard = &config.PreCompactGuardConfig{Enabled: true}
	require.NoError(t, config.Save(cfg))
	require.NoError(t, db.UpdateContextSnapshot("sess-1", 20, 1, 0, 1_000_000))
	require.NoError(t, db.SetNudgedPct("sess-1", 15))
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	return transcript
}

func assertMainContext(t *testing.T, wantPct, wantNudged float64) {
	t.Helper()
	snap, err := db.GetContextSnapshot("sess-1")
	require.NoError(t, err)
	assert.Equal(t, wantPct, snap.ContextPct)
	nudged, err := db.GetNudgedPct("sess-1")
	require.NoError(t, err)
	assert.Equal(t, wantNudged, nudged)
}

func TestPreCompactGuard_RefusesTheMainThreadAlone(t *testing.T) {
	subagentCompactionFixture(t)
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStop", AgentID: "sub-1"})

	out := dispatch(t, HookCallbackInput{HookEventName: "PreCompact", ConvID: "conv-1", Trigger: "auto"})

	assert.Contains(t, out, `"decision":"block"`)
}

func TestPreCompactGuard_DoesNotJudgeASubagentByTheMainContext(t *testing.T) {
	subagentCompactionFixture(t)

	out := dispatch(t, HookCallbackInput{HookEventName: "PreCompact", ConvID: "conv-1", Trigger: "auto"})

	assert.NotContains(t, out, "block")
}

func TestSubagentCompaction_LeavesTheMainSessionAlone(t *testing.T) {
	subagentCompactionFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "auto"})
	state, err := LoadSessionState("sess-1")
	require.NoError(t, err)
	assert.NotEqual(t, "compacting", state.StatusDetail)

	fireHook(t, HookCallbackInput{HookEventName: "SessionStart", Source: "compact"})
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "auto"})
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})

	assertMainContext(t, 20, 15)
}

func TestMainCompactionBesideSubagent_ResetsOnceProven(t *testing.T) {
	transcript := subagentCompactionFixture(t)

	autoCompactionHooks(t)
	assertMainContext(t, 20, 15)

	appendCompactBoundary(t, transcript)
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})

	assertMainContext(t, 0, 0)
}

func TestManualCompactBesideSubagent_ResetsAtOnce(t *testing.T) {
	subagentCompactionFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "manual"})
	fireHook(t, HookCallbackInput{HookEventName: "SessionStart", Source: "compact"})
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "manual"})

	assertMainContext(t, 0, 0)
}

func standingOrderMessages(t *testing.T) []*db.AgentMessage {
	t.Helper()
	msgs, err := db.ListAgentMessagesForConv("conv-1", 50)
	require.NoError(t, err)
	var out []*db.AgentMessage
	for _, m := range msgs {
		if strings.HasPrefix(m.Subject, "[standing-order:") {
			out = append(out, m)
		}
	}
	return out
}

func TestSubagentCompaction_FiresNoCompactStandingOrder(t *testing.T) {
	_, groupID := reinjectionFixture(t)
	claudeTranscriptFixture(t)
	id := insertOrder(t, groupID)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "auto"})
	assert.Empty(t, dispatch(t, sessionStart(db.StandingSourceCompact)))
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "auto"})
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})

	assert.Empty(t, standingOrderMessages(t))
	latest, err := db.LatestStandingDelivery(id)
	require.NoError(t, err)
	assert.Nil(t, latest)
}

func TestMainCompactionBesideSubagent_ReplaysStandingOrdersAsMessages(t *testing.T) {
	_, groupID := reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)
	id := insertOrder(t, groupID)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "auto"})
	assert.Empty(t, dispatch(t, sessionStart(db.StandingSourceCompact)))
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "auto"})
	appendCompactBoundary(t, transcript)
	fireHook(t, HookCallbackInput{HookEventName: "Stop"})

	msgs := standingOrderMessages(t)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "Push the PR early")
	latest, err := db.LatestStandingDelivery(id)
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, db.StandingOutcomeDelivered, latest.Outcome)
	assert.Equal(t, db.StandingTransportMessage, latest.Transport)
}

func TestSubagentCompaction_StaysHeldAcrossMainThreadHooks(t *testing.T) {
	_, groupID := reinjectionFixture(t)
	claudeTranscriptFixture(t)
	require.NoError(t, db.UpdateContextSnapshot("sess-1", 20, 1, 0, 1_000_000))
	require.NoError(t, db.SetNudgedPct("sess-1", 15))
	insertOrder(t, groupID)
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})

	// A background subagent compacts while the main thread keeps working, so
	// main hooks land between the compaction's own.
	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "auto"})
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})
	assert.Empty(t, dispatch(t, sessionStart(db.StandingSourceCompact)))
	fireHook(t, HookCallbackInput{HookEventName: "PostToolUse", ToolName: "Read"})
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "auto"})
	fireHook(t, HookCallbackInput{HookEventName: "Stop"})

	assert.Empty(t, reinjectedMessages(t))
	assert.Empty(t, standingOrderMessages(t))
	assertMainContext(t, 20, 15)
}

func TestManualCompactBesideSubagent_DeliversSessionStartOrders(t *testing.T) {
	_, groupID := reinjectionFixture(t)
	claudeTranscriptFixture(t)
	id := insertOrder(t, groupID)
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})

	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "manual"})
	assert.Empty(t, dispatch(t, sessionStart(db.StandingSourceCompact)))
	fireHook(t, HookCallbackInput{HookEventName: "PostCompact", Trigger: "manual"})

	assert.Len(t, standingOrderMessages(t), 1)
	assert.Len(t, reinjectedMessages(t), 1)
	latest, err := db.LatestStandingDelivery(id)
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, db.StandingOutcomeDelivered, latest.Outcome)
}

func TestMainCompactionOverStaleHold_ReplaysPreCompactOrdersOnce(t *testing.T) {
	_, groupID := reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)
	insertOrder(t, groupID, func(o *db.StandingOrder) {
		o.TriggerEvent, o.TriggerSources = db.StandingTriggerHookEvent, nil
		o.Timing = db.StandingTimingNextTurn
		o.HookSelectors = []hookevents.Selector{{Harness: hookevents.HarnessClaude, Event: "PreCompact"}}
	})

	// A subagent compacts during an idle prompt, leaving its hold unsettled,
	// and ends before the main thread compacts.
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStop", AgentID: "sub-1"})

	autoCompactionHooks(t)
	appendCompactBoundary(t, transcript)
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})

	assert.Len(t, standingOrderMessages(t), 1)
}

func TestMainCompactionThatRotatesTheConv_StillQueues(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)
	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	fireHook(t, HookCallbackInput{HookEventName: "PreCompact", Trigger: "auto"})

	rotated := filepath.Join(filepath.Dir(transcript), "conv-2.jsonl")
	require.NoError(t, os.WriteFile(rotated, []byte(`{"type":"user"}`+"\n"), 0o644))
	recordFollowerFacts(t, "conv-2", rotated)
	dispatchAs := func(input HookCallbackInput) {
		t.Helper()
		input.ConvID = "conv-2"
		var buf bytes.Buffer
		require.NoError(t, DispatchHookEvent(context.Background(), input, "sess-1", LocalHookAmbient(), &buf))
	}
	dispatchAs(HookCallbackInput{HookEventName: "SessionStart", Source: "compact"})
	dispatchAs(HookCallbackInput{HookEventName: "PostCompact", Trigger: "auto"})
	appendCompactBoundary(t, rotated)
	dispatchAs(HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})

	msgs, err := db.ListAgentMessagesForConv("conv-2", 10)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, db.ReinjectedAfterCompactSubject, msgs[0].Subject)
}

func TestTaskRunnerCompaction_NeverHolds(t *testing.T) {
	subagentCompactionFixture(t)

	for _, input := range []HookCallbackInput{
		{HookEventName: "SessionStart", Source: "compact"},
		{HookEventName: "PostCompact", Trigger: "auto"},
	} {
		input.ConvID = "conv-1"
		var buf bytes.Buffer
		amb := HookAmbient{TaskSignalPath: filepath.Join(t.TempDir(), "signal")}
		require.NoError(t, DispatchHookEvent(context.Background(), input, "sess-1", amb, &buf))
	}

	held, err := db.PeekHeldContextReinjection("sess-1")
	require.NoError(t, err)
	assert.Nil(t, held)
	assertMainContext(t, 0, 0)
}

// A held compaction whose main thread reached a turn before the follower
// had folded the boundary is settled by the follower once it does: the
// boundary proves the main thread compacted.
func TestHeldCompaction_FollowerSettlesAMainCompactionLate(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)
	appendTranscriptLine(t, transcript, `{"type":"system","subtype":"compact_boundary"}`)
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})
	assert.Empty(t, reinjectedMessages(t), "the follower has not folded the boundary yet")

	recordFollowerFacts(t, "conv-1", transcript)
	SettleHeldReinjectionsFromFacts("conv-1")
	assert.Len(t, reinjectedMessages(t), 1)
	held, err := db.PeekHeldContextReinjection("sess-1")
	require.NoError(t, err)
	assert.Nil(t, held)
}

// Once the follower has folded records written after the main thread's turn
// and no boundary came, the compaction was a subagent's: the hold is
// released with nothing queued.
func TestHeldCompaction_FollowerReleasesASubagentsCompaction(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})

	SettleHeldReinjectionsFromFacts("conv-1")
	held, err := db.PeekHeldContextReinjection("sess-1")
	require.NoError(t, err)
	require.NotNil(t, held, "nothing folded past the turn yet: still waiting")

	later := time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)
	appendTranscriptLine(t, transcript, `{"type":"assistant","message":{"role":"assistant","content":"ok"},"timestamp":"`+later+`"}`)
	recordFollowerFacts(t, "conv-1", transcript)
	SettleHeldReinjectionsFromFacts("conv-1")

	held, err = db.PeekHeldContextReinjection("sess-1")
	require.NoError(t, err)
	assert.Nil(t, held, "released")
	assert.Empty(t, reinjectedMessages(t), "a subagent's compaction re-injects nothing")
}

// If the session has moved to another conversation by the time the
// follower proves a held compaction, the hold is dropped: a reminder would
// land on the wrong conversation.
func TestHeldCompaction_FollowerDropsAHoldWhoseSessionMovedOn(t *testing.T) {
	reinjectionFixture(t)
	transcript := claudeTranscriptFixture(t)

	fireHook(t, HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1"})
	autoCompactionHooks(t)
	appendTranscriptLine(t, transcript, `{"type":"system","subtype":"compact_boundary"}`)
	fireHook(t, HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Read"})

	state, err := LoadSessionState("sess-1")
	require.NoError(t, err)
	state.ConvID = "conv-elsewhere"
	require.NoError(t, SaveSessionState(state))

	recordFollowerFacts(t, "conv-1", transcript)
	SettleHeldReinjectionsFromFacts("conv-1")
	held, err := db.PeekHeldContextReinjection("sess-1")
	require.NoError(t, err)
	assert.Nil(t, held, "dropped")
	assert.Empty(t, reinjectedMessages(t), "nothing queued to either conversation")
}

// A decision taken on one hold never releases a newer hold that replaced it.
func TestReleaseHeldContextReinjectionIf_LeavesANewerHold(t *testing.T) {
	reinjectionFixture(t)
	older := db.HeldContextReinjection{ConvID: "conv-1", TranscriptOffset: 10}
	require.NoError(t, db.HoldContextReinjection("sess-1", older))
	// A hook settles the older hold, and a new compaction holds again
	// before a stale decision on the older one is applied.
	released, err := db.ReleaseHeldContextReinjectionIf("sess-1", older)
	require.NoError(t, err)
	require.True(t, released)
	require.NoError(t, db.HoldContextReinjection("sess-1", db.HeldContextReinjection{ConvID: "conv-1", TranscriptOffset: 50}))

	released, err = db.ReleaseHeldContextReinjectionIf("sess-1", older)
	require.NoError(t, err)
	assert.False(t, released)
	held, err := db.PeekHeldContextReinjection("sess-1")
	require.NoError(t, err)
	require.NotNil(t, held)
	assert.EqualValues(t, 50, held.TranscriptOffset)
}
