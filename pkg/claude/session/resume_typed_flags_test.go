package session

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/launchspec"
)

// Every flag a resume carries over can also be typed there, so each one has a
// row, and each row names a field the launch registry knows.
func TestTypedResumeFieldsCoverTheCarriedFlags(t *testing.T) {
	rows := map[string]bool{}
	keys := map[string]launchspec.Field{}
	for _, f := range launchspec.Fields {
		keys[f.Key] = f
	}
	for _, f := range typedResumeFields {
		rows[f.flag] = true
		assert.Containsf(t, keys[f.key].RequestFields, f.field, "--%s", f.flag)
	}
	for _, f := range launchCarryoverFields {
		assert.Truef(t, rows[f.flag], "--%s is carried over by a resume but has no row in typedResumeFields", f.flag)
	}
}

// typedResume records a resume of convID with the given flags typed.
func typedResume(t *testing.T, h *harness.Harness, convID string, params NewParams, model, effort string, flags ...string) {
	t.Helper()
	params.Resume = convID
	params.typedLaunchFlags = explicitLaunchFields{"resume": true}
	for _, flag := range flags {
		params.typedLaunchFlags[flag] = true
	}
	now := time.Now()
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: convID, ConvID: convID, Cwd: t.TempDir(), Status: "idle", Harness: h.Name, CreatedAt: now, UpdatedAt: now,
	}))
	recordTypedResumeFlags(launchSettleInput{
		h: h, sessionID: convID, state: &SessionState{ConvID: convID}, params: &params, model: model, effort: effort,
	})
}

func typedResumeAgent(t *testing.T, convID string, profile db.AgentRelaunchProfile) string {
	t.Helper()
	agentID, _, err := db.EnsureAgentForConv(convID, "test")
	require.NoError(t, err)
	profile.Version = db.RelaunchProfileVersion
	require.NoError(t, db.SetAgentRelaunchProfile(agentID, profile))
	require.NoError(t, db.SetAgentLaunchLayers(agentID, &db.AgentLaunchLayers{}))
	return agentID
}

// What is typed is what the next relaunch reads, also where the harness does
// not report it back and no session column holds it.
func TestTypedResumeFlagsAreStoredForTheNextRelaunch(t *testing.T) {
	carryoverTestHome(t)
	agentID := typedResumeAgent(t, carryoverConvID, db.AgentRelaunchProfile{
		ModelID: ptr("old-model"), Effort: ptr("low"), ConfiguredContextWindowMax: ptr(int64(100000)), CopilotAPI: ptr(true),
	})
	copilot := harness.MustGet(harness.CopilotName)
	typedResume(t, copilot, carryoverConvID, NewParams{ContextWindowMax: 200000}, "new-model", "high",
		"model", "effort", "context-window-max", "copilot-api")
	// A later save of the session keeps them.
	row, err := db.LoadSession(carryoverConvID)
	require.NoError(t, err)
	require.NoError(t, db.SaveSession(row))

	stored, err := db.AgentRelaunchProfileForConv(carryoverConvID)
	require.NoError(t, err)
	assert.Equal(t, "new-model", *stored.ModelID)
	assert.Equal(t, "high", *stored.Effort)
	assert.Equal(t, int64(200000), *stored.ConfiguredContextWindowMax)
	assert.False(t, *stored.CopilotAPI)
	layers, err := db.AgentLaunchLayersFor(agentID)
	require.NoError(t, err)
	assert.JSONEq(t, `"new-model"`, string(layers.Explicit["model"].Fields["Model"]))
	assert.JSONEq(t, `200000`, string(layers.Explicit["context_window"].Fields["ContextWindowMax"]))
}

// The daemon passes every resolved value as a flag, so its launches typed
// nothing.
func TestManagedLaunchRecordsNoTypedFlags(t *testing.T) {
	carryoverTestHome(t)
	agentID := typedResumeAgent(t, carryoverConvID, db.AgentRelaunchProfile{ToolGovernance: ptr("ask")})
	opencode := harness.MustGet(harness.OpenCodeName)
	typedResume(t, opencode, carryoverConvID, NewParams{ToolGovernance: "deny"}, "", "", "tools")
	typedResume(t, opencode, carryoverConvID, NewParams{ToolGovernance: "allow", ManagedLaunch: true}, "", "", "tools")
	stored, err := db.AgentRelaunchProfileForConv(carryoverConvID)
	require.NoError(t, err)
	assert.Equal(t, "deny", *stored.ToolGovernance)
	layers, err := db.AgentLaunchLayersFor(agentID)
	require.NoError(t, err)
	assert.JSONEq(t, `"deny"`, string(layers.Explicit["tools"].Fields["ToolGovernance"]))
}

// An older generation resumed by its own id does not speak for the agent,
// which has moved on.
func TestTypedFlagsOnAnOldGenerationLeaveTheAgentAlone(t *testing.T) {
	carryoverTestHome(t)
	const next = "bbbbbbbb-2222-4333-8444-555555555555"
	agentID := typedResumeAgent(t, carryoverConvID, db.AgentRelaunchProfile{ToolGovernance: ptr("ask"), ModelID: ptr("now")})
	_, err := db.RotateAgentConv(carryoverConvID, next, "test")
	require.NoError(t, err)

	typedResume(t, harness.MustGet(harness.OpenCodeName), carryoverConvID, NewParams{ToolGovernance: "deny"}, "old", "", "tools", "model")

	stored, err := db.AgentRelaunchProfileForConv(next)
	require.NoError(t, err)
	assert.Equal(t, "ask", *stored.ToolGovernance)
	assert.Equal(t, "now", *stored.ModelID)
	layers, err := db.AgentLaunchLayersFor(agentID)
	require.NoError(t, err)
	assert.Empty(t, layers.Explicit)
}

func TestPiTypedToolsResume(t *testing.T) {
	carryoverTestHome(t)
	id := typedResumeAgent(t, carryoverConvID, db.AgentRelaunchProfile{ToolGovernance: ptr("ask")})
	pi := harness.MustGet(harness.PiName)
	typedResume(t, pi, carryoverConvID, NewParams{ToolGovernance: "deny"}, "", "", "tools")
	stored, err := db.AgentRelaunchProfileForConv(carryoverConvID)
	require.NoError(t, err)
	require.Equal(t, "deny", *stored.ToolGovernance)
	layers, err := db.AgentLaunchLayersFor(id)
	require.NoError(t, err)
	assert.JSONEq(t, `"deny"`, string(layers.Explicit["tools"].Fields["ToolGovernance"]))
}
