package agentd_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// TestMail_DeliversWhileOnlyBackgroundWorkRuns: an agent whose turn has
// ended while a background shell it launched runs on (main_agent_idle) has
// nothing open in its pane, so each message to it is delivered right away,
// in order, without waiting for the shell or for the agent's own next call.
func TestMail_DeliversWhileOnlyBackgroundWorkRuns(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	t.Cleanup(agentd.ResetBgShellReconcileCacheForTest)
	stubLiveBgShellCommands(t, "gh pr checks 1 --watch")

	f := newFlow(t)
	f.HaveGroup("team")
	const sender = "mbi1-send-bbbb-cccc-000000000001"
	const recipient = "mbi1-recv-bbbb-cccc-000000000002"
	const label = "spwn-mbi1-r"
	const recvTmux = "tclaude-mbi1-r"
	f.HaveConvWithTitle(sender, "stewie")
	f.HaveConvWithTitle(recipient, "lead")
	f.HaveMember("team", sender)
	f.HaveMember("team", recipient)
	cwd := f.TestCwd("work")
	f.HaveAliveSession(recipient, label, recvTmux, cwd)

	apply := func(in session.HookCallbackInput) {
		t.Helper()
		agentd.ResetBgShellReconcileCacheForTest()
		require.NoError(t, session.ApplyHook(in, label), "ApplyHook(%s)", in.HookEventName)
	}
	apply(bgLaunchHook(recipient, cwd, "gh pr checks 1 --watch", "task-1"))
	apply(session.HookCallbackInput{HookEventName: "Stop", ConvID: recipient, Cwd: cwd})
	row, err := db.FindSessionByConvID(recipient)
	require.NoError(t, err)
	require.Equal(t, session.StatusMainAgentIdle, row.Status, "precondition: turn ended, shell still running")

	for i, body := range []string{"first", "second", "third"} {
		rec := postMessage(t, f, sender, map[string]any{"to": recipient, "body": body})
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		resp := decodeSend(t, rec)
		agentd.WaitForBackgroundForTest()
		f.AssertSentContains(recvTmux+":0.0", fmt.Sprintf("new agent message #%d", resp.ID), 10*time.Second)
		msg, err := db.GetAgentMessage(resp.ID)
		require.NoError(t, err)
		assert.False(t, msg.DeliveredAt.IsZero(), "message %d (%s) delivered while only the background shell runs", i+1, body)
	}
}
