package agentd_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// findDashAgent returns the snapshot's Agents[] row for a conv-id.
func findDashAgent(snap dashSnapshot, convID string) *dashAgent {
	for i := range snap.Agents {
		if snap.Agents[i].ConvID == convID {
			return &snap.Agents[i]
		}
	}
	return nil
}

// findDashMember returns the group-member row for a conv-id within a
// named group.
func findDashMember(snap dashSnapshot, group, convID string) *dashMember {
	for gi := range snap.Groups {
		if snap.Groups[gi].Name != group {
			continue
		}
		for mi := range snap.Groups[gi].Members {
			if snap.Groups[gi].Members[mi].ConvID == convID {
				return &snap.Groups[gi].Members[mi]
			}
		}
	}
	return nil
}

// Scenario: an agent's context-window usage — written to the sessions
// row by the statusline hook (UpdateContextSnapshot) — must surface on
// /api/snapshot so the dashboard's vertical context-meter can render
// it. The meter rides entirely on this already-persisted data; no new
// poller, no new data source.
//
// Asserts the snapshot carries context_pct + the absolute token counts
// for the agent BOTH on the Agents[] roster and on the group Members[]
// row (the two places memberRowHTML / the agents table draw the
// meter). A known 60% value is the JS contract: with 5 segments at 20%
// each, round(60/20)=3 segments light bottom-up (2 green + 1 yellow).
func TestDashboardSnapshot_ContextMeterUsageSurfaced(t *testing.T) {
	const conv = "ctxm-1111-2222-3333-4444"
	const label = "spwn-ctxm"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	f := newFlow(t)
	f.HaveGroup("squad")
	f.HaveAliveSession(conv, label, "tmux-ctxm", f.TestCwd("ctxm"))
	f.HaveMember("squad", conv)

	// The statusline hook's write path: context_pct + abs token counts
	// land on the sessions row keyed by tclaude session ID (the label).
	require.NoError(t,
		db.UpdateContextSnapshot(label, 60.0, 110000, 10000, 200000),
		"UpdateContextSnapshot")

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from snapshot Agents[]", conv)
	assert.Equal(t, 60.0, agentRow.State.ContextPct, "Agents[] context_pct")
	assert.Equal(t, int64(110000), agentRow.State.TokensInput, "Agents[] tokens_input")
	assert.Equal(t, int64(10000), agentRow.State.TokensOutput, "Agents[] tokens_output")
	assert.Equal(t, int64(200000), agentRow.State.ContextWindowSize, "Agents[] context_window_size")

	memberRow := findDashMember(snap, "squad", conv)
	require.NotNil(t, memberRow, "agent %s missing from group squad members", conv)
	assert.Equal(t, 60.0, memberRow.State.ContextPct, "Members[] context_pct")
	assert.Equal(t, int64(200000), memberRow.State.ContextWindowSize, "Members[] context_window_size")
}

