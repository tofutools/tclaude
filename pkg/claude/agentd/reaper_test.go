package agentd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// reaperFallbackExitReason must only stamp "unexpected" on harnesses that
// have a graceful-exit hook whose absence is genuinely suspicious. Claude
// Code does; Codex and a plain shell do not, so a deliberate exit in either
// must stay reasonless (no spurious "Exited" banner).
func TestReaperFallbackExitReason(t *testing.T) {
	assert.Empty(t, reaperFallbackExitReason(harness.OpenCode2Name))
	assert.Equal(t, unexpectedExitReason, reaperFallbackExitReason("claude"))
	assert.Equal(t, unexpectedExitReason, reaperFallbackExitReason(harness.PiName), "pi reports graceful SessionEnd; a missing callback is abnormal")
	assert.Equal(t, unexpectedExitReason, reaperFallbackExitReason(""), "unknown harness is treated like Claude")
	assert.Equal(t, "", reaperFallbackExitReason("opencode"),
		"a deliberate attach-client exit is normal; the server-loss branch stamps crashes explicitly")
	assert.Equal(t, "", reaperFallbackExitReason("codex"))
	assert.Equal(t, "", reaperFallbackExitReason(harness.CopilotName),
		"copilot installs no hooks at all, so a graceful /exit must not read as an abnormal death")
	assert.Equal(t, "", reaperFallbackExitReason(harness.GeminiName),
		"gemini's SessionEnd hook is best effort, so a graceful /quit must not read as an abnormal death")
	assert.Equal(t, "", reaperFallbackExitReason(harness.VibeName),
		"vibe has no tclaude hook yet, so a graceful /exit must not read as an abnormal death")
	assert.Equal(t, "", reaperFallbackExitReason(session.ShellHarnessName), "clean shell exit is normal, not unexpected")
}

func TestEnrollOnlineSessionAssignsFallbackWhenStartHookWasMissed(t *testing.T) {
	setupTestDB(t)
	st := &session.SessionState{
		ID:      "missed-start",
		ConvID:  "conv-missed-start",
		Status:  session.StatusWorking,
		Created: time.Date(2026, time.July, 28, 12, 17, 33, 0, time.UTC),
	}

	enrollOnlineSession(st)

	actor, err := db.GetAgentByConv(st.ConvID)
	require.NoError(t, err)
	require.NotNil(t, actor)
	assert.True(t, session.IsFreeFloatingAgentName(actor.PendingName), actor.PendingName)
	assert.Contains(t, actor.PendingName, "20260728-1217")
}

func TestSessionReaper_OpenCodeServerLossOverridesLivePane(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	db.ResetForTest()
	cleanupAgentdTestDB(t)

	const sessionID = "spwn-opencode-loss"
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID: sessionID, ConvID: "ses_server_lost", Status: session.StatusWorking,
		Harness: "opencode", Cwd: dir, PID: os.Getpid(),
	}))
	require.NoError(t, db.SetSessionExitLaunchGeneration(sessionID,
		"11111111111111111111111111111111"))

	r := &sessionReaper{
		aliveLastTick: map[string]bool{sessionID: true},
		seeded:        true,
		grace:         0,
		notify:        func(*session.SessionState, string) {},
	}
	require.Equal(t, 1, r.tick(time.Now()),
		"a live attach PID must not hide a missing authoritative server")
	state, err := session.LoadSessionState(sessionID)
	require.NoError(t, err)
	assert.Equal(t, session.StatusExited, state.Status)
	reason, err := db.GetSessionExitReason(sessionID)
	require.NoError(t, err)
	assert.Equal(t, unexpectedExitReason, reason)
}

