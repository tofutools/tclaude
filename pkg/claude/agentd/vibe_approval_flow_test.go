package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// A daemon-spawned Vibe agent gets smart-approve when nothing names a
// policy: a model stands between it and a risky call, and the pane does not
// park on the first shell command. The policy is recorded so a relaunch
// renders it again.
func TestVibeSpawn_DefaultsToSmartApprove(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": harness.VibeName})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)
	got, ok := f.World.SpawnApproval(resp.ConvID)
	require.True(t, ok)
	assert.Equal(t, harness.VibeApprovalSmartApprove, got)

	resp = f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "mistral-asks", "harness": harness.VibeName, "approval": harness.VibeApprovalAsk,
	})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)
	got, _ = f.World.SpawnApproval(resp.ConvID)
	assert.Equal(t, harness.VibeApprovalAsk, got)

	bad := f.AsHuman().SpawnWith("crew", map[string]any{"name": "typo", "harness": harness.VibeName, "approval": "yolo"})
	assert.NotEqual(t, http.StatusOK, bad.Code)
}

// Vibe has no sandbox of its own, so auto-approve, which runs every tool
// with no gate, launches only with the human's explicit allowance until it
// can run inside tclaude's sandbox.
func TestVibeSpawn_AutoApproveNeedsHumanAllowance(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	body := map[string]any{"name": "mistral-yolo", "harness": harness.VibeName, "approval": harness.VibeApprovalAutoApprove}

	refused := f.AsHuman().SpawnWith("crew", body)
	assert.Equal(t, http.StatusForbidden, refused.Code, "body=%s", refused.Raw)
	assert.Contains(t, string(refused.Raw), "unconfined_approval")

	body["allow_unenforced_sandbox"] = true
	served := testharness.Serve(agentd.BuildDashboardHandlerForTest(), dashboardOverrideRequest(
		t, http.MethodPost, "/api/groups/crew/spawn", body))
	require.Equalf(t, http.StatusOK, served.Code, "body=%s", served.Body.String())
	var resp testharness.SpawnResp
	testharness.DecodeJSON(t, served, &resp)
	got, _ := f.World.SpawnApproval(resp.ConvID)
	assert.Equal(t, harness.VibeApprovalAutoApprove, got)
}

// Morphing a running Vibe agent to auto-approve is a new decision about an
// unconfined pane, so it meets spawn's sandbox rule rather than riding the
// morph's relaunch as a continuation. A narrower posture is not affected.
func TestVibeMorph_AutoApproveNeedsTclaudesSandbox(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe"})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)
	agentID := resp.AgentID

	rec := f.AsHuman().Morph(agentID, map[string]any{"approval": "auto-approve", "dry_run": true})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "unconfined_approval")

	rec = f.AsHuman().Morph(agentID, map[string]any{"approval": "ask", "dry_run": true})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The morph judges the sandbox the agent's next relaunch actually runs in. A
// pi agent inside tclaude's sandbox may move to auto; while a temporary
// sandbox unlock stands the wall down for its relaunches, it may not.
func TestMorph_ConfinedOnlyApprovalFollowsTheRelaunchSandbox(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	resp, _ := spawnPi(t, f, "crew", map[string]any{
		"name": "pi-walled", "approval": harness.PiApprovalAsk, "sandbox_implementation": "tclaude-layer",
	})

	rec := f.AsHuman().Morph(resp.AgentID, map[string]any{"approval": harness.PiApprovalAuto, "dry_run": true})
	assert.Equal(t, http.StatusOK, rec.Code, "confined relaunch: %s", rec.Body.String())

	override := harness.PiSandboxOff
	require.NoError(t, db.SetTemporaryHarnessBuiltinModeForConv(
		resp.ConvID, harness.PiSandboxOff, "tclaude-layer", "test", &override))
	rec = f.AsHuman().Morph(resp.AgentID, map[string]any{"approval": harness.PiApprovalAuto})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "unconfined_approval")
	rp, err := db.AgentRelaunchProfileForConv(resp.ConvID)
	require.NoError(t, err)
	require.NotNil(t, rp.ApprovalPolicy)
	assert.Equal(t, harness.PiApprovalAsk, *rp.ApprovalPolicy, "a refused morph records nothing")
}

