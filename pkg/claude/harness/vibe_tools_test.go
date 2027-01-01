package harness

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVibeTools(t *testing.T) {
	h := MustGet(VibeName)
	mode, err := ResolveToolGovernance(h, "")
	require.NoError(t, err)
	assert.Equal(t, VibeToolsAllow, mode)
	_, err = ValidateToolGovernance(h, "ask")
	require.Error(t, err, "Vibe asks nobody about a read")
	assert.True(t, ToolGovernanceNotWider(h, VibeToolsAllow, VibeToolsDeny))
	assert.False(t, ToolGovernanceNotWider(h, VibeToolsDeny, VibeToolsAllow))

	const ban = "'--disabled-tools=*'"
	for _, spec := range []SpawnSpec{{SessionID: "s1"}, {ResumeID: "s1"}} {
		spec.ApprovalPolicy = VibeApprovalAutoApprove
		for policy, denied := range map[string]bool{"": false, VibeToolsAllow: false, VibeToolsDeny: true} {
			spec.ToolGovernance = policy
			command := h.Spawn.BuildCommand(spec)
			if denied {
				assert.Contains(t, command, ban, "a resume too: Vibe doesn't save it")
			} else {
				assert.NotContains(t, command, "--disabled-tools")
			}
		}
	}
	argv := h.Ask.BuildAskArgv(AskSpec{Print: true, SessionID: "s1", Prompt: "q", LaunchPosture: &SpawnSpec{ToolGovernance: VibeToolsDeny}})
	assert.Contains(t, argv, "--disabled-tools=*")
}
