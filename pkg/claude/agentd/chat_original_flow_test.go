package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// Scenario: only the operator's own dashboard can have this machine fetch a picture: no page
// without the login, no agent, no other machine. And never one from this machine.
func TestChatOriginalIsTheOperatorsAlone(t *testing.T) {
	fh := newFedHarness(t)
	const path = "/api/chat/original"
	ask := func(address string) *http.Request {
		return testharness.JSONRequest(t, "POST", path, map[string]any{"url": address})
	}
	const inside = "http://127.0.0.1:80/a.gif"
	bare := http.NewServeMux()
	agentd.RegisterDashboardRoutesForTest(bare)
	assert.Contains(t, []int{401, 403}, testharness.Serve(bare, ask(inside)).Code, "without the login")
	assert.Equal(t, 404, testharness.Serve(fh.f.Mux, agentd.AsAgentPeer(ask(inside), "reader")).Code, "as an agent")
	setFedTrustLevel(t, fh, db.FederationTrustUnrestricted)
	assert.Equal(t, 403, testharness.Serve(agentd.PeerViewHandler(fh.peer.id.ID()), ask(inside)).Code, "from another machine")

	dash := agentd.BuildDashboardHandlerForTest()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(dash, ask(inside))
	assert.Equal(t, 422, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"address"`)
	assert.Equal(t, 400, testharness.Serve(dash, ask("")).Code)
}
