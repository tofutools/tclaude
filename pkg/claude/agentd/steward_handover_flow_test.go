package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

const (
	handoverWorker = "hand-aaaa-bbbb-cccc-000000000001"
	handoverOther  = "hand-aaaa-bbbb-cccc-000000000002"
)

type stewardHandoverFlow struct {
	*stewardCarryFlow
}

func newStewardHandoverFlow(t *testing.T) *stewardHandoverFlow {
	c := newStewardCarryFlow(t)
	setSteward(t, "", "")
	c.f.HaveGroup("team")
	for conv, tmux := range map[string]string{handoverWorker: "hand1", handoverOther: "hand2"} {
		c.f.HaveConvWithTitle(conv, "worker-"+tmux)
		c.f.HaveMember("team", conv)
		c.f.HaveAliveSession(conv, tmux, "tclaude-"+tmux, c.f.TestCwd(tmux))
	}
	return &stewardHandoverFlow{c}
}

func (s *stewardHandoverFlow) handover(conv, then string) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.post("/api/steward/handover", map[string]any{"agent": s.agentID(conv), "then": then})
}

func (s *stewardHandoverFlow) mustHandover(conv, then string) {
	s.t.Helper()
	rec := s.handover(conv, then)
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

func (s *stewardHandoverFlow) preview(conv string) handoverPreview {
	s.t.Helper()
	rec := testharness.Serve(s.dash, testharness.JSONRequest(s.t, http.MethodGet, "/api/steward/handover?agent="+s.agentID(conv), nil))
	require.Equalf(s.t, http.StatusOK, rec.Code, "preview body=%s", rec.Body.String())
	var out handoverPreview
	require.NoError(s.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (s *stewardHandoverFlow) roster() map[string]string {
	s.t.Helper()
	rec := testharness.Serve(s.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(s.t, http.MethodGet, "/v1/steward", nil)))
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

// addressee sends to "steward" as the operator and says who got it.
func (s *stewardHandoverFlow) addressee(convs ...string) string {
	s.t.Helper()
	rec := s.post("/api/operator-message", map[string]any{"to": "steward", "body": "who is it"})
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

func TestStewardHandover_ReplacesTheSteward(t *testing.T) {
	s := newStewardHandoverFlow(t)
	old := s.summon()
	require.NoError(t, db.SetAgentPermissionOverride(old, agentd.PermAgentRename, db.PermEffectGrant, "dashboard"))
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermHostRead, db.PermEffectDeny, "dashboard"))
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermAgentRename, db.PermEffectGrant, "dashboard"))

	preview := s.preview(handoverWorker)
	assert.Contains(t, preview.Gains, agentd.PermFleetRead)
	assert.Contains(t, preview.Denied, agentd.PermHostRead)
	assert.Contains(t, preview.Extra.Standing, agentd.PermAgentRename, "what it holds above a Steward's defaults is shown")
	require.NotNil(t, preview.Previous)
	assert.Contains(t, preview.Previous.Loses, agentd.PermFleetRead)
	assert.Contains(t, preview.Previous.Keeps, agentd.PermAgentRename)

	s.mustHandover(handoverWorker, "roster")

	assert.Equal(t, "grant", stewardOverride(t, handoverWorker, agentd.PermFleetRead))
	assert.Equal(t, "deny", stewardOverride(t, handoverWorker, agentd.PermHostRead), "a deny stands")
	members, err := db.ListGroupsForConv(handoverWorker)
	require.NoError(t, err)
	assert.Len(t, members, 2, "it keeps its own group")

	_, held := stewardOverrideHeld(t, old, agentd.PermFleetRead)
	assert.False(t, held, "the old Steward loses what the role gave it")
	assert.Equal(t, "grant", stewardOverride(t, old, agentd.PermAgentRename), "and keeps what the operator gave it")

	assert.Equal(t, map[string]string{s.agentID(handoverWorker): "active", s.agentID(old): "standby"}, s.roster())
	assert.Equal(t, handoverWorker, s.addressee(handoverWorker, old), "the address follows the seat")

	rows, err := db.ListAgentMessagesForConv(handoverWorker, 10)
	require.NoError(t, err)
	var subjects []string
	for _, row := range rows {
		subjects = append(subjects, row.Subject)
	}
	assert.Contains(t, subjects, "You are now the Steward")
}