// A busy agent's morph waits. If the sandbox is unlocked before it applies,
// the queued switch to a confined-only posture is dropped before the agent is
// stopped, and nothing is recorded.
func TestMorph_QueuedConfinedOnlyApprovalIsRecheckedWhenApplied(t *testing.T) {
	t.Setenv(session.ResourceDelegationDirEnv, "")
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("crew")
	resp, _ := spawnPi(t, f, "crew", map[string]any{
		"name": "pi-walled", "approval": harness.PiApprovalAsk, "sandbox_implementation": "tclaude-layer",
	})
	f.SetSessionStatus(resp.ConvID, session.StatusWorking)

	rec := f.AsHuman().Morph(resp.AgentID, map[string]any{"approval": harness.PiApprovalAuto})
	require.Equal(t, "pending", decodeMorph(t, rec.Code, rec.Body.Bytes()).Result)

	override := harness.PiSandboxOff
	require.NoError(t, db.SetTemporaryHarnessBuiltinModeForConv(
		resp.ConvID, harness.PiSandboxOff, "tclaude-layer", "test", &override))
	f.SetSessionStatus(resp.ConvID, session.StatusIdle)
	agentd.SweepPendingMorphsForTest()

	pending, err := db.PendingMorphForAgent(resp.AgentID)
	require.NoError(t, err)
	assert.Nil(t, pending, "the refused morph is dropped")
	assert.True(t, f.World.Tmux.IsAlive(resp.TmuxSession), "the agent is not stopped for a morph that cannot apply")
	rp, err := db.AgentRelaunchProfileForConv(resp.ConvID)
	require.NoError(t, err)
	require.NotNil(t, rp.ApprovalPolicy)
	assert.Equal(t, harness.PiApprovalAsk, *rp.ApprovalPolicy)
}

// An agent that may morph a Vibe agent still may not change its approval: the
// Vibe pane runs outside any sandbox the caller could have spawned it into.
func TestVibeMorph_AgentCallerCannotChangeAnUnconfinedAgentsApproval(t *testing.T) {
	t.Setenv(session.ResourceDelegationDirEnv, "")
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	g := f.HaveGroup("crew")
	manager := spawnMorphWorker(t, f, "crew", "manager", map[string]any{"approval": "auto"})
	require.NoError(t, db.AddAgentGroupOwner(g.ID, manager.ConvID, "<test>"))
	vibe := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe", "approval": "ask"})
	require.Equalf(t, http.StatusOK, vibe.Code, "body=%s", vibe.Raw)

	rec := f.AsAgent(manager.ConvID).Morph(vibe.AgentID, map[string]any{"approval": "smart-approve", "dry_run": true})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "may not change the approval of a")

	// Not even an unsandboxed caller: Vibe takes part in no sandbox lineage
	// until it runs under tclaude's sandbox.
	loose := spawnMorphWorker(t, f, "crew", "loose", map[string]any{"approval": "auto", "sandbox": "off"})
	require.NoError(t, db.AddAgentGroupOwner(g.ID, loose.ConvID, "<test>"))
	row, err := db.LoadSession(loose.Label)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, harness.ClaudeSandboxOff, row.HarnessBuiltinMode, "the caller really is unsandboxed")
	rec = f.AsAgent(loose.ConvID).Morph(vibe.AgentID, map[string]any{"approval": "smart-approve", "dry_run": true})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "may not change the approval of a")

	rec = f.AsHuman().Morph(vibe.AgentID, map[string]any{"approval": "smart-approve", "dry_run": true})
	assert.Equal(t, http.StatusOK, rec.Code, "the operator still may: %s", rec.Body.String())
}
