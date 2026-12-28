package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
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

// Typed tools have no session column, so the resume stores them for the next
// relaunch itself. A launch by the daemon typed nothing: it passes every
// resolved value as a flag.
func TestTypedToolsAreStoredForTheNextResume(t *testing.T) {
	carryoverTestHome(t)
	agentID, _, err := db.EnsureAgentForConv(carryoverConvID, "test")
	require.NoError(t, err)
	require.NoError(t, db.SetAgentLaunchLayers(agentID, &db.AgentLaunchLayers{}))
	resume := func(managed bool, tools string) {
		recordTypedResumeFlags(launchSettleInput{
			state: &SessionState{ConvID: carryoverConvID},
			params: &NewParams{Resume: carryoverConvID, ToolGovernance: tools, ManagedLaunch: managed,
				typedLaunchFlags: explicitLaunchFields{"resume": true, "tools": true}},
		})
	}

	resume(false, "deny")
	resume(true, "allow")

	recorded, err := db.RecordedLaunchPostureForConv(carryoverConvID)
	require.NoError(t, err)
	require.NotNil(t, recorded)
	require.NotNil(t, recorded.ToolGovernance)
	assert.Equal(t, "deny", *recorded.ToolGovernance)
	layers, err := db.AgentLaunchLayersFor(agentID)
	require.NoError(t, err)
	assert.JSONEq(t, `"deny"`, string(layers.Explicit["tools"].Fields["ToolGovernance"]))
}
