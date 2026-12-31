package session

import (
	"encoding/json"
	"github.com/tofutools/tclaude/pkg/testutil"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/usageapi"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/common"
)

// TestIsValidRenameTitle pins the session-side mirror of agentd's
// rename-title gate. The /clear title-restore injection in
// restoreClearedTitle types `/rename <carried-name>` into a tmux pane
// via send-keys; the carried name comes from
// conv_index.custom_title (verbatim from the .jsonl) or
// agents.pending_name (stored even when invalid), neither
// pre-checked by the strict gate. This unit test locks down the
// charset rules for the cases that matter at this seam — newlines,
// slashes, control chars, length cap, double-spaces, unicode — so a
// future relaxation can't reopen the send-keys injection sink. The
// agentd-side TestIsValidRenameTitle is the authoritative spec; this
// list must stay aligned.
func TestIsValidRenameTitle(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		// --- accepted ---
		{"plain alphanumeric", "abc123", true},
		{"hyphen", "code-reviewer", true},
		{"underscore", "code_reviewer", true},
		{"single space", "code reviewer", true},
		{"brackets", "[reviewer]", true},
		{"braces", "{reviewer}", true},
		{"parens", "(reviewer)", true},
		{"max length 64", "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz0123456789AB", true},

		// --- rejected: empty / oversize ---
		{"empty", "", false},
		{"too long 65", "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz0123456789ABCD", false},

		// --- rejected: keystroke-injection vectors (the load-bearing cases) ---
		{"newline", "code\nreviewer", false},
		{"carriage return", "code\rreviewer", false},
		{"tab", "code\treviewer", false},
		{"NUL", "code\x00reviewer", false},
		{"DEL", "code\x7freviewer", false},
		{"slash command", "foo /bash", false},
		{"double quote", "code\"reviewer", false},
		{"single quote", "code'reviewer", false},
		{"backtick", "code`reviewer", false},
		{"semicolon", "code;reviewer", false},
		{"pipe", "code|reviewer", false},
		{"dollar", "code$reviewer", false},
		{"backslash", "code\\reviewer", false},
		{"angle brackets", "code<reviewer>", false},

		// --- rejected: whitespace abuse ---
		{"double space", "code  reviewer", false},
		{"NBSP", "code reviewer", false},

		// --- rejected: unicode / non-ASCII ---
		{"emoji", "reviewer\U0001f600", false},
		{"latin extended", "café", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, isValidRenameTitle(c.in), "isValidRenameTitle(%q)", c.in)
		})
	}
}

// sessionEndIsExit decides whether a SessionEnd hook means the process
// is going away. Exactly "clear" (the /clear command) and "resume" (an
// interactive /resume switching conversations) keep the process alive
// and are non-exits; everything else — including an empty reason —
// counts as an exit.
func TestSessionEndIsExit(t *testing.T) {
	cases := []struct {
		reason string
		want   bool
	}{
		{"", true},
		{"clear", false},
		{"resume", false},
		{"logout", true},
		{"prompt_input_exit", true},
		{"bypass_permissions_disabled", true},
		{"other", true},
		{"Clear", true},  // case-sensitive: only exact "clear" is the no-op
		{"Resume", true}, // same for "resume"
	}
	for _, c := range cases {
		assert.Equal(t, c.want, sessionEndIsExit(c.reason), "reason=%q", c.reason)
	}
}

// feedHook runs runHookCallback with the given JSON payload on stdin
// and TCLAUDE_SESSION_ID set to sessionID, restoring os.Stdin after.
// These fixtures apply hooks locally rather than through a running agentd.
func feedHook(t *testing.T, sessionID string, payload map[string]any) {
	t.Helper()
	t.Setenv(HookBrokerEnvVar, "")
	data, err := json.Marshal(payload)
	require.NoError(t, err)

	r, w, err := os.Pipe()
	require.NoError(t, err)
	_, _ = w.Write(data) // small payload fits the pipe buffer
	require.NoError(t, w.Close())

	origStdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = origStdin })

	t.Setenv("TCLAUDE_SESSION_ID", sessionID)
	require.NoError(t, runHookCallback())
}

func TestRunHookCallback_IdleTransitionDoesNotRefreshUsage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID: "cache-only-hook", ConvID: "cache-only-conv", Status: StatusWorking,
	}))
	stamp := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	cached := usageapi.CachedUsage{FetchedAt: stamp, LastAttemptAt: stamp}
	data, err := json.Marshal(cached)
	require.NoError(t, err)
	require.NoError(t, db.SaveUsageCache(data, stamp, stamp))

	feedHook(t, "cache-only-hook", map[string]any{
		"session_id":        "cache-only-conv",
		"hook_event_name":   "Notification",
		"notification_type": "idle_prompt",
		"cwd":               dir,
	})

	row, err := db.LoadUsageCache()
	require.NoError(t, err)
	var after usageapi.CachedUsage
	require.NoError(t, json.Unmarshal(row.Data, &after))
	assert.True(t, stamp.Equal(after.LastAttemptAt),
		"an idle hook must not attempt an API refresh: before=%s after=%s",
		stamp, after.LastAttemptAt)
}

// A SessionEnd hook with a real exit reason flips the session row to
// "exited" — the clean-exit half of the offline-status fix (the reaper
// covers the unclean half).
func TestRunHookCallback_SessionEndMarksExited(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "reap-sess",
		ConvID: "conv-reap",
		Status: StatusIdle,
	}))

	feedHook(t, "reap-sess", map[string]any{
		"session_id":      "conv-reap",
		"hook_event_name": "SessionEnd",
		"reason":          "logout",
		"cwd":             dir,
	})

	got, err := LoadSessionState("reap-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusExited, got.Status,
		"SessionEnd(logout) must mark the session exited")
}

func TestRunHookCallback_DelayedPredecessorSessionEndCannotExitRelaunch(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	const predecessor = "11111111111111111111111111111111"
	const successor = "22222222222222222222222222222222"
	require.NoError(t, SaveSessionStateForLaunch(&SessionState{
		ID: "relaunch-sess", ConvID: "conv-relaunch", Status: StatusWorking,
		Created: time.Now(),
	}, successor, db.SessionExitGateUngated))
	t.Setenv("TCLAUDE_EXIT_GENERATION", predecessor)

	feedHook(t, "relaunch-sess", map[string]any{
		"session_id": "conv-relaunch", "hook_event_name": "SessionEnd",
		"reason": "logout", "cwd": dir,
	})
	got, err := LoadSessionState("relaunch-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusWorking, got.Status)
	n, err := db.CountAuditLog(db.AuditLogFilter{Verb: db.AuditVerbAgentExit})
	require.NoError(t, err)
	assert.Zero(t, n)
}

// A SessionEnd hook fired by /clear must NOT mark the session exited —
// the process survives a /clear and a fresh SessionStart follows.
func TestRunHookCallback_SessionEndClearKeepsStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "clear-sess",
		ConvID: "conv-clear",
		Status: StatusIdle,
	}))

	feedHook(t, "clear-sess", map[string]any{
		"session_id":      "conv-clear",
		"hook_event_name": "SessionEnd",
		"reason":          "clear",
		"cwd":             dir,
	})

	got, err := LoadSessionState("clear-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusIdle, got.Status,
		"SessionEnd(clear) keeps the process alive — status must not flip to exited")
	reason, err := db.GetSessionExitReason("clear-sess")
	require.NoError(t, err)
	assert.Equal(t, "", reason,
		"a /clear is not a real exit — it must not record an exit reason")
}