// Codex sessions have no SessionEnd hook, so their alive→dead transition
// is detected by the reaper (tmux has-session → PID liveness), not the
// event switch. This drives the production reaper over a harness=codex
// row: tick one sees it alive (seeding the witnessed-alive set), the
// process then goes, and tick two marks it exited AND fires the offline
// notification — carrying the harness so the banner reads "Codex: Exited".
func TestSessionReaper_IntentionalCodexAppServerStopStaysStopped(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	// tick() sees the alive session and fires a debounced goBackground
	// flush (maybeFlushUndelivered → drainNudgeLoop) that touches the
	// singleton DB under $HOME/.tclaude. Drain it before t.TempDir's
	// RemoveAll runs (this Cleanup is registered after TempDir's, so LIFO
	// runs it first) so no orphaned goroutine races the teardown — the
	// ENOTEMPTY that the background drain exists to prevent (see background.go).
	t.Cleanup(waitBackground)

	const sessionID = "agent-codex-reap"
	const convID = "019ec004-4250-79b1-9ade-ebaea4159777"

	type offline struct {
		id      string
		prev    string
		harness string
	}
	var fired []offline
	r := &sessionReaper{
		aliveLastTick: map[string]bool{},
		grace:         0, // no grace window: reap as soon as it looks dead
		notify: func(st *session.SessionState, prevStatus string) {
			fired = append(fired, offline{st.ID, prevStatus, st.Harness})
		},
	}

	// A live Codex session: no tmux pane recorded, but this test process's
	// PID stands in for a live agent process so RefreshSessionStatus keeps
	// it alive on the first sweep.
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID:          sessionID,
		ConvID:      convID,
		Status:      session.StatusWorking,
		Harness:     "codex",
		Cwd:         "/home/u/proj",
		TmuxSession: "",
		PID:         os.Getpid(),
	}))

	// Tick 1: witnessed alive, seeds the alive set, nothing reaped.
	require.Equal(t, 0, r.tick(time.Now()))
	require.Empty(t, fired, "a live session is not reaped")
	require.True(t, r.aliveLastTick[sessionID], "the live Codex session was witnessed alive")
	agentID, _, err := db.EnsureAgentForConv(convID, "test")
	require.NoError(t, err)
	require.NoError(t, db.SetAgentCodexAppServerSelectionForConv(convID, true, "explicit test selection"))
	const appServerGeneration = "stopped-app-server-generation"
	require.NoError(t, db.InsertCodexAppServerRuntimeWithCapability(db.CodexAppServerRuntime{
		Generation: appServerGeneration, LaunchID: sessionID, AgentID: agentID,
		ConvID: convID, ThreadID: convID, SocketPath: filepath.Join(dir, "codex", "owner", appServerGeneration, "app.sock"),
		CodexVersion: "0.147.0", State: db.CodexAppServerReady, CreatedAt: time.Now().UTC(),
	}, "generation-capability"))
	require.NoError(t, db.SetSessionExitLaunchGeneration(sessionID,
		"11111111111111111111111111111111"))
	_, err = db.SetSessionExitIntent(sessionID, db.AgentExitActionStop,
		"evt_1234567890abcdef12345678", time.Now())
	require.NoError(t, err)

	// The process goes away (PID cleared). Status is still 'working' in
	// the DB — the reaper, not a hook, is what will flip it.
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID:          sessionID,
		ConvID:      convID,
		Status:      session.StatusWorking,
		Harness:     "codex",
		Cwd:         "/home/u/proj",
		TmuxSession: "",
		PID:         0,
	}))

	// Tick 2: looks dead → marked exited + offline notification fired.
	require.Equal(t, 1, r.tick(time.Now()))

	st, err := session.LoadSessionState(sessionID)
	require.NoError(t, err)
	assert.Equal(t, session.StatusExited, st.Status, "dead Codex session reaped to exited")
	reason, err := db.GetSessionExitReason(sessionID)
	require.NoError(t, err)
	assert.Equal(t, "", reason, "plain Codex disappearance is offline, not crashed")

	require.Len(t, fired, 1, "exactly one offline notification")
	assert.Equal(t, sessionID, fired[0].id)
	assert.Equal(t, session.StatusWorking, fired[0].prev, "transition is working→exited")
	assert.Equal(t, "codex", fired[0].harness, "harness carried into the notification for correct attribution")
	audit, err := db.ListAuditLog(db.AuditLogFilter{Verb: db.AuditVerbAgentExit})
	require.NoError(t, err)
	require.Len(t, audit, 1)
	assert.Equal(t, db.AgentExitObserverReaper, audit[0].Observer)
	assert.Equal(t, db.AgentExitCauseDisappeared, audit[0].CauseKind)
	assert.Equal(t, db.AgentExitActionStop, audit[0].LifecycleAction)
	assert.Equal(t, "evt_1234567890abcdef12345678", audit[0].RelatedEventID)

	// The production app-server teardown and another scheduler/reaper interval
	// must not turn the lifecycle-attributed exit into a recovery episode.
	runtime, err := db.GetCodexAppServerRuntime(appServerGeneration)
	require.NoError(t, err)
	require.NotNil(t, runtime)
	assert.Equal(t, db.CodexAppServerDead, runtime.State)
	_, err = db.GetCodexAppServerCapability(appServerGeneration)
	assert.ErrorContains(t, err, "unavailable", "the stopped generation loses its capability exactly once")
	runAgentRecoverySweep(time.Now().Add(time.Hour))
	require.Equal(t, 0, r.tick(time.Now().Add(time.Hour)))
	recovery, err := db.AgentRecoveryForAgent(agentID)
	require.NoError(t, err)
	assert.Nil(t, recovery, "intentional stop must not create a restart counter or warning row")
}

