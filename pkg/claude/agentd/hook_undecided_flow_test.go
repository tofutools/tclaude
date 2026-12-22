package agentd_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/convindex"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// An unannounced in-process rotation (the /remote-control handoff) whose
// first hook is UserPromptSubmit: the follower has not folded the new
// transcript yet, so the hook cannot be admitted. It is held, not lost: once
// the follower records the rotation's lineage the agent shows working,
// with no further hook.
func TestUndecidedHook_RotationPromptAppliesOnceTheFollowerFolds(t *testing.T) {
	f := newFlow(t)
	callerPID := layerProcTree(t)
	haveLayerSession(t, f, brokerLayerConv, brokerLayerLabel, "tmux-broker-layer", brokerPanePID)
	cwd := f.World.HomeDir
	projectDir := convindex.GetClaudeProjectPath(cwd)
	require.NoError(t, os.MkdirAll(projectDir, 0o755))

	post := func(in session.HookCallbackInput) {
		t.Helper()
		in.Cwd = cwd
		in.TranscriptPath = filepath.Join(projectDir, in.ConvID+".jsonl")
		code, _ := postBrokeredHook(t, f, callerPID, session.BrokeredHookRequest{Input: in})
		require.Equal(t, http.StatusOK, code)
	}
	status := func() (string, string) {
		st, err := session.LoadSessionState(brokerLayerLabel)
		require.NoError(t, err)
		return st.ConvID, st.Status
	}
	post(session.HookCallbackInput{HookEventName: "Stop", ConvID: brokerLayerConv})
	_, st := status()
	require.Equal(t, session.StatusIdle, st)

	// The handoff: history copied into a new conv's file, then the prompt.
	const rotated = "d0000000-1111-2222-3333-444444444444"
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, rotated+".jsonl"), []byte(
		`{"type":"user","message":{"role":"user","content":"earlier"},"session_id":"`+brokerLayerConv+`","sessionId":"`+rotated+`"}`+"\n"), 0o600))
	post(session.HookCallbackInput{HookEventName: "UserPromptSubmit", ConvID: rotated, Prompt: "from the phone"})
	conv, st := status()
	require.Equal(t, brokerLayerConv, conv, "not admitted before the follower has folded the rotation")
	require.Equal(t, session.StatusIdle, st)

	// The follower catches up (its startup scan folds the new file).
	m := agentd.StartConvMonitorForTest(t, 5*time.Millisecond)
	agentd.WaitForConvMonitorStartupForTest(t, m)

	deadline := time.Now().Add(5 * time.Second)
	for {
		conv, st = status()
		if conv == rotated && st == session.StatusWorking {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("held prompt not applied after the fold: conv=%s status=%s", conv, st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
