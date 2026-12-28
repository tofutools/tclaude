package agentd_test

import (
	"net/http"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const (
	graceConv = "grce-1111-2222-3333-4444"
	graceTmux = "tmux-grce"
)

// A shutdown waits as long as its request says, not the standard time.
func TestShutdown_WaitsTheGraceItWasGiven(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	t.Run("none", func(t *testing.T) {
		f := newFlow(t)
		mux := agentd.BuildDashboardHandlerForTest()
		f.HaveGroup("dev")
		f.HaveConvWithTitle(graceConv, "worker")
		f.HaveAliveSession(graceConv, "spwn-grce", graceTmux, f.TestCwd("grce"))
		f.HaveMember("dev", graceConv)
		hangOnExit(t, f, graceConv)
		cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationTimingForTest(3*time.Second, 10*time.Millisecond, time.Millisecond))
		var looks atomic.Int32
		cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationPollForTest(func() {
			if f.World.Tmux.IsAlive(graceTmux) {
				looks.Add(1)
			}
		}))

		code, resp := postShutdown(t, mux, map[string]any{"scope": "group", "group": "dev", "grace_ms": 0})
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, "force_killed", outcomeFor(resp.Agents, graceConv))
		assert.EqualValues(t, 1, looks.Load(), "one look, then the kill")
	})
	t.Run("more than the standard time", func(t *testing.T) {
		f := newFlow(t)
		mux := agentd.BuildDashboardHandlerForTest()
		f.HaveGroup("dev")
		f.HaveConvWithTitle(graceConv, "worker")
		f.HaveAliveSession(graceConv, "spwn-grce", graceTmux, f.TestCwd("grce"))
		f.HaveMember("dev", graceConv)
		hangOnExit(t, f, graceConv)
		cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationTimingForTest(0, 10*time.Millisecond, time.Millisecond))
		var looks atomic.Int32
		cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationPollForTest(func() {
			if looks.Add(1) == 3 {
				f.MarkOffline(graceTmux) // it closes by itself, later than the standard time
			}
		}))

		code, resp := postShutdown(t, mux, map[string]any{"scope": "group", "group": "dev", "grace_ms": 60_000})
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, "exited_gracefully", outcomeFor(resp.Agents, graceConv))
	})
}

// A force stop that waits gives its kill the short time of a signal step
// before it signals the process, not the time a delivered exit gets.
func TestForceStop_WaitingDoesNotWaitOutAnExitItNeverSent(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("dev")
	f.HaveConvWithTitle(graceConv, "worker")
	f.HaveAliveSession(graceConv, "spwn-grce", graceTmux, f.TestCwd("grce"))
	f.HaveMember("dev", graceConv)
	f.World.Tmux.SetKillResistantForTest(graceTmux, true)

	var looks, looksAtSignal atomic.Int32
	cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationProcessForTest(
		func(int) bool { return true },
		func(int, syscall.Signal) error {
			looksAtSignal.CompareAndSwap(0, looks.Load())
			return nil
		},
	))
	cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationTimingForTest(3*time.Second, 0, time.Millisecond))
	cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationPollForTest(func() { looks.Add(1) }))

	rec := humanReq(t, f, http.MethodPost, "/v1/groups/dev/stop?force=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.EqualValues(t, 1, looksAtSignal.Load(), "one look after the kill, then the signal")
}

// A retire that asks for an offline agent is refused while tmux does not say
// whether the agent runs, and goes through once it does.
func TestRetireRequiringOffline_RefusesWithoutAnAnswer(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("dev")
	f.HaveConvWithTitle(graceConv, "worker")
	f.HaveAliveSession(graceConv, "spwn-grce", graceTmux, f.TestCwd("grce"))
	f.HaveMember("dev", graceConv)
	retire := func() (int, string) {
		rec := humanReq(t, f, http.MethodPost, "/v1/agent/"+graceConv+"/retire?require_offline=1", nil)
		return rec.Code, rec.Body.String()
	}
	state := func() string {
		s, err := db.AgentState(graceConv)
		require.NoError(t, err)
		return s
	}

	for _, verb := range []string{"has-session", "display-message", "list-sessions"} {
		f.World.Tmux.FailNextCommand(verb)
	}
	code, body := retire()
	assert.Equal(t, http.StatusServiceUnavailable, code, body)
	assert.Contains(t, body, "cannot tell whether the agent is online")
	assert.Equal(t, db.AgentStateActive, state())

	code, body = retire()
	assert.Equal(t, http.StatusConflict, code, body)

	f.MarkOffline(graceTmux)
	code, body = retire()
	assert.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, db.AgentStateRetired, state())
}