func TestStewardHandover_RosterSwitchIsReversible(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "roster")
	require.NoError(t, db.GrantAgentPermission(handoverOther, agentd.PermAgentRename, "dashboard"))
	// The operator takes one slug off this Steward. Coming back must not restore it.
	_, err := db.RevokeAgentPermission(handoverWorker, agentd.PermDrawingBoardsWrite)
	require.NoError(t, err)

	s.mustHandover(handoverOther, "roster")
	_, held := stewardOverrideHeld(t, handoverWorker, agentd.PermFleetRead)
	require.False(t, held)
	assert.Equal(t, s.agentID(handoverOther), activeOf(s.roster()))

	assert.Contains(t, s.preview(handoverWorker).Withheld, agentd.PermDrawingBoardsWrite)
	s.mustHandover(handoverWorker, "keep")
	assert.Equal(t, "grant", stewardOverride(t, handoverWorker, agentd.PermFleetRead))
	_, held = stewardOverrideHeld(t, handoverWorker, agentd.PermDrawingBoardsWrite)
	assert.False(t, held, "what the operator took off stays off")

	assert.Equal(t, map[string]string{s.agentID(handoverWorker): "active"}, s.roster(), "keep leaves the roster")
	_, held = stewardOverrideHeld(t, handoverOther, agentd.PermFleetRead)
	assert.False(t, held)
	assert.Equal(t, "grant", stewardOverride(t, handoverOther, agentd.PermAgentRename), "its own grant outlives the role")
}

