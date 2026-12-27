package agentd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The board's question has what approving does, and there is none when that is too long for it.
func TestApprovalQuestion_SaysWhatApprovingDoes(t *testing.T) {
	ask := func(facts string) *approvalRequest {
		return &approvalRequest{id: "a", perm: PermPermissionsGrant, convTitle: "asks", bodyLabel: factsLabel,
			bodyPreview: facts + "\n\nRequest:\n{}"}
	}
	q := approvalQuestion(ask("Permission: \"human.notify\"\nAgent: agt_1 \"gets\""))
	require.NotNil(t, q)
	assert.Contains(t, q.Body, "    Permission: \"human.notify\"\n    Agent: agt_1 \"gets\"")
	assert.Nil(t, approvalQuestion(ask("Permissions: "+strings.Repeat("x", approvalFactsOnBoard))))
	plain := &approvalRequest{id: "a", perm: PermGitPush, bodyPreview: "push"}
	assert.NotContains(t, approvalQuestion(plain).Body, "What approving does")
}