// Regression: Codex has no command-backed statusline, so waiting for the
// turn-ending hook could leave the dashboard meter stale until a later hook
// happened to persist rollout telemetry. A live Codex session should refresh
// from its latest rollout token_count when /api/snapshot reads it.
func TestDashboardSnapshot_CodexContextRefreshesFromRolloutOnRead(t *testing.T) {
	const conv = "019ec004-4250-79b1-9ade-ebaea4170180"
	const label = "spwn-codexctx"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	agentd.ResetCodexContextRefreshForTest()

	// Given: a live Codex agent whose rollout has token_count telemetry,
	// but whose Stop hook has not persisted that telemetry to SQLite yet.
	f := newFlow(t)
	f.HaveGroup("codex-squad")
	cx := f.HaveAliveCodexSession(conv, label, "tmux-codexctx", f.TestCwd("codexctx"))
	cx.ContextWindow = 200000
	f.HaveMember("codex-squad", conv)

	require.NoError(t, cx.WriteUserInput("do the codex thing"))
	require.NoError(t, cx.WriteTokenCount(
		testharness.CodexTokenUsage{InputTokens: 120000, OutputTokens: 8000, TotalTokens: 128000},
		testharness.CodexTokenUsage{InputTokens: 49000, OutputTokens: 1000, TotalTokens: 50000},
	))

	// When: the dashboard snapshot is read.
	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	// Then: both dashboard surfaces get the read-through Codex snapshot.
	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from snapshot Agents[]", conv)
	assert.InDelta(t, 25.0, agentRow.State.ContextPct, 0.001, "Agents[] context_pct")
	assert.Equal(t, int64(49000), agentRow.State.TokensInput, "Agents[] tokens_input")
	assert.Equal(t, int64(1000), agentRow.State.TokensOutput, "Agents[] tokens_output")
	assert.Equal(t, int64(200000), agentRow.State.ContextWindowSize, "Agents[] context_window_size")

	memberRow := findDashMember(snap, "codex-squad", conv)
	require.NotNil(t, memberRow, "agent %s missing from group codex-squad members", conv)
	assert.InDelta(t, 25.0, memberRow.State.ContextPct, 0.001, "Members[] context_pct")
	assert.Equal(t, int64(49000), memberRow.State.TokensInput, "Members[] tokens_input")
	assert.Equal(t, int64(1000), memberRow.State.TokensOutput, "Members[] tokens_output")
	assert.Equal(t, int64(200000), memberRow.State.ContextWindowSize, "Members[] context_window_size")
}

// Regression: PostCompact clears SQLite, but a live dashboard read also scans
// the Codex rollout. The compacted record must prevent that read-through from
// restoring the latest pre-compaction token_count into the cleared row.
func TestDashboardSnapshot_CodexCompactionKeepsAbsoluteUsageReset(t *testing.T) {
	const conv = "019ec004-4250-79b1-9ade-ebaea4170181"
	const label = "spwn-codexcompact"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	agentd.ResetCodexContextRefreshForTest()

	f := newFlow(t)
	cx := f.HaveAliveCodexSession(conv, label, "tmux-codexcompact", f.TestCwd("codexcompact"))
	cx.ContextWindow = 200000
	f.HaveEnrolledAgent(conv)

	require.NoError(t, cx.WriteTokenCount(
		testharness.CodexTokenUsage{InputTokens: 120000, OutputTokens: 8000, TotalTokens: 128000},
		testharness.CodexTokenUsage{InputTokens: 49000, OutputTokens: 1000, TotalTokens: 50000}))
	require.NoError(t, db.UpdateContextSnapshot(label, 25, 49000, 1000, 200000),
		"persist pre-compaction snapshot")
	require.NoError(t, cx.WriteCompacted())
	require.NoError(t, session.ApplyHook(session.HookCallbackInput{
		HookEventName:  "PostCompact",
		ConvID:         conv,
		Cwd:            f.TestCwd("codexcompact"),
		Model:          cx.Model,
		TranscriptPath: cx.RolloutPath,
	}, label))

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow)
	assert.Zero(t, agentRow.State.ContextPct)
	assert.Zero(t, agentRow.State.TokensInput)
	assert.Zero(t, agentRow.State.TokensOutput)
	assert.Equal(t, int64(200000), agentRow.State.ContextWindowSize,
		"known model window survives the usage reset")
}

