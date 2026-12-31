package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type removalEntry struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	Token   string `json:"removal_token"`
	Reason  string `json:"removal_error,omitempty"`
}

type removalView struct {
	Agents  map[string]removalEntry `json:"agents"`
	Choices []removalEntry          `json:"alternatives"`
}

func removalRoster(t *testing.T) removalView {
	t.Helper()
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodGet, "/api/steward/alternatives", nil))
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var view removalView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	return view
}

func TestStewardRemoveSavedAndStandby(t *testing.T) {
	s := newStewardHandoverFlow(t)
	id := s.AgentID(handoverWorker)
	require.NoError(t, db.GrantAgentPermission(handoverWorker, agentd.PermAgentRename, "dashboard"))
	saved := s.Post("/api/steward/alternatives", map[string]string{"agent_id": id})
	require.Equal(t, 201, saved.Code, saved.Body.String())
	s.MustHandover(handoverWorker, "roster")
	s.MustHandover(handoverOther, "roster")
	// A previous cleanup did not finish. Personal access is fine, but a
	// remaining role grant must keep the entry reachable for cleanup.
	require.NoError(t, db.GrantAgentPermission(handoverWorker, agentd.PermFleetRead, "system:steward-role"))
	retained := removalRoster(t).Agents[id]
	require.Empty(t, retained.Token)
	require.NotEmpty(t, retained.Reason)
	require.Equal(t, 409, s.Post("/api/steward/remove", map[string]string{"id": retained.ID, "agent_id": id, "removal_token": "old"}).Code)
	_, err := db.RevokeAgentPermission(handoverWorker, agentd.PermFleetRead)
	require.NoError(t, err)
	s.MustHandover(handoverWorker, "roster")
	active := removalRoster(t).Agents[id]
	require.Empty(t, active.Token)
	require.NotEmpty(t, active.Reason)
	s.MustHandover(handoverOther, "roster")
	view := removalRoster(t)
	row := view.Agents[id]
	require.NotEmpty(t, row.Token, row.Reason)
	require.Equal(t, row.Token, view.Choices[0].Token)
	require.NotEmpty(t, row.ID)
	forged := row
	forged.ID = ""
	require.Equal(t, 409, s.Post("/api/steward/remove", forged).Code)
	s.MustHandover(handoverWorker, "roster")
	require.Equal(t, 409, s.Post("/api/steward/remove", row).Code)
	s.MustHandover(handoverOther, "roster")
	require.Equal(t, 409, s.Post("/api/steward/remove", row).Code)
	row = removalRoster(t).Agents[id]
	rec := s.Post("/api/steward/remove", row)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Equal(t, 409, s.Post("/api/steward/remove", row).Code)
	require.Empty(t, removalRoster(t).Choices)
	require.NotContains(t, s.Roster(), id)
	require.Equal(t, s.AgentID(handoverOther), activeOf(s.Roster()))
	require.Equal(t, id, s.AgentID(handoverWorker))
	require.Equal(t, "grant", stewardOverride(t, handoverWorker, agentd.PermAgentRename))
	messages, err := db.ListAgentMessagesForConv(handoverWorker, 10)
	require.NoError(t, err)
	require.NotEmpty(t, messages)
}

func TestStewardRemoveOfflineStandby(t *testing.T) {
	s := newStewardHandoverFlow(t)
	old := s.Summon()
	s.F.MarkOffline(rowForStewardTest(t, old))
	fresh := s.Summon()
	id := s.AgentID(old)
	row := removalRoster(t).Agents[id]
	require.Empty(t, row.ID)
	require.NotEmpty(t, row.Token, row.Reason)
	rec := s.Post("/api/steward/remove", row)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Equal(t, map[string]string{s.AgentID(fresh): "active"}, s.Roster())
	require.Equal(t, id, s.AgentID(old))
}

func TestStewardRemoveSavedLaunch(t *testing.T) {
	s := newStewardHandoverFlow(t)
	_, err := db.CreateSpawnProfile(&db.SpawnProfile{Name: "simulated", Harness: harness.DefaultName})
	require.NoError(t, err)
	saved := s.Post("/api/steward/alternatives", map[string]string{"name": "astra", "profile": "simulated"})
	require.Equal(t, 201, saved.Code, saved.Body.String())
	unbound := removalRoster(t).Choices[0]
	rec := s.Post("/api/steward/remove", unbound)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Empty(t, removalRoster(t).Choices)
	saved = s.Post("/api/steward/alternatives", map[string]string{"name": "astra", "profile": "simulated"})
	require.Equal(t, 201, saved.Code, saved.Body.String())
	before := removalRoster(t).Choices[0]
	require.NotEmpty(t, before.Token, before.Reason)
	start := s.Post("/api/steward/start", map[string]string{"id": before.ID})
	require.Equal(t, 200, start.Code, start.Body.String())
	require.Equal(t, 409, s.Post("/api/steward/remove", before).Code)
	bound := removalRoster(t).Choices[0]
	require.NotEmpty(t, bound.AgentID)
	rec = s.Post("/api/steward/remove", bound)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Empty(t, removalRoster(t).Choices)
	conv, err := db.CurrentConvForAgent(bound.AgentID)
	require.NoError(t, err)
	require.NotEmpty(t, conv)
}