// A SessionEnd hook fired by an interactive /resume switching to
// another conversation must NOT mark the session exited — the process
// survives the switch and a SessionStart(source=resume) follows.
// Claude Code 2.1.79 started firing SessionEnd for this; before the
// reason was added to sessionEndIsExit's allow-list, every /resume
// produced a spurious "Exited" desktop notification.
func TestRunHookCallback_SessionEndResumeKeepsStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "resume-sess",
		ConvID: "conv-old",
		Status: StatusIdle,
	}))

	feedHook(t, "resume-sess", map[string]any{
		"session_id":      "conv-old",
		"hook_event_name": "SessionEnd",
		"reason":          "resume",
		"cwd":             dir,
	})

	got, err := LoadSessionState("resume-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusIdle, got.Status,
		"SessionEnd(resume) keeps the process alive — status must not flip to exited")
	reason, err := db.GetSessionExitReason("resume-sess")
	require.NoError(t, err)
	assert.Equal(t, "", reason,
		"a /resume switch is not a real exit — it must not record an exit reason")
}

// A SessionEnd hook carrying agent_id was fired from inside a subagent
// (per the hooks docs, agent_id is "present only when the hook fires
// inside a subagent call"). Whatever ended there, the main process is
// still running — the session must not flip to exited.
func TestRunHookCallback_SessionEndFromSubagentIgnored(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "sub-sess",
		ConvID: "conv-sub",
		Status: StatusWorking,
	}))

	feedHook(t, "sub-sess", map[string]any{
		"session_id":      "conv-sub",
		"hook_event_name": "SessionEnd",
		"reason":          "other",
		"agent_id":        "agent-abc123",
		"agent_type":      "Explore",
		"cwd":             dir,
	})

	got, err := LoadSessionState("sub-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusWorking, got.Status,
		"a subagent-context SessionEnd must not mark the main session exited")
	reason, err := db.GetSessionExitReason("sub-sess")
	require.NoError(t, err)
	assert.Equal(t, "", reason,
		"a subagent-context SessionEnd must not record an exit reason")
}

// A SessionEnd for a conversation tclaude has never tracked must not
// auto-register a session row. One-shot headless claude invocations
// (`claude -p`, `claude mcp get`, …) fire SessionEnd(other) with a
// fresh conv-id per run; registering them created instant exited rows
// and fired an "Exited" notification per run — the agentd plugin
// checker's per-minute probes notified the user every 60 seconds.
func TestRunHookCallback_SessionEndUntrackedConvNotRegistered(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	feedHook(t, "", map[string]any{
		"session_id":      "deadbeef-0355-4e23-9283-4af96443a58f",
		"hook_event_name": "SessionEnd",
		"reason":          "other",
		"cwd":             dir,
	})

	state, err := FindSessionByConvID("deadbeef-0355-4e23-9283-4af96443a58f")
	require.NoError(t, err)
	assert.Nil(t, state,
		"a never-tracked conv's SessionEnd must not auto-register a session row")
	exists, err := SessionExists("deadbeef")
	require.NoError(t, err)
	assert.False(t, exists, "no row may be created under the truncated conv-id either")
}

// Hooks from a FOREIGN claude process — a one-shot headless run
// (`claude -p`, `claude mcp get`, …) launched from the session's own
// Bash, inheriting TCLAUDE_SESSION_ID but carrying its own throwaway
// conv-id — must be dropped wholesale: no status flip, no exit reason,
// no conv-id advance (the conv-advance path is what migrated agent
// identity onto plugin-probe convs in production).
func TestRunHookCallback_ForeignProcessHooksIgnored(t *testing.T) {
	for _, event := range []struct {
		name    string
		payload map[string]any
	}{
		{"SessionEnd", map[string]any{"hook_event_name": "SessionEnd", "reason": "other"}},
		{"Stop", map[string]any{"hook_event_name": "Stop"}},
		{"UserPromptSubmit", map[string]any{"hook_event_name": "UserPromptSubmit"}},
		{"SessionStart(startup)", map[string]any{"hook_event_name": "SessionStart", "source": "startup"}},
	} {
		t.Run(event.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			db.ResetForTest()
			t.Cleanup(db.ResetForTest)

			require.NoError(t, SaveSessionState(&SessionState{
				ID:     "host-sess",
				ConvID: "conv-host",
				Status: StatusWorking,
			}))

			payload := map[string]any{"session_id": "conv-foreign", "cwd": dir}
			maps.Copy(payload, event.payload)
			feedHook(t, "host-sess", payload)

			got, err := LoadSessionState("host-sess")
			require.NoError(t, err)
			assert.Equal(t, StatusWorking, got.Status,
				"a foreign process's %s must not change the host session's status", event.name)
			assert.Equal(t, "conv-host", got.ConvID,
				"a foreign process's %s must not advance the host session's conv-id", event.name)
			reason, err := db.GetSessionExitReason("host-sess")
			require.NoError(t, err)
			assert.Equal(t, "", reason, "no exit reason from a foreign process's %s", event.name)
		})
	}
}

// A shell row (--harness shell) has no ConvID, ever, so the
// foreign-process guard above — gated on state.ConvID != "" — can never
// engage for one. runNewShell still exports TCLAUDE_SESSION_ID (goto/focus
// need it), so a headless coding-harness run launched from inside the
// shell (`claude -p "hi"`) inherits it and its hooks land against the
// shell's row. Without the harness-gate this hijacks the row: the
// throwaway conv-id gets stamped onto it and it flips to "exited" when the
// foreign child ends, even though the shell itself is still alive.
func TestRunHookCallback_ShellRowIgnoresAllHooks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:      "shell-sess",
		Harness: ShellHarnessName,
		Status:  StatusRunning,
	}))

	feedHook(t, "shell-sess", map[string]any{
		"hook_event_name": "SessionEnd",
		"session_id":      "conv-throwaway",
		"reason":          "other",
		"cwd":             dir,
	})

	got, err := LoadSessionState("shell-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusRunning, got.Status,
		"a foreign process's hook must not change the shell row's status")
	assert.Equal(t, "", got.ConvID,
		"a foreign process's hook must not stamp a conv-id onto the shell row")
}

// The announced-transition path: a SessionStart whose source names an
// in-process conversation transition (clear/resume/compact) IS allowed
// to carry a new conv-id — it records the announcement and the session
// row advances. Later hooks carrying the announced conv-id pass the
// guard too (the migration-failure retry depends on that), while a
// conv-id that was never announced stays blocked.
func TestRunHookCallback_AnnouncedTransitionAdvancesConv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "trans-sess",
		ConvID: "conv-before",
		Status: StatusIdle,
	}))

	feedHook(t, "trans-sess", map[string]any{
		"session_id":      "conv-after",
		"hook_event_name": "SessionStart",
		"source":          "clear",
		"cwd":             dir,
	})

	got, err := LoadSessionState("trans-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-after", got.ConvID,
		"SessionStart(source=clear) must advance the tracked conv-id")

	pending, err := db.GetSessionPendingConv("trans-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-after", pending,
		"the transition must be recorded as pending_conv for the retry path")
}