// Regression: OpenCode keys its context snapshot onto a per-generation
// session-row id — the original spawn writes to a row keyed by the tclaude
// session label, but a resume mints a fresh row keyed by the conv id. Because
// OpenCode's only context writer is the live SSE consumer (no in-process
// statusline like Claude Code, no rollout read-through like Codex), the
// newest/picked row reads an all-zero window whenever the managed server isn't
// live — so a resumed-then-offline OpenCode agent dropped its context meter to
// 0%, discarding the "usage before resume" signal.
//
// The read-path fallback surfaces the conversation's last-known populated
// snapshot when the picked row is empty. This stands up both rows offline (a
// populated spawn row plus a newer, empty resume row) and asserts the meter
// shows the pre-resume usage rather than 0.
func TestDashboardSnapshot_OpenCodeContextSurvivesOfflineResume(t *testing.T) {
	const conv = "occx-1111-2222-3333-444444444444"
	const spawnLabel = "spwn-occx"
	const cwdName = "occx"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	f := newFlow(t)
	f.HaveConvWithTitle(conv, "opencode-worker")
	f.HaveAliveSession(conv, spawnLabel, "tmux-occx", f.TestCwd(cwdName))
	f.HaveGroup("oc-crew")
	f.HaveMember("oc-crew", conv)

	// The original spawn ran as OpenCode and its live SSE consumer persisted a
	// good context snapshot onto the spawn-label-keyed row.
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:          spawnLabel,
		TmuxSession: "tmux-occx",
		ConvID:      conv,
		Cwd:         f.TestCwd(cwdName),
		Status:      "idle",
		Harness:     "opencode",
	}), "mark spawn row as opencode")
	require.NoError(t,
		db.UpdateContextSnapshot(spawnLabel, 42.0, 90000, 4000, 200000),
		"spawn-row context snapshot")

	// A resume mints a fresh session row keyed by the conv id. Its context is
	// all-zero until the resumed server's SSE backfill runs — and the agent is
	// offline, so it never will. This newer row is the one the dashboard picks.
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:          conv,
		TmuxSession: "tmux-occx-resume",
		ConvID:      conv,
		Cwd:         f.TestCwd(cwdName),
		Status:      "idle",
		Harness:     "opencode",
	}), "resume row keyed by conv id")

	// Both generations are offline: no managed server, no live context writer.
	f.MarkOffline("tmux-occx")
	f.MarkOffline("tmux-occx-resume")

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from snapshot Agents[]", conv)
	assert.Equal(t, "exited", agentRow.State.Status, "offline OpenCode agent reports exited")
	assert.Equal(t, 42.0, agentRow.State.ContextPct,
		"context_pct must fall back to the last-known snapshot on offline resume")
	assert.Equal(t, int64(90000), agentRow.State.TokensInput,
		"tokens_input must fall back to the last-known snapshot")
	assert.Equal(t, int64(4000), agentRow.State.TokensOutput,
		"tokens_output must fall back to the last-known snapshot")
	assert.Equal(t, int64(200000), agentRow.State.ContextWindowSize,
		"context_window_size must fall back to the last-known snapshot")

	memberRow := findDashMember(snap, "oc-crew", conv)
	require.NotNil(t, memberRow, "agent %s missing from group oc-crew members", conv)
	assert.Equal(t, 42.0, memberRow.State.ContextPct, "Members[] context_pct fallback")
	assert.Equal(t, int64(200000), memberRow.State.ContextWindowSize, "Members[] window fallback")
}

// Guard the fallback's scope: it must NOT resurrect a pre-compaction value.
// A compacted OpenCode row keeps its context_window_size but zeroes pct/tokens
// (ResetCompact semantics), and the empty-check requires ALL four fields zero —
// so a compacted picked row is "not empty" and renders its own reset state
// rather than an older populated row's stale usage.
func TestDashboardSnapshot_OpenCodeContextFallbackSkipsCompactedRow(t *testing.T) {
	const conv = "occm-1111-2222-3333-444444444444"
	const spawnLabel = "spwn-occm"
	const cwdName = "occm"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	f := newFlow(t)
	f.HaveConvWithTitle(conv, "opencode-compacted")
	f.HaveAliveSession(conv, spawnLabel, "tmux-occm", f.TestCwd(cwdName))
	f.HaveGroup("occm-crew")
	f.HaveMember("occm-crew", conv)

	// An older populated generation (spawn row) whose usage must NOT leak.
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: spawnLabel, TmuxSession: "tmux-occm", ConvID: conv,
		Cwd: f.TestCwd(cwdName), Status: "idle", Harness: "opencode",
	}), "spawn row opencode")
	require.NoError(t,
		db.UpdateContextSnapshot(spawnLabel, 80.0, 150000, 10000, 200000),
		"stale pre-compaction spawn snapshot")

	// The current (picked) row is post-compaction: pct/tokens zero, window kept.
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: conv, TmuxSession: "tmux-occm-cur", ConvID: conv,
		Cwd: f.TestCwd(cwdName), Status: "idle", Harness: "opencode",
	}), "current row opencode")
	require.NoError(t,
		db.UpdateContextSnapshot(conv, 0, 0, 0, 200000),
		"post-compaction snapshot: window known, usage reset")

	f.MarkOffline("tmux-occm")
	f.MarkOffline("tmux-occm-cur")

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from Agents[]", conv)
	assert.Zero(t, agentRow.State.ContextPct, "compacted row must not resurrect stale pct")
	assert.Zero(t, agentRow.State.TokensInput, "compacted row must not resurrect stale tokens")
	assert.Zero(t, agentRow.State.TokensOutput, "compacted row must not resurrect stale tokens")
	assert.Equal(t, int64(200000), agentRow.State.ContextWindowSize,
		"compacted row keeps its own known window")
}