func TestSessionReaperExitedCodexPredecessorDoesNotStopLiveSuccessorRuntime(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	t.Cleanup(waitBackground)

	const convID = "019fe772-6b93-75a2-8702-7774c6dfb327"
	oldCreated := time.Now().Add(-time.Minute)
	newCreated := time.Now()
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID: "spwn-predecessor", ConvID: convID, Status: session.StatusExited,
		Harness: harness.CodexName, Created: oldCreated,
	}))
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID: convID, ConvID: convID, Status: session.StatusIdle,
		Harness: harness.CodexName, PID: os.Getpid(), Created: newCreated,
	}))
	require.NoError(t, db.UpsertCodexAppServerRuntime(db.CodexAppServerRuntime{
		Generation: "old-generation", LaunchID: "spwn-predecessor", AgentID: "agent",
		ConvID: convID, ThreadID: convID, SocketPath: filepath.Join(dir, "old", "app.sock"),
		State: db.CodexAppServerDead, CreatedAt: oldCreated,
	}))
	require.NoError(t, db.UpsertCodexAppServerRuntime(db.CodexAppServerRuntime{
		Generation: "new-generation", LaunchID: convID, AgentID: "agent",
		ConvID: convID, ThreadID: convID, SocketPath: filepath.Join(dir, "new", "app.sock"),
		State: db.CodexAppServerReady, CreatedAt: newCreated,
	}))

	r := newSessionReaper()
	r.grace = 0
	r.tick(time.Now())

	current, err := db.GetCodexAppServerRuntime("new-generation")
	require.NoError(t, err)
	require.NotNil(t, current)
	assert.Equal(t, db.CodexAppServerReady, current.State,
		"retained predecessor rows must never tear down the resumed generation")
	predecessor, err := db.GetCodexAppServerRuntime("old-generation")
	require.NoError(t, err)
	require.NotNil(t, predecessor)
	assert.Equal(t, db.CodexAppServerDead, predecessor.State)
}

func TestSessionReaper_FirstTickRecordsReconciliation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	t.Cleanup(waitBackground)
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID: "dead-before-start", ConvID: "dead-conv-12345678",
		Status: session.StatusWorking, PID: 0,
	}))
	r := &sessionReaper{aliveLastTick: map[string]bool{}, grace: 0, notify: func(*session.SessionState, string) {}}
	require.Equal(t, 1, r.tick(time.Now()))

	audit, err := db.ListAuditLog(db.AuditLogFilter{Verb: db.AuditVerbAgentExit})
	require.NoError(t, err)
	require.Len(t, audit, 1)
	assert.Equal(t, db.AgentExitObserverReconcile, audit[0].Observer)
	assert.Equal(t, db.AgentExitCauseDisappeared, audit[0].CauseKind)
}