// The migration-retry seam: when the session row could NOT advance at
// the transition SessionStart (e.g. a transient migration failure), a
// later ordinary hook carrying the ANNOUNCED conv-id must still be
// processed — pending_conv is what tells it apart from a foreign
// process's conv-id.
func TestRunHookCallback_PendingConvHookStillProcessed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "retry-sess",
		ConvID: "conv-old",
		Status: StatusIdle,
	}))
	// The transition was announced, but the row never advanced —
	// modeling a failed migration on the SessionStart hook.
	require.NoError(t, db.SetSessionPendingConv("retry-sess", "conv-new"))

	feedHook(t, "retry-sess", map[string]any{
		"session_id":      "conv-new",
		"hook_event_name": "UserPromptSubmit",
		"cwd":             dir,
	})

	got, err := LoadSessionState("retry-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusWorking, got.Status,
		"a hook carrying the announced conv-id must be processed, not dropped")
	assert.Equal(t, "conv-new", got.ConvID,
		"the announced conv-id may advance the row (the retry path)")
}

// An UNANNOUNCED in-process rotation — observed in production when Claude
// Code's /remote-control bridge handoff rotates the conversation to a fresh
// conv-id with only a SessionStart(source=startup) — must be accepted once
// the new conv's transcript proves lineage: its copied entries carry
// top-level session_id=<old conv> next to sessionId=<new conv>. Before the
// transcript exists (the rotation's SessionStart can fire first) the hook is
// still dropped; the next hook retries and advances the row.
func TestRunHookCallback_UnannouncedRotationVerifiedByTranscript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "bridge-sess",
		ConvID: "conv-old",
		Status: StatusIdle,
	}))

	transcript := filepath.Join(dir, "conv-new.jsonl")
	payload := map[string]any{
		"session_id":      "conv-new",
		"hook_event_name": "UserPromptSubmit",
		"transcript_path": transcript,
		"cwd":             dir,
	}

	// The transcript does not exist yet (SessionStart-before-copy race):
	// the hook must still be dropped as foreign.
	feedHook(t, "bridge-sess", payload)
	got, err := LoadSessionState("bridge-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-old", got.ConvID,
		"before the transcript exists the mismatched conv must stay blocked")
	assert.Equal(t, StatusIdle, got.Status,
		"before the transcript exists the mismatched hook must not flip status")

	// The rotated file appears: preamble records carrying only the new
	// conv-id, then history copied from the old conv (session_id keeps the
	// conv the entry was created under, sessionId names the file's conv).
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"custom-title","customTitle":"agent","sessionId":"conv-new"}`+"\n"+
			`{"type":"user","message":{"role":"user","content":"hi"},"session_id":"conv-old","sessionId":"conv-new"}`+"\n"+
			`{"type":"user","message":{"role":"user","content":"more"},"session_id":"conv-new","sessionId":"conv-new"}`+"\n"), 0o600))
	recordFollowerFacts(t, "conv-new", transcript)

	feedHook(t, "bridge-sess", payload)

	got, err = LoadSessionState("bridge-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-new", got.ConvID,
		"a transcript-verified continuation must advance the tracked conv-id")
	assert.Equal(t, StatusWorking, got.Status,
		"the verified hook must be processed normally, not dropped")

	pending, err := db.GetSessionPendingConv("bridge-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-new", pending,
		"the verified rotation must be recorded as pending_conv for the retry path")
}

// The bridge rotation's OWN SessionStart(source=startup) — the exact event
// the /remote-control handoff announces itself with — must be accepted once
// the transcript verifies, advance the row, and NOT instant-enroll the
// rotated conv as a fresh agent: by source alone it looks like a fresh boot,
// but it is a rotation, and promoting it would resurrect a deliberately
// retired actor the same way the source=clear promotion regression (#407)
// did. Enrollment stays with the reaper backstop.
func TestRunHookCallback_VerifiedRotationSessionStartDoesNotEnroll(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "bridge-sess",
		ConvID: "conv-old",
		Status: StatusWorking,
	}))

	transcript := filepath.Join(dir, "conv-new.jsonl")
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"user","message":{"role":"user","content":"hi"},"session_id":"conv-old","sessionId":"conv-new"}`+"\n"), 0o600))
	recordFollowerFacts(t, "conv-new", transcript)

	feedHook(t, "bridge-sess", map[string]any{
		"session_id":      "conv-new",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"transcript_path": transcript,
		"cwd":             dir,
	})

	got, err := LoadSessionState("bridge-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-new", got.ConvID,
		"the rotation's own SessionStart must advance the tracked conv-id once verified")

	agentState, err := db.AgentState("conv-new")
	require.NoError(t, err)
	assert.NotEqual(t, db.AgentStateActive, agentState,
		"a verified rotation's SessionStart must not instant-enroll the rotated conv as a fresh agent")
}

// Hooks read lineage from what the transcript follower recorded, never from
// the transcript. Before the follower has folded the rotated file the
// marker is unknown, so the hook fails closed to the ordinary foreign drop;
// once it is recorded, the next hook is admitted as the continuation.
func TestRunHookCallback_ContinuationNeedsTheFollowersFacts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "facts-sess",
		ConvID: "conv-old",
		Status: StatusIdle,
	}))
	transcript := filepath.Join(dir, "conv-new.jsonl")
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"user","message":{"role":"user","content":"hi"},"session_id":"conv-old","sessionId":"conv-new"}`+"\n"), 0o600))
	hook := map[string]any{
		"session_id":      "conv-new",
		"hook_event_name": "UserPromptSubmit",
		"transcript_path": transcript,
		"cwd":             dir,
	}

	feedHook(t, "facts-sess", hook)
	got, err := LoadSessionState("facts-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-old", got.ConvID, "no recorded facts yet: the hook is dropped as foreign")

	recordFollowerFacts(t, "conv-new", transcript)
	feedHook(t, "facts-sess", hook)
	got, err = LoadSessionState("facts-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-new", got.ConvID, "once the follower recorded the marker, the rotation is admitted")
}

// A genuinely foreign transcript — every entry created under the foreign
// conv's own id — must NOT pass the lineage check, even when the file
// exists and is readable: a `claude -p` one-shot in the same cwd stays
// blocked exactly as before.
func TestRunHookCallback_ForeignTranscriptStillIgnored(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "host-sess",
		ConvID: "conv-host",
		Status: StatusWorking,
	}))

	transcript := filepath.Join(dir, "conv-oneshot.jsonl")
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"user","message":{"role":"user","content":"quoting conv-host in content"},"session_id":"conv-oneshot","sessionId":"conv-oneshot"}`+"\n"), 0o600))

	feedHook(t, "host-sess", map[string]any{
		"session_id":      "conv-oneshot",
		"hook_event_name": "Stop",
		"transcript_path": transcript,
		"cwd":             dir,
	})

	got, err := LoadSessionState("host-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-host", got.ConvID,
		"a foreign one-shot's conv-id must not advance the row")
	assert.Equal(t, StatusWorking, got.Status,
		"a foreign one-shot's Stop must not flip the host session's status")
}

