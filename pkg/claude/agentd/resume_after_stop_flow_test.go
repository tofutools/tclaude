package agentd_test

import (
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// A stop leaves a watchdog behind that ends a pane which ignored its exit. Its
// first look can come late, after a resume brought the agent back: the pane it
// watches has ended all the same, and the resumed one is not its to end. So a
// retire that asks for an offline agent is refused.
func TestStopWatchdogLookingAfterAResumeLeavesTheAgentOnline(t *testing.T) {
	for _, name := range []string{harness.DefaultName, harness.CodexName, harness.CopilotName} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("dev")
			// Trusted, so that Copilot opens on its prompt and takes the exit.
			sp := f.SpawnWith("dev", map[string]any{"name": "worker", "harness": name, "trust_dir": true})
			require.Equalf(t, http.StatusOK, sp.Code, "spawn body=%s", sp.Raw)

			resumed := make(chan struct{})
			release := sync.OnceFunc(func() { close(resumed) })
			cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationPollForTest(func() { <-resumed }))
			t.Cleanup(release)

			f.AsHuman().Stop(sp.ConvID, false)
			require.False(t, f.World.Tmux.IsAlive(sp.TmuxSession), "the stopped pane ended")
			f.AssertResumeSpawned(f.AsHuman().Resume(sp.ConvID))
			release()
			agentd.WaitForBackgroundForTest()

			assert.False(t, f.World.Tmux.IsAlive(sp.TmuxSession), "the stopped pane stays ended")
			rec := humanReq(t, f, http.MethodPost, "/v1/agent/"+sp.ConvID+"/retire?require_offline=1", nil)
			assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
			state, err := db.AgentState(sp.ConvID)
			require.NoError(t, err)
			assert.Equal(t, db.AgentStateActive, state)
		})
	}
}
