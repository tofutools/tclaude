package harness

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVibeApprovalCatalog(t *testing.T) {
	a := vibeApproval{}
	assert.Equal(t, []string{"smart-approve", "auto-approve", "accept-edits", "ask", "inherit"}, a.Modes())
	for _, mode := range a.Modes() {
		got, err := a.ValidatePolicy(" " + mode + " ")
		require.NoError(t, err)
		assert.Equal(t, mode, got)
		assert.NotEmpty(t, a.ModeHelp(mode), mode)
		assert.True(t, a.RunsTclaude(mode), mode)
	}
	got, err := a.ValidatePolicy("")
	require.NoError(t, err)
	assert.Empty(t, got)
	for _, bad := range []string{"yolo", "default", "auto", "plan", "accept_edits"} {
		_, err := a.ValidatePolicy(bad)
		assert.Error(t, err, bad)
	}
}

func TestVibeSpawnerRendersApprovalPolicy(t *testing.T) {
	const id = "8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11"
	fresh := vibeSpawner{}.BuildCommand(SpawnSpec{SessionID: id, ApprovalPolicy: VibeApprovalSmartApprove, InitialPrompt: "go"})
	assert.Equal(t, "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 vibe --session-id "+id+
		" --approval-policy smart-approve -- go", fresh)

	resumed := vibeSpawner{}.BuildCommand(SpawnSpec{ResumeID: id, ApprovalPolicy: VibeApprovalAsk})
	assert.Equal(t, "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 vibe --resume "+id+" --approval-policy ask", resumed,
		"a named policy replaces the one the session was saved with, so a relaunch runs what was recorded")

	for _, none := range []string{"", VibeApprovalInherit} {
		cmd := vibeSpawner{}.BuildCommand(SpawnSpec{SessionID: id, ApprovalPolicy: none})
		assert.NotContains(t, cmd, "--approval-policy", "%q leaves the operator's config to decide", none)
		cmd = vibeSpawner{}.BuildCommand(SpawnSpec{ResumeID: id, ApprovalPolicy: none})
		assert.NotContains(t, cmd, "--approval-policy", "%q on resume keeps the session's saved policy", none)
	}
}

func TestVibeApprovalLineageDenialHint(t *testing.T) {
	hint := ApprovalLineageDenialHint(DefaultName, claudePermDefault, false, VibeName, VibeApprovalSmartApprove)
	assert.Contains(t, hint, `pass "ask"`, "a baseline parent is pointed at the posture it can grant")
	hint = ApprovalLineageDenialHint(DefaultName, claudePermAccept, false, VibeName, VibeApprovalAutoApprove)
	assert.Contains(t, hint, `pass "accept-edits"`)
	hint = ApprovalLineageDenialHint(DefaultName, claudePermAuto, false, VibeName, VibeApprovalInherit)
	assert.Contains(t, hint, `pass "smart-approve"`)
	assert.Empty(t, ApprovalLineageDenialHint(DefaultName, claudePermDefault, false, VibeName, VibeApprovalAsk))
	hint = ApprovalLineageDenialHint(VibeName, "", false, VibeName, VibeApprovalAutoApprove)
	assert.Contains(t, hint, "or by a human", "a parent with no grantable Vibe posture still gets the reason")
	assert.NotContains(t, hint, "pass ")
}
