package agentd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// vibeHook delivers one payload the way tclaude's Vibe plugin hands it to
// the callback in the pane: Vibe's own vocabulary on stdin, the pane's
// TCLAUDE_SESSION_ID in the environment.
func vibeHook(t *testing.T, sessionID string, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	in, err := session.DecodePaneHookInput(raw)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, session.DispatchHookEvent(context.Background(), in, sessionID, session.LocalHookAmbient(), &out))
}

// A Vibe pane reports status, model and context use only through tclaude's
// Vibe plugin. Its events, in Vibe's own vocabulary, must drive the dashboard
// through a whole turn: launch, prompt, a tool behind an approval, a denied
// tool, the model's reply, and the settled turn.
func TestVibeStatus_TurnLifecycleModelAndContext(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	vibeHome := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", vibeHome)
	f := newFlow(t)
	f.HaveGroup("crew")
	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe"})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)
	conv := resp.ConvID
	mux := agentd.BuildDashboardHandlerForTest()
	state := func() dashState {
		t.Helper()
		a := findDashAgent(fetchDashSnapshot(t, mux), conv)
		require.NotNil(t, a, "agent %s missing from the dashboard", conv)
		return a.State
	}
	base := func(event string) map[string]any {
		return map[string]any{
			"hook_event_name": event, "session_id": conv, "parent_session_id": nil,
			"transcript_path": filepath.Join(vibeHome, "logs", "session", "unified", conv),
			"cwd":             filepath.Join(vibeHome, "work"),
		}
	}
	with := func(m map[string]any, kv ...any) map[string]any {
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}

	vibeHook(t, resp.Label, with(base("session_start"), "source", "startup", "agent_name", "default",
		"model", "mistral-large-4-0"))
	s := state()
	assert.Equal(t, session.StatusIdle, s.Status)
	assert.Equal(t, "mistral-large-4-0", s.Model, "the model Vibe chose itself, with no --model at spawn")
	assert.NotEmpty(t, s.LastHook)

	vibeHook(t, resp.Label, with(base("pre_agent"), "agent_name", "default", "input_kind", "user", "prompt", "run the tests"))
	assert.Equal(t, session.StatusWorking, state().Status)

	// Vibe runs pre_tool before it asks, and reports nothing when the human
	// approves: the wait ends when the tool does.
	vibeHook(t, resp.Label, with(base("pre_tool"), "tool_name", "file_system.bash", "tool_input", map[string]any{"command": "go test ./..."}))
	s = state()
	assert.Equal(t, session.StatusWorking, s.Status)
	assert.Equal(t, "bash", s.StatusDetail)
	vibeHook(t, resp.Label, with(base("notification"), "notification_type", "approval_requested",
		"message", "", "tool_name", "file_system.bash"))
	assert.Equal(t, session.StatusAwaitingPermission, state().Status)
	vibeHook(t, resp.Label, with(base("post_tool"), "tool_name", "file_system.bash", "tool_status", "success"))
	assert.Equal(t, session.StatusWorking, state().Status, "the approved tool finished")

	// A subagent's tools carry its own session id and change nothing here.
	sub := "c28d45ba-81b5-4c96-9b9e-003b14e49ced"
	vibeHook(t, resp.Label, with(base("pre_tool"), "session_id", sub, "parent_session_id", conv,
		"tool_name", "file_system.read_file"))
	s = state()
	assert.Equal(t, "bash", s.StatusDetail, "a subagent's tool is not the main agent's")
	assert.Equal(t, conv, findDashAgent(fetchDashSnapshot(t, mux), conv).ConvID)

	// A denied tool runs no post_tool; the model's next response ends the wait.
	vibeHook(t, resp.Label, with(base("pre_tool"), "tool_name", "file_system.bash", "tool_input", map[string]any{"command": "rm -rf build"}))
	vibeHook(t, resp.Label, with(base("notification"), "notification_type", "approval_requested", "tool_name", "file_system.bash"))
	assert.Equal(t, session.StatusAwaitingPermission, state().Status)
	vibeHook(t, resp.Label, with(base("post_llm"), "agent_name", "default", "finish_reason", "tool_calls",
		"usage", map[string]any{"total_tokens": 20_000}))
	assert.Equal(t, session.StatusWorking, state().Status, "a denial ends the wait at the next model response")

	// The session's first snapshot is saved; from then on the context meter
	// has a window to measure against.
	dir := filepath.Join(vibeHome, "logs", "session", "unified", conv)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "generations", "0000000000000012"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "CURRENT"),
		[]byte(`{"generation":"0000000000000012","session_id":"`+conv+`"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "generations", "0000000000000012", "runtime-state.json"),
		[]byte(`{"core_settings":{"context":{"model_facts":{"compaction_threshold":400000,"context_window":1048576}}},`+
			`"session_metadata":{"active_model":"mistral-medium-3-5"}}`), 0o600))
	vibeHook(t, resp.Label, with(base("post_llm"), "agent_name", "default", "finish_reason", "stop",
		"usage", map[string]any{"input_tokens": 99_000, "output_tokens": 1_000, "total_tokens": 100_000}))
	s = state()
	assert.InDelta(t, 25.0, s.ContextPct, 1e-9, "100k of the 400k Vibe compacts at")
	assert.Equal(t, int64(100_000), s.TokensInput)
	assert.Equal(t, "mistral-medium-3-5", s.Model, "a /model switch shows once Vibe saves it")

	vibeHook(t, resp.Label, with(base("post_agent"), "agent_name", "default", "response_text", "All green."))
	assert.Equal(t, session.StatusIdle, state().Status, "the settled turn is idle")

	vibeHook(t, resp.Label, with(base("notification"), "notification_type", "question_asked", "message", "Which branch?"))
	assert.Equal(t, session.StatusAwaitingInput, state().Status)
	vibeHook(t, resp.Label, with(base("notification"), "notification_type", "turn_failed"))
	assert.Equal(t, session.StatusIdle, state().Status, "a failed turn settles idle")
}

// Vibe's /clear closes the session and opens a new one, under a new id, in
// the same process. The plugin's session_end(clear) and session_start(clear)
// carry the agent's identity over to the new conversation, as Claude Code's
// /clear does.
func TestVibeStatus_ClearMovesTheAgentToTheNewSession(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	vibeHome := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", vibeHome)
	f := newFlow(t)
	f.HaveGroup("crew")
	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe"})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)
	old := resp.ConvID
	fresh := "d38d45ba-81b5-4c96-9b9e-003b14e49ced"
	event := func(name, conv string, kv ...any) map[string]any {
		m := map[string]any{"hook_event_name": name, "session_id": conv, "parent_session_id": nil, "cwd": "/w"}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	vibeHook(t, resp.Label, event("session_start", old, "source", "startup", "model", "mistral-large-4-0"))
	dir := filepath.Join(vibeHome, "logs", "session", "unified", old)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "generations", "0000000000000003"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "CURRENT"),
		[]byte(`{"generation":"0000000000000003","session_id":"`+old+`"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "generations", "0000000000000003", "runtime-state.json"),
		[]byte(`{"core_settings":{"context":{"model_facts":{"compaction_threshold":400000,"context_window":1048576}}}}`), 0o600))
	vibeHook(t, resp.Label, event("post_llm", old, "agent_name", "default", "usage", map[string]any{"total_tokens": 300_000}))
	mux := agentd.BuildDashboardHandlerForTest()
	a := findDashAgent(fetchDashSnapshot(t, mux), old)
	require.NotNil(t, a)
	assert.InDelta(t, 75.0, a.State.ContextPct, 1e-9)

	vibeHook(t, resp.Label, event("session_end", old, "reason", "clear"))
	vibeHook(t, resp.Label, event("session_start", fresh, "source", "clear", "model", "mistral-large-4-0"))

	members := f.ListGroupMembers("crew")
	m := findMember(members, fresh)
	require.NotNil(t, m, "the cleared agent is a member under its new session id; got %+v", members)
	assert.True(t, m.Online)
	assert.Nil(t, findMember(members, old), "the old session id leaves the roster")

	a = findDashAgent(fetchDashSnapshot(t, mux), fresh)
	require.NotNil(t, a)
	assert.Zero(t, a.State.ContextPct, "the cleared conversation's meter does not carry over")
	assert.Zero(t, a.State.TokensInput)
}
