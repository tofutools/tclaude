package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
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