// PostCompact is exempt from the foreign-process guard: it may
// legitimately arrive carrying a rotated conv-id (compaction can
// rotate the conversation before the SessionStart(compact) is
// processed). It may reset per-env-session post-compaction state, but a
// mismatched conv-id must not let a foreign child overwrite the host's model.
// The observable proof the event still passed the guard: the nudged_pct ladder
// is zeroed while the model remains unchanged.
func TestRunHookCallback_PostCompactExemptFromForeignGuard(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:      "pc-sess",
		ConvID:  "conv-pc",
		Status:  StatusWorking,
		Harness: harness.CodexName,
	}))
	require.NoError(t, db.SetNudgedPct("pc-sess", 70),
		"precondition: nudged_pct stamped")
	require.NoError(t, db.UpdateContextSnapshot("pc-sess", 80, 150_000, 10_000, 200_000),
		"precondition: context snapshot stamped")
	require.NoError(t, db.UpdateSessionModelSlug("pc-sess", "gpt-5.4"),
		"precondition: host model stamped")

	feedHook(t, "pc-sess", map[string]any{
		"session_id":      "conv-pc-rotated",
		"hook_event_name": "PostCompact",
		"trigger":         "manual",
		"cwd":             dir,
		"model":           "gpt-5.5",
	})

	nudged, err := db.GetNudgedPct("pc-sess")
	require.NoError(t, err)
	assert.Zero(t, nudged,
		"PostCompact with a rotated conv-id must still reset post-compaction state")

	got, err := LoadSessionState("pc-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusWorking, got.Status,
		"a foreign manual PostCompact must not mark the tracked host idle")
	assert.Equal(t, "conv-pc", got.ConvID,
		"PostCompact must not advance the conv-id (its case returns early)")
	snap, err := db.GetContextSnapshot("pc-sess")
	require.NoError(t, err)
	assert.Zero(t, snap.ContextPct,
		"PostCompact must clear the pre-compaction percentage")
	assert.Zero(t, snap.TokensInput,
		"PostCompact must clear the pre-compaction input-token count")
	assert.Zero(t, snap.TokensOutput,
		"PostCompact must clear the pre-compaction output-token count")
	assert.Equal(t, int64(200_000), snap.ContextWindowSize,
		"PostCompact preserves the model context-window size")
	assert.Equal(t, "gpt-5.4", snap.Model,
		"a mismatched PostCompact must not overwrite the host model")
	assert.Equal(t, "gpt-5.4", snap.ModelID,
		"a mismatched PostCompact must not overwrite the resume-safe model id")
}

// A SessionStart carrying agent_id fired inside a subagent. Subagents
// share the main session's conv-id, so the foreign-process guard can't
// catch them — agent_id is the discriminator. It must not flip a
// working main session to idle, and must not clear a recorded exit
// reason.
func TestRunHookCallback_SessionStartFromSubagentIgnored(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "substart-sess",
		ConvID: "conv-substart",
		Status: StatusWorking,
	}))

	feedHook(t, "substart-sess", map[string]any{
		"session_id":      "conv-substart",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"agent_id":        "agent-xyz",
		"agent_type":      "Explore",
		"cwd":             dir,
	})

	got, err := LoadSessionState("substart-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusWorking, got.Status,
		"a subagent-context SessionStart must not flip the main session to idle")
}

// A SessionEnd hook with a real exit reason records that reason so the
// dashboard can tell this clean exit from an unexpected death.
func TestRunHookCallback_SessionEndRecordsExitReason(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "end-sess",
		ConvID: "conv-end",
		Status: StatusIdle,
	}))

	feedHook(t, "end-sess", map[string]any{
		"session_id":      "conv-end",
		"hook_event_name": "SessionEnd",
		"reason":          "logout",
		"cwd":             dir,
	})

	got, err := LoadSessionState("end-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusExited, got.Status, "SessionEnd(logout) marks the session exited")

	reason, err := db.GetSessionExitReason("end-sess")
	require.NoError(t, err)
	assert.Equal(t, "logout", reason,
		"a graceful SessionEnd records its reason")
	audit, err := db.ListAuditLog(db.AuditLogFilter{Verb: db.AuditVerbAgentExit})
	require.NoError(t, err)
	require.Len(t, audit, 1)
	assert.Equal(t, db.AgentExitObserverHook, audit[0].Observer)
	assert.Equal(t, db.AgentExitCauseNormal, audit[0].CauseKind)
	assert.Equal(t, "logout", audit[0].Reason)
}

// SessionStart clears any stale exit_reason: a resumed session is alive
// again, so a reason left over from a previous exit (or a reaper
// 'unexpected' stamp) must not linger to mislabel a later death.
func TestRunHookCallback_SessionStartClearsExitReason(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "start-sess",
		ConvID: "conv-start",
		Status: StatusExited,
	}))
	// The row carries a stale reason from a previous death.
	require.NoError(t, db.SetSessionExitReason("start-sess", "unexpected"))

	feedHook(t, "start-sess", map[string]any{
		"session_id":      "conv-start",
		"hook_event_name": "SessionStart",
		"cwd":             dir,
	})

	got, err := LoadSessionState("start-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusIdle, got.Status, "SessionStart sets the session idle")

	reason, err := db.GetSessionExitReason("start-sess")
	require.NoError(t, err)
	assert.Equal(t, "", reason,
		"SessionStart must clear the stale exit_reason — the session is alive again")
}

// A StopFailure hook (turn ended in an API/auth/billing error) flips the
// session row to Status="error" with the error_type in status_detail.
func TestRunHookCallback_StopFailureMarksError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "err-sess",
		ConvID: "conv-err",
		Status: StatusWorking,
	}))

	feedHook(t, "err-sess", map[string]any{
		"session_id":      "conv-err",
		"hook_event_name": "StopFailure",
		"error_type":      "rate_limit",
		"error_message":   "Rate limit exceeded. Retry in 60s.",
		"cwd":             dir,
	})

	got, err := LoadSessionState("err-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusError, got.Status,
		"StopFailure must mark the session errored")
	assert.Equal(t, "rate_limit", got.StatusDetail,
		"error_type must land in status_detail")
}

// A StopFailure with no error_type (CC always sends one, but be
// defensive) falls back to a non-empty "unknown" detail.
func TestRunHookCallback_StopFailureMissingTypeDefaultsUnknown(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "err-sess2",
		ConvID: "conv-err2",
		Status: StatusWorking,
	}))

	feedHook(t, "err-sess2", map[string]any{
		"session_id":      "conv-err2",
		"hook_event_name": "StopFailure",
		"cwd":             dir,
	})

	got, err := LoadSessionState("err-sess2")
	require.NoError(t, err)
	assert.Equal(t, StatusError, got.Status)
	assert.Equal(t, "unknown", got.StatusDetail,
		"a StopFailure with no error_type falls back to 'unknown'")
}

// The error status is transient, not sticky: the next normal hook event
// after a StopFailure overwrites it. A rate-limited agent that is later
// nudged/retried leaves the error state on its own — nothing else has
// to reset it.
func TestRunHookCallback_ErrorClearedByNextEvent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "err-sess3",
		ConvID: "conv-err3",
		Status: StatusWorking,
	}))

	feedHook(t, "err-sess3", map[string]any{
		"session_id":      "conv-err3",
		"hook_event_name": "StopFailure",
		"error_type":      "server_error",
		"cwd":             dir,
	})
	got, err := LoadSessionState("err-sess3")
	require.NoError(t, err)
	require.Equal(t, StatusError, got.Status, "precondition: session is errored")

	// The retry: CC fires UserPromptSubmit for the new turn.
	feedHook(t, "err-sess3", map[string]any{
		"session_id":      "conv-err3",
		"hook_event_name": "UserPromptSubmit",
		"cwd":             dir,
	})
	got, err = LoadSessionState("err-sess3")
	require.NoError(t, err)
	assert.Equal(t, StatusWorking, got.Status,
		"the next normal hook event must clear the error status back to working")
	assert.Equal(t, "UserPromptSubmit", got.StatusDetail,
		"the next event overwrites status_detail with its own — the stale error_type is gone")
}

