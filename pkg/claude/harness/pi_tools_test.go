package harness

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPiToolGovernance(t *testing.T) {
	h := MustGet(PiName)
	mode, err := ResolveToolGovernance(h, "")
	require.NoError(t, err)
	require.Error(t, validatePiExtraArgs([]string{"--tclaude-tools=allow"}))
	require.Equal(t, PiToolsAllow, mode)
	require.True(t, ToolGovernanceNotWider(h, PiToolsAsk, PiToolsDeny))
	require.False(t, ToolGovernanceNotWider(h, PiToolsAsk, PiToolsAllow))
	for _, bad := range []string{"all", "allow,bash=ask", "ask,read=allow", "off"} {
		_, err = ValidateToolGovernance(h, bad)
		require.Error(t, err)
	}
	require.Error(t, validatePiExtraArgs([]string{"--tclaude-tools=allow"}))
	for _, approval := range append((piApproval{}).Modes(), "") {
		spec := SpawnSpec{ApprovalPolicy: approval, StatusExtensionPath: "/gate/status.ts"}
		native := piSpawner{}.BuildCommand(spec)
		spec.ToolGovernance = PiToolsAllow
		require.Equal(t, native, piSpawner{}.BuildCommand(spec))
		spec.ToolGovernance = PiToolsAsk
		ask := piSpawner{}.BuildCommand(spec)
		require.Contains(t, ask, "--tclaude-tools ask")
		require.Equal(t, 1, strings.Count(ask, "tclaude-pi-permissions.ts"))
		require.Equal(t, approval == PiApprovalReadOnly, strings.Contains(ask, "--tools read,grep,find,ls"))
		spec.ToolGovernance = PiToolsDeny
		denied := piSpawner{}.BuildCommand(spec)
		require.Contains(t, denied, "--no-tools")
		require.NotContains(t, denied, "--tools ")
		require.Contains(t, denied, "--tclaude-tools deny")
		require.Equal(t, RunsNot, h.RunsTclaude("", approval, PiToolsDeny))
	}
	for _, policy := range []string{PiToolsAsk, PiToolsDeny} {
		args := piToolArgs(SpawnSpec{ToolGovernance: policy})
		require.Equal(t, []string{"--no-tools"}, args)
	}
}
