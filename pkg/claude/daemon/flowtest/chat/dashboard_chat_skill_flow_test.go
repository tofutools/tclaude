package chat_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: the operator installs the chat's skill from the dashboard, before the chat is
// switched on. Nobody else can: no page without the dashboard's login, no agent, and no
// other machine, however far it is trusted.
func TestDashboardChatSkillInstall(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	skill := filepath.Join(home, ".claude", "skills", "agent-chat", "SKILL.md")
	require.NoFileExists(t, skill)

	const path = "/api/chat/skill"
	bare := http.NewServeMux()
	agentd.RegisterDashboardRoutesForTest(bare)
	peer := agentd.PeerViewHandler(fh.Peer.Id.ID())
	flowtest.SetFedTrustLevel(t, fh, db.FederationTrustUnrestricted)
	for _, method := range []string{"GET", "POST"} {
		assert.Contains(t, []int{401, 403}, testharness.Serve(bare, testharness.JSONRequest(t, method, path, nil)).Code, "%s without the login", method)
		assert.Equal(t, 404, testharness.Serve(fh.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, method, path, nil), "reader")).Code, "%s as an agent: the socket has no such route", method)
		assert.Equal(t, 403, testharness.Serve(peer, testharness.JSONRequest(t, method, path, nil)).Code, "%s from another machine", method)
	}
	require.NoFileExists(t, skill)

	dash := agentd.BuildDashboardHandlerForTest()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	call := func(method string) (out struct {
		State string   `json:"state"`
		Paths []string `json:"paths"`
	}) {
		t.Helper()
		rec := testharness.Serve(dash, testharness.JSONRequest(t, method, path, nil))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	assert.Equal(t, "missing", call("GET").State)
	done := call("POST")
	assert.Equal(t, "installed", done.State)
	assert.Contains(t, done.Paths, filepath.Dir(skill))
	assert.FileExists(t, skill)

	require.NoError(t, os.WriteFile(skill, []byte("old"), 0o644))
	assert.Equal(t, "outdated", call("GET").State)
	assert.Equal(t, "installed", call("POST").State)

	rows, err := db.ListAuditLog(db.AuditLogFilter{Verb: "chat.skill.install"})
	require.NoError(t, err)
	var codes []int
	for _, row := range rows {
		codes = append(codes, row.Status)
	}
	assert.Equal(t, []int{200, 200, 404}, codes, "newest first; the agent's attempt is there too")
}