// A Notification hook with notification_type=idle_prompt flips the
// session back to idle. This is the only signal we get after the user
// cancels an in-flight turn with Escape — CC fires no dedicated
// interrupt hook (anthropics/claude-code#11189, closed as not-planned).
// Without this handler the dashboard would stay stuck at e.g.
// "working: UserPromptSubmit" indefinitely.
func TestRunHookCallback_NotificationIdlePromptClearsWorking(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:           "idle-sess",
		ConvID:       "conv-idle",
		Status:       StatusWorking,
		StatusDetail: "UserPromptSubmit",
	}))

	feedHook(t, "idle-sess", map[string]any{
		"session_id":        "conv-idle",
		"hook_event_name":   "Notification",
		"notification_type": "idle_prompt",
		"cwd":               dir,
	})

	got, err := LoadSessionState("idle-sess")
	require.NoError(t, err)
	assert.Equal(t, StatusIdle, got.Status,
		"idle_prompt must transition the session back to idle")
	assert.Equal(t, "", got.StatusDetail,
		"idle_prompt must clear the stale status_detail (e.g. 'UserPromptSubmit')")
}

func TestRunHookCallback_NotificationIdlePromptDoesNotAnnounceIdleWithBackgroundWork(t *testing.T) {
	tests := []struct {
		name       string
		subagents  db.SubagentSet
		bgShells   db.BgShellSet
		wantDetail string
	}{
		{
			name: "live sub-agent",
			subagents: db.SubagentSet{
				"agent-live": {Type: "Explore", Seen: time.Now()},
			},
			wantDetail: "1 subagents running",
		},
		{
			name: "background shell",
			bgShells: db.BgShellSet{
				"shell-live": {Command: "go test ./...", Seen: time.Now()},
			},
			wantDetail: "1 background shell running",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			db.ResetForTest()
			t.Cleanup(db.ResetForTest)

			var notifiedTo []string
			prev := notifyOnStateTransition
			notifyOnStateTransition = func(_, _, _, to, _, _, _ string) {
				notifiedTo = append(notifiedTo, to)
			}
			t.Cleanup(func() { notifyOnStateTransition = prev })

			require.NoError(t, SaveSessionState(&SessionState{
				ID:           "idle-work-sess",
				ConvID:       "conv-idle-work",
				Status:       StatusWorking,
				StatusDetail: "UserPromptSubmit",
				Subagents:    tt.subagents,
				BgShells:     tt.bgShells,
			}))

			feedHook(t, "idle-work-sess", map[string]any{
				"session_id":        "conv-idle-work",
				"hook_event_name":   "Notification",
				"notification_type": "idle_prompt",
				"cwd":               dir,
			})

			got, err := LoadSessionState("idle-work-sess")
			require.NoError(t, err)
			assert.Equal(t, StatusMainAgentIdle, got.Status)
			assert.Equal(t, tt.wantDetail, got.StatusDetail)
			assert.NotContains(t, notifiedTo, StatusIdle,
				"the generic idle notification must not fire while background work is active")
		})
	}
}

// mustEnsureAgent registers conv as an agent (the catch-all ensure), failing
// the test on error. The actor-table successor to the old db.EnrollAgent.
func mustEnsureAgent(t *testing.T, conv string) {
	t.Helper()
	_, _, err := db.EnsureAgentForConv(conv, "test")
	require.NoError(t, err)
}

// TestNeedsIdentityMigration pins the predicate that decides whether a
// conv-id rotation should migrate agent identity — and, crucially, that
// it stays true until the migration actually commits (the retry
// condition) and flips false once a succession edge exists. (bool, err)
// is the contract: the caller must not advance the conv-id when err is
// non-nil — see hook_callback.go's conv-id-update block.
func TestNeedsIdentityMigration(t *testing.T) {
	t.Run("active agent, fresh new conv, no edge -> migrate", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)
		mustEnsureAgent(t, "conv-old")
		got, err := needsIdentityMigration("conv-old", "conv-new")
		require.NoError(t, err)
		assert.True(t, got)
	})
	t.Run("plain (un-enrolled) old conv -> no migration", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)
		got, err := needsIdentityMigration("conv-old", "conv-new")
		require.NoError(t, err)
		assert.False(t, got, "a plain conversation's /clear must not migrate")
	})
	t.Run("retired old agent -> no migration", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)
		mustEnsureAgent(t, "conv-old")
		_, err := db.RetireAgent("conv-old", "test", "test")
		require.NoError(t, err)
		got, err := needsIdentityMigration("conv-old", "conv-new")
		require.NoError(t, err)
		assert.False(t, got)
	})
	t.Run("succession edge already recorded -> no retry", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)
		mustEnsureAgent(t, "conv-old")
		require.NoError(t, db.RecordConvSuccession("conv-old", "conv-new", "clear"))
		got, err := needsIdentityMigration("conv-old", "conv-new")
		require.NoError(t, err)
		assert.False(t, got,
			"once the migration committed (edge exists) the predicate must stop firing")
	})
	t.Run("new conv is already an agent -> no migration (collision guard)", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)
		mustEnsureAgent(t, "conv-old")
		mustEnsureAgent(t, "conv-new")
		got, err := needsIdentityMigration("conv-old", "conv-new")
		require.NoError(t, err)
		assert.False(t, got, "must not migrate onto a conv that already owns an identity")
	})
}

// A /clear carries the title conv_index holds for the old conversation and
// never reads the transcript for a fresher one: hooks do no transcript I/O.
// The transcript here names a newer direct /rename the follower has not
// indexed yet, and is unreadable besides; the migration must neither need it
// nor wait for it.
func TestMigrateClearedIdentityCarriesTheIndexedTitleWithoutReadingTheTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	const oldConv = "11111111-1111-1111-1111-111111111111"
	const newConv = "22222222-2222-2222-2222-222222222222"
	cwd := filepath.Join(home, "project")
	projectDir := convops.GetClaudeProjectPath(cwd)
	require.NoError(t, os.MkdirAll(projectDir, 0o755))
	path := filepath.Join(projectDir, oldConv+".jsonl")
	require.NoError(t, os.WriteFile(path,
		[]byte("{\"type\":\"custom-title\",\"customTitle\":\"unindexed-rename\"}\n"), 0o000))
	require.NoError(t, db.SetConvIndexCustomTitle(oldConv, "indexed-title", db.DefaultHarness))
	mustEnsureAgent(t, oldConv)

	start := time.Now()
	require.True(t, migrateClearedIdentity(&SessionState{ConvID: oldConv, Cwd: cwd}, newConv, HookAmbient{}))
	assert.Less(t, time.Since(start), 500*time.Millisecond, "the migration must not wait for the follower")
	actor, err := db.GetAgentByConv(newConv)
	require.NoError(t, err)
	require.NotNil(t, actor)
	assert.Equal(t, "indexed-title", actor.PendingName)
}

