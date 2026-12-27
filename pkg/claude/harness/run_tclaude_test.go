package harness

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every mode of every harness is judged here: one that is new fails this test until somebody
// has looked at whether an agent under it can run tclaude.
func TestRunsTclaude_EveryMode(t *testing.T) {
	cannot := map[string][]string{
		CodexName + " sandbox":   {SandboxWorkspaceWrite, SandboxReadOnly},
		OpenCodeName + " tools":  {OpenCodeToolsDeny},
		GeminiName + " approval": {GeminiApprovalPlan},
		PiName + " approval":     {PiApprovalReadOnly},
		ShellName + " sandbox":   {ShellSandboxOff},
	}
	for _, name := range Names() {
		h, err := Resolve(name)
		require.NoError(t, err)
		judge := func(axis string, modes []string, runs func(string) bool) {
			for _, mode := range modes {
				assert.Equal(t, !slices.Contains(cannot[name+" "+axis], mode), runs(mode), "%s %s %s", name, axis, mode)
			}
			assert.False(t, runs("a mode of tomorrow"), "%s %s", name, axis)
		}
		judge("sandbox", h.Sandbox.Modes(), h.Sandbox.RunsTclaude)
		if h.Approval != nil {
			judge("approval", h.Approval.Modes(), h.Approval.RunsTclaude)
		}
		if h.ToolGovernance != nil {
			judge("tools", h.ToolGovernance.Modes(), h.ToolGovernance.RunsTclaude)
			assert.True(t, h.ToolGovernance.RunsTclaude("all,env=allow"))
		}
		assert.Equal(t, name != ShellName, h.RunsTclaude("", "", ""), name)
	}
	codex, _ := Resolve(CodexName)
	assert.False(t, codex.RunsTclaude(SandboxReadOnly, ApprovalNever, ""))
}
