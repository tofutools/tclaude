package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func (s *externalStewardFlow) dashboard(method, path string, body any) *httptest.ResponseRecorder {
	s.t.Helper()
	return testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(s.t, method, path, body))
}

func (s *externalStewardFlow) dashboardIssue(path string, body any) externalStewardIssued {
	s.t.Helper()
	rec := s.dashboard(http.MethodPost, path, body)
	require.Equal(s.t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(s.t, "no-store", rec.Header().Get("Cache-Control"))
	var issued externalStewardIssued
	require.NoError(s.t, json.Unmarshal(rec.Body.Bytes(), &issued))
	require.NotEmpty(s.t, issued.Credential)
	return issued
}

func TestExternalStewardDashboard_ManageFromConfig(t *testing.T) {
	s := newExternalStewardFlow(t, true)
	issued := s.dashboardIssue("/api/external-stewards", map[string]any{"name": "assistant", "expires_days": 7})
	code, body := s.call(issued.Credential, http.MethodGet, "/v1/whoami", nil)
	require.Equal(t, http.StatusOK, code, body)

	listed := s.dashboard(http.MethodGet, "/api/external-stewards", nil)
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	assert.Contains(t, listed.Body.String(), `"assistant"`)
	assert.NotContains(t, listed.Body.String(), "tcls_")

	renewed := s.dashboardIssue("/api/external-stewards/assistant/renew", map[string]any{})
	assert.NotEqual(t, issued.Credential, renewed.Credential)

	rec := s.dashboard(http.MethodPost, "/api/external-stewards/assistant/revoke", map[string]any{})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, credential := range []string{issued.Credential, renewed.Credential} {
		code, body = s.call(credential, http.MethodGet, "/v1/whoami", nil)
		assert.Equal(t, http.StatusUnauthorized, code, body)
	}

	rows, err := db.ListAuditLog(db.AuditLogFilter{})
	require.NoError(t, err)
	verbs := map[string]bool{}
	for _, row := range rows {
		assert.NotContains(t, fmt.Sprintf("%+v", row), "tcls_")
		verbs[row.Verb] = true
	}
	assert.True(t, verbs["external-steward.create"], "audited: %v", verbs)
	assert.True(t, verbs["external-steward.revoke"], "audited: %v", verbs)
	d, err := db.Open()
	require.NoError(t, err)
	var kept int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM agentd_idempotency WHERE response_body LIKE '%tcls_%'`).Scan(&kept))
	assert.Zero(t, kept)
}

func TestExternalStewardDashboard_OffAndStewardsOptedOut(t *testing.T) {
	s := newExternalStewardFlow(t, false)
	rec := s.dashboard(http.MethodPost, "/api/external-stewards", map[string]any{"name": "assistant"})
	assert.NotEqual(t, http.StatusOK, rec.Code, "the switch is off")
	assert.NotContains(t, rec.Body.String(), "tcls_")

	setExternalStewards(t, true)
	setStewardsDisabled(t, true)
	rec = s.dashboard(http.MethodPost, "/api/external-stewards", map[string]any{"name": "assistant"})
	assert.NotEqual(t, http.StatusOK, rec.Code, "the steward opt-out wins over the switch")
	assert.NotContains(t, rec.Body.String(), "tcls_")
}

// No credential may leave for another instance or another site's page.
func TestExternalStewardDashboard_NeverReachesPeersOrOtherOrigins(t *testing.T) {
	fh := newFedHarness(t)
	setExternalStewards(t, true)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://localhost:12345"))
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/external-stewards"},
		{http.MethodPost, "/api/external-stewards"},
		{http.MethodPost, "/api/external-stewards/assistant/renew"},
		{http.MethodPost, "/api/external-stewards/assistant/revoke"},
	}
	for _, route := range routes {
		rec := testharness.Serve(agentd.PeerViewHandler(fh.Peer.Id.ID()),
			testharness.JSONRequest(t, route.method, route.path, map[string]any{"name": "assistant"}))
		assert.Equal(t, http.StatusForbidden, rec.Code, route.path)
		assert.NotContains(t, rec.Body.String(), "tcls_")
	}
	req := testharness.JSONRequest(t, http.MethodPost, "/api/external-stewards", map[string]any{"name": "assistant"})
	req.Header.Set("Origin", "https://evil.invalid")
	assert.Equal(t, http.StatusForbidden, testharness.Serve(agentd.BuildDashboardHandlerForTest(), req).Code)
}

// A principal has no session or group, and the roster shows it even with every
// grant taken away.
func TestExternalStewardDashboard_OnTheRoster(t *testing.T) {
	s := newExternalStewardFlow(t, true)
	issued := s.create("assistant")
	steward, err := db.ListExternalStewards()
	require.NoError(t, err)
	require.Len(t, steward, 1)
	for _, slug := range issued.Grants {
		_, err := db.RevokeAgentPermission(steward[0].ConvID, slug)
		require.NoError(t, err)
	}
	rec := s.dashboard(http.MethodGet, "/api/snapshot", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var snapshot struct {
		Ungrouped []struct {
			AgentID         string `json:"agent_id"`
			Title           string `json:"title"`
			Online          bool   `json:"online"`
			ExternalSteward bool   `json:"external_steward"`
		} `json:"ungrouped"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &snapshot))
	for _, agent := range snapshot.Ungrouped {
		if agent.AgentID == issued.AgentID {
			assert.Equal(t, "assistant", agent.Title)
			assert.True(t, agent.ExternalSteward)
			assert.False(t, agent.Online)
			return
		}
	}
	t.Fatalf("not on the roster: %s", rec.Body.String())
}