// TestRunHookCallback_ClearMigratesAgentIdentity drives the full hook
// callback for a post-/clear SessionStart(source=clear) and asserts the
// agent's group identity migrated from the old conv-id to the new one —
// the issue #192 fix, exercised through runHookCallback itself.
func TestRunHookCallback_ClearMigratesAgentIdentity(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	const sessionID, oldConv, newConv = "clear-mig-sess", "conv-clear-old", "conv-clear-new"

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     sessionID,
		ConvID: oldConv,
		Status: StatusIdle,
	}))
	// The old conv is an agent: a group member (AddAgentGroupMember
	// enrolls it).
	gID, err := db.CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: gID, ConvID: oldConv}))

	feedHook(t, sessionID, map[string]any{
		"session_id":      newConv,
		"hook_event_name": "SessionStart",
		"source":          "clear",
		"cwd":             dir,
	})

	// The session row now follows the /clear rotation.
	got, err := LoadSessionState(sessionID)
	require.NoError(t, err)
	assert.Equal(t, newConv, got.ConvID, "session row should follow the /clear rotation")

	// Group membership is agent-keyed (JOH-26): it was never rekeyed across the
	// /clear — it belongs to the actor, reachable from the new conv (and from
	// the old one, which is the same actor). No membership row moved.
	newGroups, err := db.ListGroupsForConv(newConv)
	require.NoError(t, err)
	require.Len(t, newGroups, 1, "new conv resolves to the group member")
	assert.Equal(t, "alpha", newGroups[0].Name)
	oldGroups, err := db.ListGroupsForConv(oldConv)
	require.NoError(t, err)
	require.Len(t, oldGroups, 1, "the predecessor generation resolves to the same member actor")
	assert.Equal(t, "alpha", oldGroups[0].Name)

	// The predecessor stays a generation of the still-active actor (actor-level
	// model, JOH-26 PR3c): both old and new resolve to the same live agent —
	// the old conv is NOT a standalone retired entry, it is reachable via the
	// succession edge / séance. The succession edge old→new is still recorded.
	oldState, err := db.AgentState(oldConv)
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateActive, oldState, "the predecessor resolves to the still-active actor, not a retired entry")
	oldAgent, err := db.AgentIDForConv(oldConv)
	require.NoError(t, err)
	newAgent, err := db.AgentIDForConv(newConv)
	require.NoError(t, err)
	assert.Equal(t, oldAgent, newAgent, "both generations resolve to the same actor")
	succ, err := db.GetConvSuccessor(oldConv)
	require.NoError(t, err)
	assert.Equal(t, newConv, succ, "succession edge old→new should be recorded")
}

// A SessionStart from a tclaude-launched session (TCLAUDE_SESSION_ID
// set) instant-enrolls its conversation as an agent — so a regular
// terminal-launched conv (`tclaude conv new`) surfaces on the dashboard
// the moment it boots, instead of waiting for the reaper's online sweep.
func TestRunHookCallback_SessionStartEnrollsLaunchedConv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:      "start-sess",
		ConvID:  "conv-start",
		Status:  StatusIdle,
		Created: time.Date(2026, time.July, 28, 12, 17, 33, 0, time.UTC),
	}))

	pre, err := db.AgentState("conv-start")
	require.NoError(t, err)
	require.Equal(t, db.AgentStateNone, pre, "pre: a plain conversation, not yet an agent")

	feedHook(t, "start-sess", map[string]any{
		"session_id":      "conv-start",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"cwd":             dir,
	})

	post, err := db.AgentState("conv-start")
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateActive, post,
		"a SessionStart from a tclaude-launched session must instant-enroll the conv as an agent")
	actor, err := db.GetAgentByConv("conv-start")
	require.NoError(t, err)
	require.NotNil(t, actor)
	assert.True(t, strings.HasPrefix(actor.PendingName, "20260728-1217-"), actor.PendingName)
	assert.True(t, IsFreeFloatingAgentName(actor.PendingName))
}

func TestRunHookCallback_CodexSessionStartBindsWarmingAppServerAfterTUI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID: "codex-launch", ConvID: "thread-1", Status: StatusIdle, Harness: harness.CodexName,
	}))
	require.NoError(t, db.UpsertCodexAppServerRuntime(db.CodexAppServerRuntime{
		Generation: "generation-1", LaunchID: "codex-launch", AgentID: "agent-1",
		ConvID: "thread-1", SocketPath: "/tmp/app.sock", State: db.CodexAppServerWarming,
	}))

	feedHook(t, "codex-launch", map[string]any{
		"session_id": "thread-1", "hook_event_name": "SessionStart",
		"source": "startup", "cwd": dir,
	})

	runtime, err := db.GetCodexAppServerRuntime("generation-1")
	require.NoError(t, err)
	require.NotNil(t, runtime)
	assert.Equal(t, "thread-1", runtime.ThreadID,
		"the validated TUI hook is the pre-dial app-server binding barrier")
}

func TestRunHookCallback_SessionStartNamesActorPreEnrolledByReconcile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:      "reconciled-start-sess",
		ConvID:  "conv-reconciled-start",
		Status:  StatusIdle,
		Created: time.Date(2026, time.July, 28, 12, 17, 33, 0, time.UTC),
	}))
	agentID, created, err := db.EnsureAgentForConv("conv-reconciled-start", "online-reconcile")
	require.NoError(t, err)
	require.True(t, created)

	feedHook(t, "reconciled-start-sess", map[string]any{
		"session_id":      "conv-reconciled-start",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"cwd":             dir,
	})

	actor, err := db.GetAgent(agentID)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(actor.PendingName, "20260728-1217-"), actor.PendingName)
	assert.True(t, IsFreeFloatingAgentName(actor.PendingName))
}

// Instant enrollment must be retirement-safe: a conv the human
// deliberately retired stays retired even when its session fires a fresh
// SessionStart (e.g. a /clear or a reattach). EnrollAgent is INSERT OR
// IGNORE, so it never un-retires.
func TestRunHookCallback_SessionStartDoesNotResurrectRetired(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "retd-sess",
		ConvID: "conv-retd",
		Status: StatusIdle,
	}))
	mustEnsureAgent(t, "conv-retd")
	_, err := db.RetireAgent("conv-retd", "human", "no thanks")
	require.NoError(t, err)

	feedHook(t, "retd-sess", map[string]any{
		"session_id":      "conv-retd",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"cwd":             dir,
	})

	post, err := db.AgentState("conv-retd")
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateRetired, post,
		"a retired conv must stay retired across a SessionStart — instant enroll is INSERT OR IGNORE")
}

// A SessionStart carrying agent_id was fired from inside a subagent; it
// returns early (the main thread is unaffected) and must NOT, on its
// own, enroll the conversation. The main session's own SessionStart is
// what enrolls — this guards against a subagent hook standing in for it.
func TestRunHookCallback_SubagentSessionStartDoesNotEnroll(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "sub-sess",
		ConvID: "conv-sub",
		Status: StatusWorking,
	}))

	feedHook(t, "sub-sess", map[string]any{
		"session_id":      "conv-sub",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"agent_id":        "sub-1",
		"cwd":             dir,
	})

	post, err := db.AgentState("conv-sub")
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateNone, post,
		"a subagent SessionStart (agent_id set) must not enroll the main conv on its own")
}

