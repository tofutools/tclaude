package flowtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func SetSteward(t *testing.T, reads, writes string) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Steward = &config.StewardConfig{Reads: reads, Writes: writes}
	require.NoError(t, config.Save(cfg))
}

// StewardCarryFlow is a Steward's lifecycle as the dashboard drives it.
type StewardCarryFlow struct {
	t    *testing.T
	F    *testharness.Flow
	Dash http.Handler
}

func NewStewardCarryFlow(t *testing.T) *StewardCarryFlow {
	f, _ := ProcessAuthoringFlow(t)
	StubScribeTerminal(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	return &StewardCarryFlow{t: t, F: f, Dash: DashMessageMux(t)}
}

func (c *StewardCarryFlow) Summon() string {
	c.t.Helper()
	rec := testharness.Serve(c.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(c.t, http.MethodPost, "/v1/scribe", map[string]any{
		"name": "steward", "scope": map[string]any{"kind": "steward"}, "brief": "Help.",
	})))
	require.Equalf(c.t, http.StatusOK, rec.Code, "summon body=%s", rec.Body.String())
	return DecodeScribeResp(c.t, rec).ConvID
}

func (c *StewardCarryFlow) Post(path string, body any) *httptest.ResponseRecorder {
	c.t.Helper()
	return testharness.Serve(c.Dash, testharness.JSONRequest(c.t, http.MethodPost, path, body))
}

func (c *StewardCarryFlow) ShutDown(conv string) {
	c.t.Helper()
	rec := c.Post("/api/agents/"+conv+"/retire", nil)
	require.Equalf(c.t, http.StatusOK, rec.Code, "retire body=%s", rec.Body.String())
}

func (c *StewardCarryFlow) AgentID(conv string) string {
	c.t.Helper()
	id, err := db.AgentIDForConv(conv)
	require.NoError(c.t, err)
	return id
}

func (c *StewardCarryFlow) SudoSlugs(conv string) map[string]*db.SudoGrant {
	c.t.Helper()
	rows, err := db.ListActiveSudoGrants(conv)
	require.NoError(c.t, err)
	out := map[string]*db.SudoGrant{}
	for _, row := range rows {
		out[row.Slug] = row
	}
	return out
}

const (
	HandoverWorker = "hand-aaaa-bbbb-cccc-000000000001"
	HandoverOther  = "hand-aaaa-bbbb-cccc-000000000002"
)

type stewardHandoverFlow struct {
	*StewardCarryFlow
}

func NewStewardHandoverFlow(t *testing.T) *stewardHandoverFlow {
	c := NewStewardCarryFlow(t)
	SetSteward(t, "", "")
	c.F.HaveGroup("team")
	for conv, tmux := range map[string]string{HandoverWorker: "hand1", HandoverOther: "hand2"} {
		c.F.HaveConvWithTitle(conv, "worker-"+tmux)
		c.F.HaveMember("team", conv)
		c.F.HaveAliveSession(conv, tmux, "tclaude-"+tmux, c.F.TestCwd(tmux))
	}
	return &stewardHandoverFlow{c}
}

func (s *stewardHandoverFlow) Handover(conv, then string) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.Post("/api/steward/handover", map[string]any{"agent": s.AgentID(conv), "then": then})
}

func (s *stewardHandoverFlow) MustHandover(conv, then string) {
	s.t.Helper()
	rec := s.Handover(conv, then)
	require.Equalf(s.t, http.StatusOK, rec.Code, "handover body=%s", rec.Body.String())
}

type handoverPreview struct {
	Gains []string `json:"gains"`
	Extra struct {
		Standing []string `json:"standing"`
	} `json:"extra"`
	Denied   []string `json:"denied"`
	Withheld []string `json:"withheld"`
	Refused  string   `json:"refused"`
	Previous *struct {
		Name  string   `json:"name"`
		Loses []string `json:"loses"`
		Keeps []string `json:"keeps"`
	} `json:"previous"`
}

func (s *stewardHandoverFlow) Preview(conv string) handoverPreview {
	s.t.Helper()
	rec := testharness.Serve(s.Dash, testharness.JSONRequest(s.t, http.MethodGet, "/api/steward/handover?agent="+s.AgentID(conv), nil))
	require.Equalf(s.t, http.StatusOK, rec.Code, "preview body=%s", rec.Body.String())
	var out handoverPreview
	require.NoError(s.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (s *stewardHandoverFlow) Roster() map[string]string {
	s.t.Helper()
	rec := testharness.Serve(s.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(s.t, http.MethodGet, "/v1/steward", nil)))
	require.Equalf(s.t, http.StatusOK, rec.Code, "roster body=%s", rec.Body.String())
	var out struct {
		Roster []struct {
			AgentID string `json:"agent_id"`
			Seat    string `json:"seat"`
		} `json:"roster"`
	}
	require.NoError(s.t, json.Unmarshal(rec.Body.Bytes(), &out))
	seats := map[string]string{}
	for _, row := range out.Roster {
		seats[row.AgentID] = row.Seat
	}
	return seats
}

// Addressee sends to "steward" as the operator and says who got it.
func (s *stewardHandoverFlow) Addressee(convs ...string) string {
	s.t.Helper()
	rec := s.Post("/api/operator-message", map[string]any{"to": "steward", "body": "who is it"})
	require.Equalf(s.t, http.StatusAccepted, rec.Code, "send body=%s", rec.Body.String())
	for _, conv := range convs {
		rows, err := db.ListAgentMessagesForConv(conv, 1)
		require.NoError(s.t, err)
		if len(rows) > 0 && rows[0].Body == "who is it" {
			return conv
		}
	}
	return ""
}

func (s *stewardHandoverFlow) RosterRows() []stewardRosterRow {
	s.t.Helper()
	rec := testharness.Serve(s.Dash, testharness.JSONRequest(s.t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(s.t, http.StatusOK, rec.Code)
	var snap struct {
		Roster []stewardRosterRow `json:"steward_roster"`
	}
	require.NoError(s.t, json.Unmarshal(rec.Body.Bytes(), &snap))
	return snap.Roster
}

type stewardRosterRow struct {
	AgentID string   `json:"agent_id"`
	Seat    string   `json:"seat"`
	Online  bool     `json:"online"`
	LastRan string   `json:"last_ran"`
	Keeps   []string `json:"keeps"`
}