// Bulk resume would otherwise count it as an offline agent and fail on it, every
// time, for as long as it exists.
func TestExternalStewardDashboard_BulkResumeLeavesItOut(t *testing.T) {
	s := newExternalStewardFlow(t, true)
	s.create("assistant")
	stewards, err := db.ListExternalStewards()
	require.NoError(t, err)
	conv := stewards[0].ConvID
	group := s.f.HaveGroup("crew")
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: group.ID, ConvID: conv}))
	dashboard := agentd.BuildDashboardHandlerForTest()

	for _, body := range []map[string]any{{"scope": "all"}, {"scope": "group", "group": "crew"}} {
		code, resp := postPowerOn(t, dashboard, body)
		require.Equal(t, http.StatusOK, code)
		assert.Zero(t, resp.Targeted, body)
		assert.Zero(t, resp.Failed, body)
		assert.Empty(t, outcomeFor(resp.Agents, conv), body)
	}

	rec := testharness.Serve(s.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/crew/resume", map[string]any{})))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "skipped:external_steward")
}

// An external steward always looks offline, so a "retire offline" tidy-up has to
// pass over it: retiring one ends its credential and takes the assistant away.
func TestExternalStewardDashboard_RetireOfflineLeavesItOut(t *testing.T) {
	s := newExternalStewardFlow(t, true)
	s.create("assistant")
	stewards, err := db.ListExternalStewards()
	require.NoError(t, err)
	conv := stewards[0].ConvID
	group := s.f.HaveGroup("crew")
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: group.ID, ConvID: conv}))
	const offline = "ofln-1111-2222-3333-4444"
	s.f.HaveConvWithTitle(offline, "offline-worker")
	s.f.HaveMember("crew", offline)

	code, resp := postGroupRetire(t, s.f.Mux, agentd.AsHumanPeer, "crew", "status=offline")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "retired", retireMemberAction(resp, offline), "members=%+v", resp.Members)
	assert.Len(t, resp.Members, 1, "members=%+v", resp.Members)

	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(),
		testharness.JSONRequest(t, http.MethodPost, "/api/groups/crew/retire?status=offline", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), conv, "the dashboard route filters on its own")

	state, err := db.AgentState(conv)
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateActive, state)
	stewards, err = db.ListExternalStewards()
	require.NoError(t, err)
	require.Len(t, stewards, 1)
	assert.False(t, stewards[0].Retired)
	require.Len(t, stewards[0].Credentials, 1)
	assert.True(t, stewards[0].Credentials[0].Live(time.Now()), "the credential must survive the tidy-up")
}