// For Claude/default sessions, instant enrollment is gated to SessionStart so
// the per-hook subprocess does not attempt an enrollment write on every tool
// event. A mid-turn hook (here UserPromptSubmit) on a not-yet-enrolled conv
// must not enroll it — the reaper's online sweep is the backstop for any
// session that somehow never fired a SessionStart.
func TestRunHookCallback_NonSessionStartDoesNotEnroll(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "mid-sess",
		ConvID: "conv-mid",
		Status: StatusIdle,
	}))

	feedHook(t, "mid-sess", map[string]any{
		"session_id":      "conv-mid",
		"hook_event_name": "UserPromptSubmit",
		"cwd":             dir,
	})

	post, err := db.AgentState("conv-mid")
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateNone, post,
		"only SessionStart instant-enrolls; a mid-turn hook must not")
}

// taskSignalEnv points TCLAUDE_TASK_SIGNAL at a writable path under
// CacheDir (the only directory handleTaskSignal accepts) so a test can
// run hooks "in task mode". It returns the signal-file path. XDG_CACHE_HOME
// is redirected under the test's temp dir so the run stays hermetic.
func taskSignalEnv(t *testing.T, tmp string) string {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	require.NoError(t, os.MkdirAll(common.CacheDir(), 0o755))
	sig := filepath.Join(common.CacheDir(), "task-signal.json")
	t.Setenv("TCLAUDE_TASK_SIGNAL", sig)
	return sig
}

// The task-runner exemption: `tclaude task run` reuses ONE env-session
// across a sequence of independent conversations (one per task in
// TODO.md), so the tracked conv-id legitimately rotates at every task
// boundary via a plain SessionStart(source=startup). The foreign-process
// guard would otherwise read that rotation as a foreign one-shot and drop
// it — wedging the runner on its second task (the #284 regression Mikael
// reported). With TCLAUDE_TASK_SIGNAL set, the rotation must advance the
// row instead. This is the exact inverse of
// TestRunHookCallback_ForeignProcessHooksIgnored, which uses the same
// setup WITHOUT task mode and asserts the drop.
func TestRunHookCallback_TaskRunnerConvRotationAdvances(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	taskSignalEnv(t, dir)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "tasks-abc",
		ConvID: "conv-task1",
		Status: StatusWorking,
	}))

	feedHook(t, "tasks-abc", map[string]any{
		"session_id":      "conv-task2",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"cwd":             dir,
	})

	got, err := LoadSessionState("tasks-abc")
	require.NoError(t, err)
	assert.Equal(t, "conv-task2", got.ConvID,
		"in task mode a fresh-conv SessionStart must advance the tracked conv-id, not be dropped as foreign")
}

// In task mode the per-task conversations are throwaway task executions,
// not managed agents: instant enrollment must be skipped so the runner
// does not flood the agent roster with one enrollment per task (and so the
// conv-advance above stays a plain advance rather than firing an identity
// migration every task boundary).
func TestRunHookCallback_TaskRunnerSessionStartDoesNotEnroll(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	taskSignalEnv(t, dir)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "tasks-xyz",
		ConvID: "conv-task1",
		Status: StatusWorking,
	}))

	feedHook(t, "tasks-xyz", map[string]any{
		"session_id":      "conv-task2",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"cwd":             dir,
	})

	post, err := db.AgentState("conv-task2")
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateNone, post,
		"a task-runner per-task conv must not be instant-enrolled as an agent")
}

// End-to-end regression for Mikael's symptom: the runner waits on the Stop
// hook to write the signal file that drives the hands-free /exit between
// tasks. Pre-fix, task 2's hooks (a fresh conv under the same env-session)
// were all dropped as foreign, so the Stop signal never landed and the run
// hung. Here task 2 boots (SessionStart rotates the row) and finishes
// (Stop) — the signal file must be written with task 2's report.
func TestRunHookCallback_TaskRunnerStopWritesSignalAfterRotation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	sig := taskSignalEnv(t, dir)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:     "tasks-run",
		ConvID: "conv-task1",
		Status: StatusWorking,
	}))

	// Task 2 boots under the same env-session with a fresh conv-id.
	feedHook(t, "tasks-run", map[string]any{
		"session_id":      "conv-task2",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"cwd":             dir,
	})
	// Task 2 finishes — the Stop hook the runner is waiting on.
	feedHook(t, "tasks-run", map[string]any{
		"session_id":             "conv-task2",
		"hook_event_name":        "Stop",
		"last_assistant_message": "task 2 done",
		"cwd":                    dir,
	})

	data, err := os.ReadFile(sig)
	require.NoError(t, err, "the Stop hook must write the task signal file")
	var signal TaskSignal
	require.NoError(t, json.Unmarshal(data, &signal))
	assert.Equal(t, "Stop", signal.Event)
	assert.Equal(t, "conv-task2", signal.SessionID)
	assert.Equal(t, "task 2 done", signal.Report)
}

// A task-mode conv rotation must NEVER be treated as an agent-identity
// migration, even when the OLD conv is an active agent. The reaper's
// online-reconcile sweep (agentd) enrolls a task session's current conv
// each tick, so by the next task boundary the previous task's conv can be
// EnrollmentActive — which is the trigger needsIdentityMigration looks
// for. Without the task-mode exemption in the conv-advance switch, that
// would fire migrateClearedIdentity (retiring the old conv AND injecting a
// stray `/rename` into the running task pane). This pins the plain advance:
// the row moves on, the old conv is left untouched, and no succession edge
// is recorded.
func TestRunHookCallback_TaskRunnerRotationDoesNotMigrateIdentity(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	taskSignalEnv(t, dir)

	require.NoError(t, SaveSessionState(&SessionState{
		ID:          "tasks-mig",
		ConvID:      "conv-task1",
		TmuxSession: "tasks-mig", // a migration would send-keys into this pane
		Status:      StatusWorking,
	}))
	// Simulate the reaper having registered task 1's conv as a live agent.
	mustEnsureAgent(t, "conv-task1")

	feedHook(t, "tasks-mig", map[string]any{
		"session_id":      "conv-task2",
		"hook_event_name": "SessionStart",
		"source":          "startup",
		"cwd":             dir,
	})

	got, err := LoadSessionState("tasks-mig")
	require.NoError(t, err)
	assert.Equal(t, "conv-task2", got.ConvID, "the rotation must plain-advance the row")

	oldEnr, err := db.AgentState("conv-task1")
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateActive, oldEnr,
		"a task rotation must NOT retire the old conv — it is not an identity migration")

	succ, err := db.GetConvSuccessor("conv-task1")
	require.NoError(t, err)
	assert.Equal(t, "", succ,
		"a task rotation must NOT record a succession edge old→new")
}