// Scenario: a Steward is called steward in the lists, not scribe, whether it was summoned, handed
// the role, or there before the word. What it is recognised by stays as it is stored.
func TestSteward_TheRoleSaysSteward(t *testing.T) {
	const marker = "Reusable scribe scope: steward/"
	require.Equal(t, marker, db.StewardMemberDescr)
	s := newStewardHandoverFlow(t)
	summoned := s.summon()
	g, err := db.GetAgentGroupByName("steward")
	require.NoError(t, err)
	stored := func(conv string) *db.AgentGroupMember {
		t.Helper()
		m, err := db.FindMemberInGroup(g.ID, conv)
		require.NoError(t, err)
		require.NotNil(t, m)
		return m
	}
	assert.Equal(t, "steward", stored(summoned).Role)
	assert.Equal(t, marker, stored(summoned).Descr)
	s.mustHandover(handoverWorker, "roster")
	assert.Equal(t, "steward", stored(handoverWorker).Role)
	assert.Equal(t, marker, stored(handoverWorker).Descr)

	type row struct{ Role, Descr string }
	shown := func() row {
		t.Helper()
		rec := testharness.Serve(s.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/groups/steward/members", nil)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out []struct {
			ConvID string `json:"conv_id"`
			Role   string `json:"role"`
			Descr  string `json:"descr"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
		for _, m := range out {
			if m.ConvID == handoverWorker {
				return row{m.Role, m.Descr}
			}
		}
		return row{}
	}
	assert.Equal(t, row{"steward", "Steward of this machine"}, shown())
	rec := testharness.Serve(s.dash, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	assert.Contains(t, rec.Body.String(), `"descr":"Steward of this machine"`)
	assert.NotContains(t, rec.Body.String(), marker)
	require.NoError(t, db.GrantAgentPermission(handoverWorker, agentd.PermSelfIntrospect, "test"))
	rec = testharness.Serve(s.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/whoami/full", nil), handoverWorker))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Steward of this machine")
	assert.NotContains(t, rec.Body.String(), marker)

	// One from before is renamed when the daemon starts; a role that somebody wrote stays.
	set := func(role string) {
		t.Helper()
		_, err := db.UpdateAgentGroupMember(g.ID, handoverWorker, &role, nil)
		require.NoError(t, err)
	}
	set("scribe")
	agentd.ReconcileStewardAccessForTest()
	assert.Equal(t, "steward", stored(handoverWorker).Role)
	set("chief of staff")
	agentd.ReconcileStewardAccessForTest()
	assert.Equal(t, "chief of staff", stored(handoverWorker).Role)

	// An editor that sends back the description it was shown changes nothing.
	edit := testharness.JSONRequest(t, http.MethodPatch, "/v1/groups/steward/members/"+handoverWorker, map[string]any{"descr": "Steward of this machine"})
	rec = testharness.Serve(s.f.Mux, agentd.AsHumanPeer(edit))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, marker, stored(handoverWorker).Descr)
	add := testharness.JSONRequest(t, http.MethodPost, "/v1/groups/steward/members", map[string]any{"conv": handoverWorker, "role": "steward", "descr": "Steward of this machine"})
	rec = testharness.Serve(s.f.Mux, agentd.AsHumanPeer(add))
	require.Less(t, rec.Code, 300, rec.Body.String())
	assert.Equal(t, marker, stored(handoverWorker).Descr)
	assert.Equal(t, handoverWorker, s.addressee(handoverWorker))
}

func activeOf(seats map[string]string) string {
	for agentID, seat := range seats {
		if seat == "active" {
			return agentID
		}
	}
	return ""
}

func TestStewardHandover_RetiringTheOldSteward(t *testing.T) {
	s := newStewardHandoverFlow(t)
	old := s.summon()
	oldAgent := s.agentID(old)
	s.mustHandover(handoverWorker, "retire")
	state, err := db.AgentState(old)
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateRetired, state)
	assert.NotContains(t, s.roster(), oldAgent)
}

func TestStewardHandover_StepDownLeavesNobody(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "roster")
	rec := s.post("/api/steward/step-down", map[string]any{"then": "roster"})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	assert.Equal(t, map[string]string{s.agentID(handoverWorker): "standby"}, s.roster())
	assert.Equal(t, http.StatusNotFound, s.post("/api/operator-message", map[string]any{"to": "steward", "body": "x"}).Code)

	rec = s.post("/api/steward/roster/remove", map[string]any{"agent": s.agentID(handoverWorker)})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	assert.Empty(t, s.roster())
}

// No route takes an agent, whatever it holds: there is no slug to grant or sudo.
func TestStewardHandover_IsHumanOnly(t *testing.T) {
	s := newStewardHandoverFlow(t)
	require.NoError(t, db.GrantAgentPermission(handoverWorker, agentd.PermPermissionsGrant, "test"))
	for _, route := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/v1/steward", nil},
		{http.MethodGet, "/v1/steward/handover?agent=" + s.agentID(handoverWorker), nil},
		{http.MethodPost, "/v1/steward/handover", map[string]any{"agent": s.agentID(handoverWorker)}},
		{http.MethodPost, "/v1/steward/step-down", map[string]any{}},
		{http.MethodPost, "/v1/steward/roster/remove", map[string]any{"agent": s.agentID(handoverWorker)}},
	} {
		rec := testharness.Serve(s.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, route.method, route.path, route.body), handoverWorker))
		assert.Equalf(t, http.StatusForbidden, rec.Code, "%s %s body=%s", route.method, route.path, rec.Body.String())
	}
	assert.Empty(t, s.roster())
}

// A member description does not make a Steward, also not for an agent that used
// to be one.
func TestStewardHandover_DemotedAgentCannotRejoinByGroupEdit(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "roster")
	require.Equal(t, http.StatusOK, s.post("/api/steward/step-down", map[string]any{}).Code)

	g, err := db.GetAgentGroupByName("steward")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: g.ID, ConvID: handoverWorker, Descr: "Reusable scribe scope: steward/"}))
	seats := s.roster()
	assert.Equal(t, "standby", seats[s.agentID(handoverWorker)])
	assert.Equal(t, http.StatusNotFound, s.post("/api/operator-message", map[string]any{"to": "steward", "body": "x"}).Code)
}

func TestStewardHandover_RefusedWhenStewardsOptedOut(t *testing.T) {
	s := newStewardHandoverFlow(t)
	setStewardsDisabled(t, true)
	rec := s.handover(handoverWorker, "roster")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "stewards_disabled")
}

func TestStewardHandover_OperatorSummonReplacesAnOfflineSteward(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "roster")
	s.f.MarkOffline("tclaude-hand1")
	fresh := s.summon()
	assert.Equal(t, s.agentID(fresh), activeOf(s.roster()))
	assert.Equal(t, "standby", s.roster()[s.agentID(handoverWorker)])
	_, held := stewardOverrideHeld(t, handoverWorker, agentd.PermFleetRead)
	assert.False(t, held)
}

func TestSteward_SummonWithoutABriefGetsTheDaemons(t *testing.T) {
	s := newStewardHandoverFlow(t)
	rec := testharness.Serve(s.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/scribe", map[string]any{
		"name": "steward", "scope": map[string]any{"kind": "steward"},
	})))
	require.Equalf(t, http.StatusOK, rec.Code, "summon body=%s", rec.Body.String())
	rows, err := db.ListAgentMessagesForConv(decodeScribeResp(t, rec).ConvID, 10)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Contains(t, rows[len(rows)-1].Body, "tclaude agent drawing-board show")
	assert.Contains(t, rows[len(rows)-1].Body, "--ask-human")
}

// A Steward that predates the record has an empty one, so what it was born with
// has to go by its label.
func TestStewardHandover_SummonedStewardLosesItsBirthGrants(t *testing.T) {
	s := newStewardHandoverFlow(t)
	require.NoError(t, db.SetStewardCarriedPermission(agentd.PermAgentRename, db.Grant(), "test"))
	old := s.summon()
	require.NoError(t, db.CloseStewardRecord(s.agentID(old), agentd.PermAgentRename))
	require.NoError(t, db.OfferStewardPermissions(s.agentID(old), db.StewardRecordOpened))

	s.mustHandover(handoverWorker, "keep")
	_, held := stewardOverrideHeld(t, old, agentd.PermAgentRename)
	assert.False(t, held)
}

// What a promoted agent held by its own birth, as another scribe, is not the role's.
func TestStewardHandover_KeepsAnEarlierScribesOwnGrants(t *testing.T) {
	s := newStewardHandoverFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermFleetRead, db.PermEffectGrant, "<human>:scribe-summon:correlation-id=x"))
	s.mustHandover(handoverWorker, "roster")
	require.Equal(t, http.StatusOK, s.post("/api/steward/step-down", map[string]any{}).Code)
	assert.Equal(t, "grant", stewardOverride(t, handoverWorker, agentd.PermFleetRead))
}

// A slug the agent held through the role's time is not one the operator took off.
func TestStewardHandover_LaterRevokeIsNotWithheld(t *testing.T) {
	s := newStewardHandoverFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermHostRead, db.PermEffectDeny, "dashboard"))
	s.mustHandover(handoverWorker, "roster")
	require.Equal(t, http.StatusOK, s.post("/api/steward/step-down", map[string]any{}).Code)
	_, err := db.RevokeAgentPermission(handoverWorker, agentd.PermHostRead)
	require.NoError(t, err)
	assert.NotContains(t, s.preview(handoverWorker).Withheld, agentd.PermHostRead)
}

func TestSteward_NameBelongsToTheSteward(t *testing.T) {
	s := newStewardHandoverFlow(t)
	rec := testharness.Serve(s.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/scribe", map[string]any{
		"name": "steward", "slugs": []string{agentd.PermFleetRead}, "brief": "Help.",
	})))
	assert.Equalf(t, http.StatusBadRequest, rec.Code, "body=%s", rec.Body.String())
}

// A shut-down Steward stays seated and resumable, and its roster entry says when
// it last ran, which is what the window offers Resume from. Starting fresh is an
// ordinary summon and puts it on the roster.
func TestSteward_ShutDownCanResumeOrStartFresh(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "keep")
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermNodeExec, db.PermEffectGrant, "<human-dashboard>"))
	s.f.MarkOffline("tclaude-hand1")

	roster := s.rosterRows()
	require.Len(t, roster, 1)
	assert.Equal(t, s.agentID(handoverWorker), roster[0].AgentID)
	assert.Equal(t, db.StewardSeatActive, roster[0].Seat, "stopping does not take the seat")
	assert.False(t, roster[0].Online)
	assert.NotEmpty(t, roster[0].LastRan)
	assert.Equal(t, []string{agentd.PermNodeExec}, roster[0].Keeps, "Start fresh can say what stays with it")

	fresh := s.summon()
	roster = s.rosterRows()
	require.Len(t, roster, 2)
	assert.Equal(t, s.agentID(fresh), roster[0].AgentID)
	assert.Equal(t, db.StewardSeatStandby, roster[1].Seat, "the old one goes on the roster")
	rows, err := db.ListAgentMessagesForConv(handoverWorker, 20)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Contains(t, rows[0].Body, "Stop acting as the Steward", "it hears so when it next resumes")
	assert.Contains(t, rows[0].Body, agentd.PermNodeExec)
}

// Clear context keeps the agent and starts a new conversation with its role.
func TestSteward_ClearContextKeepsTheAgentAndRestoresTheBrief(t *testing.T) {
	s := newStewardHandoverFlow(t)
	steward := s.summon()
	s.f.HaveAliveSession(steward, "stwd", "tclaude-stwd", s.f.TestCwd("work"))
	agentID := s.agentID(steward)

	rec := postReincarnate(t, s.dash, steward, map[string]any{"mode": "clear"})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var out struct {
		NewConv string `json:"new_conv"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEqual(t, steward, out.NewConv)

	assert.Equal(t, agentID, s.agentID(out.NewConv), "the same agent")
	assert.Equal(t, "grant", stewardOverride(t, out.NewConv, agentd.PermFleetRead), "the same permissions")
	roster := s.rosterRows()
	require.NotEmpty(t, roster)
	assert.Equal(t, agentID, roster[0].AgentID, "the same seat")

	rows, err := db.ListAgentMessagesForConv(out.NewConv, 10)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Contains(t, rows[0].Body, "You are still their Steward")
	assert.Contains(t, rows[0].Body, "Your access, set by the operator", "the brief comes back")
}

func (s *stewardHandoverFlow) rosterRows() []stewardRosterRow {
	s.t.Helper()
	rec := testharness.Serve(s.dash, testharness.JSONRequest(s.t, http.MethodGet, "/api/snapshot", nil))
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

// The dashboard poll reads Steward liveness from its one tmux listing: the
// roster still tells a running Steward from a stopped one, without a
// has-session probe per Steward on every 2-second poll.
func TestSteward_SnapshotRosterForksNoHasSession(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "keep")
	s.f.MarkOffline("tclaude-hand1")
	fresh := s.summon()
	s.f.HaveAliveSession(fresh, "stwd", "tclaude-stwd", s.f.TestCwd("stwd"))
	// The handover and the summon leave message deliveries draining in the
	// background, and a delivery probes its recipient's session: let them
	// finish so the count is the snapshot's own.
	agentd.WaitForBackgroundForTest()

	before := s.f.World.Tmux.CommandCount("has-session")
	roster := s.rosterRows()
	assert.Equal(t, 0, s.f.World.Tmux.CommandCount("has-session")-before,
		"the snapshot must not probe each Steward's tmux session")

	online := map[string]bool{}
	for _, row := range roster {
		online[row.AgentID] = row.Online
	}
	require.Contains(t, online, s.agentID(fresh))
	require.Contains(t, online, s.agentID(handoverWorker))
	assert.True(t, online[s.agentID(fresh)], "the running Steward reads online")
	assert.False(t, online[s.agentID(handoverWorker)], "the stopped Steward reads offline")
}

// A Steward on the roster stops scheduling from outside the role, and takes up
// where it left off in the seat. A job the operator disabled stays disabled, and
// one kept as a normal agent keeps running what it scheduled.
func TestSteward_RosterPausesScheduledJobsUntilReseated(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "keep")
	owner := s.agentID(handoverWorker)
	job := func(name, ownerConv string, enabled bool) int64 {
		group, err := db.GetAgentGroupByName("team")
		require.NoError(t, err)
		id, err := db.InsertAgentCronJob(&db.AgentCronJob{
			Name: name, OwnerConv: ownerConv, TargetKind: db.CronTargetGroup, GroupID: group.ID,
			IntervalSeconds: 600, Body: "check in", ActionKind: db.CronActionMessage, Enabled: enabled,
		})
		require.NoError(t, err)
		return id
	}
	enabled := func(id int64) (bool, string) {
		row, err := db.GetAgentCronJob(id)
		require.NoError(t, err)
		return row.Enabled, row.DisabledReason
	}
	running := job("running", handoverWorker, true)
	byHand := job("by-hand", handoverWorker, false)
	others := job("others", handoverOther, true)
	team, err := db.GetAgentGroupByName("team")
	require.NoError(t, err)
	order, err := db.InsertStandingOrder(&db.StandingOrder{
		Name: "order", OwnerAgent: owner, TargetKind: db.StandingTargetGroup, GroupID: team.ID,
		Summary: "Remember.", TriggerEvent: db.StandingTriggerSessionStart, TriggerSources: []string{db.StandingSourceCompact},
		Timing: db.StandingTimingSameContinuation, Cadence: db.StandingCadenceAlways, Enabled: true,
	})
	require.NoError(t, err)

	s.mustHandover(handoverOther, "roster")
	on, reason := enabled(running)
	assert.False(t, on)
	assert.Equal(t, db.CronDisabledReasonStewardStandby, reason)
	on, reason = enabled(byHand)
	assert.False(t, on)
	assert.Empty(t, reason, "the operator's own choice carries no marker")
	on, _ = enabled(others)
	assert.True(t, on, "only what the standby owns")
	stored, err := db.GetStandingOrder(order)
	require.NoError(t, err)
	assert.False(t, stored.Enabled, "a standing order pauses with the jobs")
	rows, err := db.ListAgentMessagesForConv(handoverWorker, 20)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Contains(t, rows[0].Body, "Your 2 scheduled job(s) are paused until you take the seat again.")

	s.mustHandover(handoverWorker, "keep")
	on, reason = enabled(running)
	assert.True(t, on, "back in the seat")
	assert.Empty(t, reason)
	on, _ = enabled(byHand)
	assert.False(t, on, "a job disabled by hand stays disabled")
	stored, err = db.GetStandingOrder(order)
	require.NoError(t, err)
	assert.True(t, stored.Enabled)
	rows, err = db.ListAgentMessagesForConv(handoverWorker, 20)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Contains(t, rows[0].Body, "Your 2 paused scheduled job(s) are running again.")

	s.mustHandover(handoverOther, "keep")
	on, _ = enabled(running)
	assert.True(t, on, "one kept as a normal agent keeps its schedule")
}

// A group emptying and coming back is the other thing that pauses and runs a
// job, and it must not cut across the seat in either direction.
func TestSteward_StandbyJobsStayOutOfGroupRetireAndResume(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.mustHandover(handoverWorker, "keep")
	team, err := db.GetAgentGroupByName("team")
	require.NoError(t, err)
	id, err := db.InsertAgentCronJob(&db.AgentCronJob{
		Name: "job", OwnerConv: handoverWorker, TargetKind: db.CronTargetGroup, GroupID: team.ID,
		IntervalSeconds: 600, Body: "check in", ActionKind: db.CronActionMessage, Enabled: true,
	})
	require.NoError(t, err)
	state := func() (bool, string) {
		row, err := db.GetAgentCronJob(id)
		require.NoError(t, err)
		return row.Enabled, row.DisabledReason
	}

	_, err = db.DisableGroupTargetCronJobsForRetire(team.ID)
	require.NoError(t, err)
	s.mustHandover(handoverOther, "roster")
	_, err = db.ReenableGroupRetiredCronJobs(team.ID)
	require.NoError(t, err)
	on, reason := state()
	assert.False(t, on, "resuming the group does not run a standby's job")
	assert.Equal(t, db.CronDisabledReasonStewardStandby, reason)

	require.NoError(t, db.RemoveAgentGroupMember(team.ID, handoverWorker))
	require.NoError(t, db.RemoveAgentGroupMember(team.ID, handoverOther))
	s.mustHandover(handoverWorker, "keep")
	on, reason = state()
	assert.False(t, on, "reseating does not fire at an empty group")
	assert.Equal(t, db.CronDisabledReasonGroupRetired, reason, "it waits for its group again")
}
