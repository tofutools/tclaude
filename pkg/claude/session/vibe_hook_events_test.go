package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

const vibeTestSession = "a18d45ba-81b5-4c96-9b9e-003b14e49ced"

func decodeVibeHookForTest(t *testing.T, raw string) HookCallbackInput {
	t.Helper()
	in, err := DecodeHookCallbackInput([]byte(raw))
	require.NoError(t, err)
	return in
}

// The payloads below are the shapes Vibe 3.2.9 sent tclaude's plugin in a
// recorded run (trimmed to the fields that matter).
func TestNormalizeVibeHookEvent(t *testing.T) {
	in := decodeVibeHookForTest(t, `{"hook_event_name":"session_start","session_id":"`+vibeTestSession+`",`+
		`"transcript_path":"/home/u/.vibe/logs/session/unified/`+vibeTestSession+`","cwd":"/w","parent_session_id":null,"source":"startup","agent_name":"default","model":"mistral-large-4-0"}`)
	assert.Equal(t, "SessionStart", in.HookEventName)
	assert.Equal(t, "session_start", in.NativeHookEvent)
	assert.Equal(t, "startup", in.Source)
	assert.Equal(t, "mistral-large-4-0", in.Model)
	assert.Equal(t, vibeTestSession, in.ConvID)
	assert.Empty(t, in.TranscriptPath, "Vibe's is a store directory, not a conversation file")

	in = decodeVibeHookForTest(t, `{"hook_event_name":"session_start","session_id":"s","source":"fork"}`)
	assert.Equal(t, "resume", in.Source, "a fork continues the pane under another session id")

	in = decodeVibeHookForTest(t, `{"session_id":"s","hook_event_name":"pre_agent","agent_name":"default",`+
		`"input_kind":"user","prompt":"fix it"}`)
	assert.Equal(t, "UserPromptSubmit", in.HookEventName)
	assert.Equal(t, "fix it", in.Prompt)

	in = decodeVibeHookForTest(t, `{"session_id":"s","hook_event_name":"pre_tool","tool_name":"file_system.bash",`+
		`"tool_call_id":"x","tool_input":{"timeout":120,"command":"echo hi"}}`)
	assert.Equal(t, "PreToolUse", in.HookEventName)
	assert.Equal(t, "bash", in.ToolName, "the status shows the tool, not its provider")
	assert.JSONEq(t, `{"timeout":120,"command":"echo hi"}`, string(in.ToolInput))

	in = decodeVibeHookForTest(t, `{"session_id":"s","hook_event_name":"post_tool","tool_name":"file_system.bash","tool_status":"success"}`)
	assert.Equal(t, "PostToolUse", in.HookEventName)
	in = decodeVibeHookForTest(t, `{"session_id":"s","hook_event_name":"post_tool","tool_name":"file_system.bash","tool_status":"failure"}`)
	assert.Equal(t, "PostToolUseFailure", in.HookEventName)

	in = decodeVibeHookForTest(t, `{"session_id":"s","hook_event_name":"post_agent","agent_name":"default","response_text":"done"}`)
	assert.Equal(t, "Stop", in.HookEventName)
	assert.Equal(t, "done", in.LastAssistantMessage)

	in = decodeVibeHookForTest(t, `{"hook_event_name":"notification","session_id":"s","notification_type":"approval_requested",`+
		`"message":"","tool_name":"file_system.bash"}`)
	assert.Equal(t, "Notification", in.HookEventName)
	assert.Equal(t, "permission_prompt", in.NotificationType)
	assert.Equal(t, "approval: bash", in.Message)
	in = decodeVibeHookForTest(t, `{"hook_event_name":"notification","session_id":"s","notification_type":"question_asked","message":"Which one?"}`)
	assert.Equal(t, "elicitation_dialog", in.NotificationType)
	assert.Equal(t, "Which one?", in.Message)
	in = decodeVibeHookForTest(t, `{"hook_event_name":"notification","session_id":"s","notification_type":"turn_failed"}`)
	assert.Equal(t, "idle_prompt", in.NotificationType, "a failed or interrupted turn ends no post_agent")
	in = decodeVibeHookForTest(t, `{"hook_event_name":"notification","session_id":"s","notification_type":"turn_completed"}`)
	assert.Empty(t, in.NotificationType, "turn_completed duplicates post_agent and changes nothing")

	for reason, want := range map[string]string{"exit": "prompt_input_exit", "clear": "clear", "other": "resume", "": "resume"} {
		in = decodeVibeHookForTest(t, `{"hook_event_name":"session_end","session_id":"s","reason":"`+reason+`"}`)
		assert.Equal(t, "SessionEnd", in.HookEventName)
		assert.Equal(t, want, in.Reason, reason)
	}

	in = decodeVibeHookForTest(t, `{"session_id":"s","hook_event_name":"post_llm","finish_reason":"stop",`+
		`"usage":{"input_tokens":13924,"output_tokens":2,"total_tokens":13926,"cached_input_tokens":13824}}`)
	assert.Equal(t, "post_llm", in.HookEventName)
	require.NotNil(t, in.PiContext)
	require.NotNil(t, in.PiContext.Tokens)
	assert.Equal(t, int64(13926), *in.PiContext.Tokens)
	assert.Nil(t, in.PiContext.ContextWindow, "the window comes from the session store, in the pane")
}