// In task mode the task runner owns its user-facing notifications, so the
// hook callback must stay silent for EVERY task-mode event — not only the
// Stop/ExitPlanMode ones handleTaskSignal consumes. Otherwise each task's
// hands-free auto-/exit fires a SessionEnd "Exited" banner and a multi-task
// run becomes a notification storm (reported by Mikael). The control half
// pins that an identical interactive SessionEnd (no task mode) still
// notifies — /exit is the normal lifecycle there and must not be silenced.
func TestRunHookCallback_TaskModeSuppressesNotifications(t *testing.T) {
	var calls int
	prev := notifyOnStateTransition
	notifyOnStateTransition = func(sessionID, convID, from, to, cwd, convTitle, harness string) {
		calls++
	}
	t.Cleanup(func() { notifyOnStateTransition = prev })

	feedExit := func(t *testing.T, sessionID, convID, dir string) {
		feedHook(t, sessionID, map[string]any{
			"session_id":      convID,
			"hook_event_name": "SessionEnd",
			"reason":          "logout",
			"cwd":             dir,
		})
	}

	t.Run("task mode stays silent", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)
		taskSignalEnv(t, dir)
		calls = 0

		require.NoError(t, SaveSessionState(&SessionState{
			ID: "tasks-quiet", ConvID: "conv-q", Status: StatusWorking,
		}))
		feedExit(t, "tasks-quiet", "conv-q", dir)

		got, err := LoadSessionState("tasks-quiet")
		require.NoError(t, err)
		assert.Equal(t, StatusExited, got.Status, "the task's exit must still be recorded")
		assert.Equal(t, 0, calls, "a task-mode SessionEnd must not fire a notification")
	})

	t.Run("interactive still notifies", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		t.Setenv("TCLAUDE_TASK_SIGNAL", "") // explicitly NOT task mode
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)
		calls = 0

		require.NoError(t, SaveSessionState(&SessionState{
			ID: "plain-sess", ConvID: "conv-p", Status: StatusWorking,
		}))
		feedExit(t, "plain-sess", "conv-p", dir)

		got, err := LoadSessionState("plain-sess")
		require.NoError(t, err)
		assert.Equal(t, StatusExited, got.Status)
		assert.Equal(t, 1, calls, "a normal interactive SessionEnd must still notify (control)")
	})
}

// After a clear, the title is restored with the harness's own in-pane rename,
// and with nothing when it has none: Gemini sends an unknown slash line to the
// model. A row naming no registered harness predates the column and is
// Claude Code's.
func TestClearedTitleRenameCommand(t *testing.T) {
	for name, want := range map[string]string{
		harness.DefaultName:  "/rename",
		harness.CopilotName:  "/rename",
		harness.PiName:       "/name",
		harness.CodexName:    "",
		harness.GeminiName:   "",
		harness.OpenCodeName: "",
		"":                   "/rename",
		"unregistered":       "/rename",
	} {
		assert.Equal(t, want, clearedTitleRenameCommand(name), "harness %q", name)
	}
}

type clearTitleStore struct {
	harness.ConvStore
	conv, title string
}

func (s *clearTitleStore) SetTitle(conv, title string) error {
	s.conv, s.title = conv, title
	return nil
}

func TestMigrateClearedIdentityRestoresTitleStore(t *testing.T) {
	t.Setenv("HOME", testutil.CanonicalTempDir(t))
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	const oldConv = "11111111-1111-1111-1111-111111111111"
	const newConv = "22222222-2222-2222-2222-222222222222"
	require.NoError(t, db.SetConvIndexCustomTitle(oldConv, "carried-title", harness.CodexName))
	mustEnsureAgent(t, oldConv)
	descriptor := *harness.MustGet(harness.CodexName)
	store := &clearTitleStore{ConvStore: descriptor.Convs}
	descriptor.Convs = store
	t.Cleanup(harness.RegisterForTest(&descriptor))
	require.True(t, migrateClearedIdentity(&SessionState{ConvID: oldConv, Harness: harness.CodexName}, newConv, HookAmbient{}))
	require.Equal(t, newConv, store.conv)
	require.Equal(t, "carried-title", store.title)
	row, err := db.GetConvIndex(newConv)
	require.NoError(t, err)
	require.Equal(t, "carried-title", row.CustomTitle)
}

func TestRunHookCallback_PickerResumeReinstatesRetiredConv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	seed := func(t *testing.T, sessionID, convID, boundConv string) {
		t.Helper()
		_, err := db.AllocateAgent(convID, "test")
		require.NoError(t, err)
		_, err = db.RetireAgent(convID, "test", "test")
		require.NoError(t, err)
		require.NoError(t, SaveSessionState(&SessionState{ID: sessionID, ConvID: boundConv, Status: StatusIdle, Created: time.Now()}))
	}
	stateOf := func(t *testing.T, convID string) string {
		t.Helper()
		state, err := db.AgentState(convID)
		require.NoError(t, err)
		return state
	}

	seed(t, "picker-sess", "conv-picked", "")
	feedHook(t, "picker-sess", map[string]any{
		"session_id":      "conv-picked",
		"hook_event_name": "SessionStart",
		"source":          "resume",
		"cwd":             dir,
	})
	assert.Equal(t, db.AgentStateActive, stateOf(t, "conv-picked"),
		"a conversation chosen in the picker can't be refused, so it must come back")

	// A resumed child running inside another conversation's pane reports the
	// same event, but the pane stays bound to its own conversation.
	seed(t, "busy-sess", "conv-child", "conv-host")
	feedHook(t, "busy-sess", map[string]any{
		"session_id":      "conv-child",
		"hook_event_name": "SessionStart",
		"source":          "resume",
		"cwd":             dir,
	})
	assert.Equal(t, db.AgentStateRetired, stateOf(t, "conv-child"))
}

// A second in-process rotation (A→B→C) copies A's entries before B's into
// C. With the session already on B, C must be admitted: every conv C
// continues is recorded, not just the first.
func TestRunHookCallback_SecondRotationInAChainIsAdmitted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	require.NoError(t, SaveSessionState(&SessionState{ID: "chain-sess", ConvID: "conv-b", Status: StatusIdle}))
	transcript := filepath.Join(dir, "conv-c.jsonl")
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"user","message":{"role":"user","content":"a"},"session_id":"conv-a","sessionId":"conv-c"}`+"\n"+
			`{"type":"user","message":{"role":"user","content":"b"},"session_id":"conv-b","sessionId":"conv-c"}`+"\n"), 0o600))
	recordFollowerFacts(t, "conv-c", transcript)

	feedHook(t, "chain-sess", map[string]any{
		"session_id":      "conv-c",
		"hook_event_name": "UserPromptSubmit",
		"transcript_path": transcript,
		"cwd":             dir,
	})
	got, err := LoadSessionState("chain-sess")
	require.NoError(t, err)
	assert.Equal(t, "conv-c", got.ConvID)
}

func TestRunHookCallback_ReservedLaunchBeforeFirstConvSave(t *testing.T) {
	dir := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)

	// The wrapper has a label but Codex has yet to report a conversation.
	const label = "spwn-reserved-start"
	const conv = "codex-startup-reserved-example"
	reserved := db.NewAgentID()
	require.NoError(t, db.InsertPendingSpawn(&db.PendingSpawn{Label: label, AgentID: reserved, Launching: true}))
	require.NoError(t, SaveSessionState(&SessionState{
		ID: label, Harness: harness.CodexName, Status: StatusIdle, Created: time.Now(),
	}))
	feedHook(t, label, map[string]any{
		"session_id": conv, "hook_event_name": "SessionStart", "source": "startup", "cwd": dir,
	})
	row, err := db.LoadSession(label)
	require.NoError(t, err)
	require.Equal(t, conv, row.ConvID)
	// Reconcile can also run between the first hook and the daemon's poll.
	id, _, err := db.EnsureAgentForConv(conv, "online-reconcile")
	require.NoError(t, err)
	require.Equal(t, reserved, id)
	claimed, err := db.ClaimPendingSpawnAndBindAgent(label, conv, reserved, "spawn")
	require.NoError(t, err)
	require.True(t, claimed)
}
