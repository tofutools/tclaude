//go:build linux

package conv

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Without agentd a resume in tclaude's sandbox launches under the stored
// policy. Only when that policy is one of a sandbox without profiles does it
// need agentd, which can say which profiles apply.
func TestResumeInTclaudesSandboxNeedsAgentdOnlyToReadProfiles(t *testing.T) {
	// The helper resumes an agent with a stored profile.
	resumeBehindTclaudeLayer(t, harness.CodexName, resumeConvCodex, &sandboxpolicy.Profile{Name: "plain",
		Environment: []sandboxpolicy.EnvironmentEntry{{Name: "TCL_PLAIN", Value: "yes"}}})
	agentID, err := db.AgentIDForConv(resumeConvCodex)
	require.NoError(t, err)
	resume := func(s sandboxpolicy.Snapshot) error {
		require.NoError(t, db.SetAgentEffectiveSandboxConfig(agentID, &s))
		_, _, _, err := resumeLaunchCmd(harness.CodexName, resumeConvCodex[:8], resumeConvCodex, nil)
		return err
	}
	require.NoError(t, resume(sandboxpolicy.OmittedProfilesSnapshot()), `a chosen "no profiles" is an answer`)

	err = resume(sandboxpolicy.DerivedOmittedProfilesSnapshot())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only agentd can do that")

	require.NoError(t, db.AssignAgentSandboxImplementation(agentID, "off", harness.SandboxDangerFull, db.AssignedSandboxImplementationSource))
	require.NoError(t, resume(sandboxpolicy.DerivedOmittedProfilesSnapshot()), "a sandbox without profiles has none to read")
}