// Guard the fallback's scope: it is OpenCode-only. A Claude Code conv whose
// picked row has no snapshot must render a clean zero — never borrow an older
// row's usage. (Claude Code repopulates its picked row in-process, so it has no
// need of the fallback and must not inherit the behaviour.)
func TestDashboardSnapshot_ContextFallbackIsOpenCodeOnly(t *testing.T) {
	const conv = "ccnf-1111-2222-3333-444444444444"
	const oldLabel = "spwn-ccnf-old"
	const newLabel = "spwn-ccnf-new"
	const cwdName = "ccnf"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	f := newFlow(t)
	f.HaveConvWithTitle(conv, "cc-worker")

	// An older Claude Code row carrying usage (default harness) — saved FIRST so
	// the picked row below is the newer one.
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: oldLabel, ConvID: conv, Cwd: f.TestCwd(cwdName), Status: "idle",
	}), "old cc row")
	require.NoError(t,
		db.UpdateContextSnapshot(oldLabel, 55.0, 100000, 5000, 200000),
		"old cc snapshot")

	// The picked (newest) Claude Code row has no snapshot yet.
	f.HaveAliveSession(conv, newLabel, "tmux-ccnf", f.TestCwd(cwdName))
	f.HaveGroup("ccnf-crew")
	f.HaveMember("ccnf-crew", conv)
	f.MarkOffline("tmux-ccnf") // exercise the offline path too

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from Agents[]", conv)
	assert.Zero(t, agentRow.State.ContextPct,
		"Claude Code must not borrow an older row's usage")
	assert.Zero(t, agentRow.State.ContextWindowSize,
		"Claude Code must not borrow an older row's window")
}

// Scenario: a freshly-spawned agent whose statusline hook has not yet
// fired has no context snapshot row. The dashboard meter must render a
// neutral / empty indicator, never a broken one — so /api/snapshot
// must report a clean zero (context_pct == 0, no token counts) rather
// than garbage. The JS treats this all-zero state as "unknown" and
// dims every segment.
func TestDashboardSnapshot_ContextMeterUnknownWhenNoUsage(t *testing.T) {
	const conv = "ctxu-1111-2222-3333-4444"
	const label = "spwn-ctxu"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	f := newFlow(t)
	f.HaveAliveSession(conv, label, "tmux-ctxu", f.TestCwd("ctxu"))
	f.HaveEnrolledAgent(conv)

	// No UpdateContextSnapshot call — the statusline hook never fired.

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from snapshot Agents[]", conv)
	assert.Zero(t, agentRow.State.ContextPct, "no-usage agent should report 0 context_pct")
	assert.Zero(t, agentRow.State.TokensInput, "no-usage agent should report 0 tokens_input")
	assert.Zero(t, agentRow.State.TokensOutput, "no-usage agent should report 0 tokens_output")
	assert.Zero(t, agentRow.State.ContextWindowSize, "no-usage agent should report 0 window size")
}