// A brokered payload reaches agentd already translated and is decoded
// again; that must change nothing.
func TestNormalizeVibeHookEventIsIdempotent(t *testing.T) {
	for _, raw := range []string{
		`{"session_id":"s","hook_event_name":"post_tool","tool_name":"file_system.bash","tool_status":"failure"}`,
		`{"session_id":"s","hook_event_name":"post_llm","usage":{"total_tokens":10}}`,
		`{"hook_event_name":"notification","session_id":"s","notification_type":"approval_requested","tool_name":"file_system.bash"}`,
		`{"hook_event_name":"session_end","session_id":"s","reason":"exit"}`,
	} {
		first := decodeVibeHookForTest(t, raw)
		wire, err := json.Marshal(first)
		require.NoError(t, err)
		second := decodeVibeHookForTest(t, string(wire))
		second.NativeHookEvent = first.NativeHookEvent
		assert.Equal(t, first, second, raw)
	}
}

func TestNormalizeVibeLeavesOtherHarnessesAlone(t *testing.T) {
	for _, raw := range []string{
		`{"session_id":"s","hook_event_name":"SessionStart","source":"startup"}`,
		`{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"mcp__x.y"}`,
		`{"session_id":"s","hook_event_name":"Notification","notification_type":"idle_prompt"}`,
	} {
		var want HookCallbackInput
		require.NoError(t, json.Unmarshal([]byte(raw), &want))
		assert.Equal(t, want, decodeVibeHookForTest(t, raw), raw)
	}
}

func TestDecodePaneHookInputAddsVibeContextLimits(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", home)
	post := `{"session_id":"` + vibeTestSession + `","hook_event_name":"post_llm","usage":{"total_tokens":100000}}`

	in, err := DecodePaneHookInput([]byte(post))
	require.NoError(t, err)
	assert.Nil(t, in.PiContext, "before the session's first snapshot there is no window to measure against")

	dir := filepath.Join(home, "logs", "session", "unified", vibeTestSession)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "generations", "0000000000000065"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "CURRENT"),
		[]byte(`{"generation":"0000000000000065","session_id":"`+vibeTestSession+`"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "generations", "0000000000000065", "runtime-state.json"),
		[]byte(`{"core_settings":{"context":{"model_facts":{"compaction_threshold":400000,"context_window":1048576}}},`+
			`"session_metadata":{"active_model":"mistral-5-0-nano"}}`), 0o600))

	in, err = DecodePaneHookInput([]byte(post))
	require.NoError(t, err)
	assert.Equal(t, "mistral-5-0-nano", in.Model, "a model switched mid-session is read back from the snapshot")
	require.NotNil(t, in.PiContext)
	assert.Equal(t, int64(1048576), *in.PiContext.ContextWindow)
	assert.InDelta(t, 25.0, *in.PiContext.Percent, 1e-9, "100k of the 400k Vibe compacts at")

	other, err := DecodePaneHookInput([]byte(`{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"Bash"}`))
	require.NoError(t, err)
	assert.Nil(t, other.PiContext)
}
