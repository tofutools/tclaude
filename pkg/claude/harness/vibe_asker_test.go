package harness

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVibeAskerArgv(t *testing.T) {
	a := vibeAsker{}
	assert.Equal(t,
		[]string{"vibe", "--session-id", "s1", "--model", "m", "--thinking", "high", "--approval-policy", "ask", "--prompt=-why?"},
		a.BuildAskArgv(AskSpec{Print: true, SessionID: "s1", Model: "m", Effort: "high", Prompt: "-why?"}),
		"Vibe's own default policy would let a capture write files")
	assert.Equal(t,
		[]string{"vibe", "--resume", "c1", "--approval-policy", "ask", "--prompt=q"},
		a.BuildAskArgv(AskSpec{Print: true, ResumeID: "c1", Model: "m", Effort: "high", Prompt: "q"}))
	assert.Equal(t, []string{"vibe", "--session-id", "s1", "--", "-q"},
		a.BuildAskArgv(AskSpec{SessionID: "s1", Prompt: "-q"}), "the person at the terminal keeps their own policy")

	for recorded, want := range map[string][]string{
		"":                       {"--approval-policy", "ask"},
		VibeApprovalSmartApprove: {"--approval-policy", "smart-approve"},
		VibeApprovalInherit:      nil,
	} {
		argv := a.BuildAskArgv(AskSpec{Print: true, Ephemeral: true, SessionID: "s1", Prompt: "q",
			LaunchPosture: &SpawnSpec{ApprovalPolicy: recorded}})
		assert.Equal(t, append(append([]string{"env", "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0", "vibe", "--session-id", "s1"},
			want...), "--prompt=q"), argv, "recorded policy %q", recorded)
	}

	assert.Nil(t, a.BuildAskArgv(AskSpec{Print: true, Ephemeral: true, ResumeID: "c1", Prompt: "q"}),
		"it would append to the conversation")
	assert.Equal(t, []string{"env", "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0", "vibe", "--resume", "copy-id", "--approval-policy", "ask", "--prompt=q"},
		a.BuildAskArgv(AskSpec{Print: true, Ephemeral: true, ResumeID: "c1", ResumeFile: "/store/copy-id", Prompt: "q",
			LaunchPosture: &SpawnSpec{ApprovalPolicy: VibeApprovalAutoApprove}}), "a séance never runs under the recorded policy")
	assert.Nil(t, a.BuildAskArgv(AskSpec{Print: true, Ephemeral: true, Prompt: "q"}),
		"without an id nobody could remove the session")
}

func TestVibeAskerRemovesOnlyTheEphemeralSession(t *testing.T) {
	_, root := vibeStoreForTest(t)
	writeVibeSession(t, root, vibeIDA, "/p", "", "auto", "one-shot", "root", "")
	writeVibeSession(t, root, vibeIDB, "/p", "", "auto", "kept", "root", "")
	for _, id := range []string{vibeIDA, "", "..", "../unified/" + vibeIDB} {
		vibeAsker{}.RemoveEphemeralSession(id)
	}
	assert.NoDirExists(t, filepath.Join(root, vibeIDA))
	assert.DirExists(t, filepath.Join(root, vibeIDB))
}