// Regression: the dashboard context meter flickered empty because the
// statusline hook clobbered a good snapshot. Claude Code emits
// statusline renders whose context_window block is empty (e.g. before
// a turn's first API response); the hook turned those into an
// UpdateContextSnapshot(0,0,0,0) call that overwrote the row's good
// data with zeros. The next populated render restored it — hence the
// intermittent empty meter, and `tclaude agent context-info` "working"
// only when read during a good window.
//
// The fix makes the write non-destructive at the DB chokepoint: an
// all-zero snapshot is skipped, never written. This test reproduces
// the bug — a good snapshot, then an empty render — and asserts the
// good snapshot still surfaces on /api/snapshot. Pre-fix it fails (the
// empty write zeroes the row); post-fix the data survives.
func TestDashboardSnapshot_ContextMeterSurvivesEmptyStatuslineRender(t *testing.T) {
	const conv = "ctxc-1111-2222-3333-4444"
	const label = "spwn-ctxc"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	f := newFlow(t)
	f.HaveAliveSession(conv, label, "tmux-ctxc", f.TestCwd("ctxc"))
	f.HaveEnrolledAgent(conv)

	// A populated statusline render writes a good snapshot.
	require.NoError(t,
		db.UpdateContextSnapshot(label, 15.0, 146000, 2000, 1000000),
		"good snapshot")

	// A subsequent render whose context_window block is empty arrives
	// as an all-zero write. It must NOT clobber the good snapshot.
	require.NoError(t,
		db.UpdateContextSnapshot(label, 0, 0, 0, 0),
		"empty statusline render")

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from snapshot Agents[]", conv)
	assert.Equal(t, 15.0, agentRow.State.ContextPct,
		"context_pct must survive an empty statusline render")
	assert.Equal(t, int64(146000), agentRow.State.TokensInput,
		"tokens_input must survive an empty statusline render")
	assert.Equal(t, int64(2000), agentRow.State.TokensOutput,
		"tokens_output must survive an empty statusline render")
	assert.Equal(t, int64(1000000), agentRow.State.ContextWindowSize,
		"context_window_size must survive an empty statusline render")
}

// Regression: the dashboard context meter dropped to empty whenever an
// agent's state changed — going to 0 exactly on "idle" and "working:
// UserPromptSubmit", correct only while "working: Bash/Write".
//
// Root cause: the state-tracking hooks (Stop, UserPromptSubmit, every
// PreToolUse tick) call db.SaveSession to update the row's status, and
// SaveSession's INSERT OR REPLACE re-created the whole row — resetting
// the context columns the statusline hook owns back to DEFAULT 0. The
// next statusline render restored them, hence the flicker; an idle
// agent has no further renders, so it stayed empty. The statusbar
// display never blipped because it reads Claude Code's input directly,
// not the DB. The fix makes SaveSession an UPSERT that leaves the
// out-of-band context columns untouched.
//
// This writes a good snapshot, then fires a SaveSession (what a Stop /
// UserPromptSubmit hook does), and asserts /api/snapshot still carries
// the usage. Pre-fix it fails — the SaveSession zeroes the row.
func TestDashboardSnapshot_ContextMeterSurvivesStateHookWrite(t *testing.T) {
	const conv = "ctxs-1111-2222-3333-4444"
	const label = "spwn-ctxs"

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	f := newFlow(t)
	f.HaveAliveSession(conv, label, "tmux-ctxs", f.TestCwd("ctxs"))
	f.HaveEnrolledAgent(conv)

	// The statusline hook writes a good context snapshot.
	require.NoError(t,
		db.UpdateContextSnapshot(label, 24.0, 241000, 5000, 1000000),
		"context snapshot")

	// A state-tracking hook fires — e.g. Stop (-> idle) or
	// UserPromptSubmit — re-saving the session row to update its
	// status. It must not wipe the context columns.
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:          label,
		TmuxSession: "tmux-ctxs",
		ConvID:      conv,
		Cwd:         f.TestCwd("ctxs"),
		Status:      "idle",
	}), "state-update SaveSession")

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	agentRow := findDashAgent(snap, conv)
	require.NotNil(t, agentRow, "agent %s missing from snapshot Agents[]", conv)
	assert.Equal(t, 24.0, agentRow.State.ContextPct,
		"context_pct must survive a state-tracking hook's SaveSession")
	assert.Equal(t, int64(241000), agentRow.State.TokensInput,
		"tokens_input must survive a state-tracking hook's SaveSession")
	assert.Equal(t, int64(1000000), agentRow.State.ContextWindowSize,
		"context_window_size must survive a state-tracking hook's SaveSession")
}
