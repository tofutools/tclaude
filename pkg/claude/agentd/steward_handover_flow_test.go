package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestStewardHandover_ReplacesTheSteward(t *testing.T) {
	s := newStewardHandoverFlow(t)
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Steward = &config.StewardConfig{Name: "Stewie"}
	require.NoError(t, config.Save(cfg))
	old := s.Summon()
	require.NoError(t, db.SetAgentPermissionOverride(old, agentd.PermAgentRename, db.PermEffectGrant, "dashboard"))
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermHostRead, db.PermEffectDeny, "dashboard"))
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermAgentRename, db.PermEffectGrant, "dashboard"))

	preview := s.Preview(handoverWorker)
	assert.Contains(t, preview.Gains, agentd.PermFleetRead)
	assert.Contains(t, preview.Denied, agentd.PermHostRead)
	assert.Contains(t, preview.Extra.Standing, agentd.PermAgentRename, "what it holds above a Steward's defaults is shown")
	require.NotNil(t, preview.Previous)
	require.Equal(t, agentwire.FreshTitle(old), preview.Previous.Name)
	assert.Contains(t, preview.Previous.Loses, agentd.PermFleetRead)
	assert.Contains(t, preview.Previous.Keeps, agentd.PermAgentRename)

	s.MustHandover(handoverWorker, "roster")

	assert.Equal(t, "grant", stewardOverride(t, handoverWorker, agentd.PermFleetRead))
	assert.Equal(t, "deny", stewardOverride(t, handoverWorker, agentd.PermHostRead), "a deny stands")
	members, err := db.ListGroupsForConv(handoverWorker)
	require.NoError(t, err)
	assert.Len(t, members, 2, "it keeps its own group")

	_, held := stewardOverrideHeld(t, old, agentd.PermFleetRead)
	assert.False(t, held, "the old Steward loses what the role gave it")
	assert.Equal(t, "grant", stewardOverride(t, old, agentd.PermAgentRename), "and keeps what the operator gave it")

	assert.Equal(t, map[string]string{s.AgentID(handoverWorker): "active", s.AgentID(old): "standby"}, s.Roster())
	assert.Equal(t, handoverWorker, s.Addressee(handoverWorker, old), "the address follows the seat")

	rows, err := db.ListAgentMessagesForConv(handoverWorker, 10)
	require.NoError(t, err)
	var subjects []string
	for _, row := range rows {
		subjects = append(subjects, row.Subject)
		if row.Subject == "You are now the Steward" {
			assert.Contains(t, row.Body, `Your agent name is "worker-hand1".`)
			assert.NotContains(t, row.Body, "Stewie")
		}
	}
	assert.Contains(t, subjects, "You are now the Steward")
}

func TestStewardHandover_RosterSwitchIsReversible(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "roster")
	require.NoError(t, db.GrantAgentPermission(handoverOther, agentd.PermAgentRename, "dashboard"))
	// The operator takes one slug off this Steward. Coming back must not restore it.
	_, err := db.RevokeAgentPermission(handoverWorker, agentd.PermDrawingBoardsWrite)
	require.NoError(t, err)

	s.MustHandover(handoverOther, "roster")
	_, held := stewardOverrideHeld(t, handoverWorker, agentd.PermFleetRead)
	require.False(t, held)
	assert.Equal(t, s.AgentID(handoverOther), activeOf(s.Roster()))

	assert.Contains(t, s.Preview(handoverWorker).Withheld, agentd.PermDrawingBoardsWrite)
	s.MustHandover(handoverWorker, "keep")
	assert.Equal(t, "grant", stewardOverride(t, handoverWorker, agentd.PermFleetRead))
	_, held = stewardOverrideHeld(t, handoverWorker, agentd.PermDrawingBoardsWrite)
	assert.False(t, held, "what the operator took off stays off")

	assert.Equal(t, map[string]string{s.AgentID(handoverWorker): "active"}, s.Roster(), "keep leaves the roster")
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
	summoned := s.Summon()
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
	s.MustHandover(handoverWorker, "roster")
	assert.Equal(t, "steward", stored(handoverWorker).Role)
	assert.Equal(t, marker, stored(handoverWorker).Descr)

	type row struct{ Role, Descr string }
	shown := func() row {
		t.Helper()
		rec := testharness.Serve(s.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/groups/steward/members", nil)))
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
	rec := testharness.Serve(s.Dash, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	assert.Contains(t, rec.Body.String(), `"descr":"Steward of this machine"`)
	assert.NotContains(t, rec.Body.String(), marker)
	require.NoError(t, db.GrantAgentPermission(handoverWorker, agentd.PermSelfIntrospect, "test"))
	rec = testharness.Serve(s.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/whoami/full", nil), handoverWorker))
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
	rec = testharness.Serve(s.F.Mux, agentd.AsHumanPeer(edit))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, marker, stored(handoverWorker).Descr)
	add := testharness.JSONRequest(t, http.MethodPost, "/v1/groups/steward/members", map[string]any{"conv": handoverWorker, "role": "steward", "descr": "Steward of this machine"})
	rec = testharness.Serve(s.F.Mux, agentd.AsHumanPeer(add))
	require.Less(t, rec.Code, 300, rec.Body.String())
	assert.Equal(t, marker, stored(handoverWorker).Descr)
	assert.Equal(t, handoverWorker, s.Addressee(handoverWorker))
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
	old := s.Summon()
	oldAgent := s.AgentID(old)
	s.MustHandover(handoverWorker, "retire")
	state, err := db.AgentState(old)
	require.NoError(t, err)
	assert.Equal(t, db.AgentStateRetired, state)
	assert.NotContains(t, s.Roster(), oldAgent)
}

func TestStewardHandover_StepDownLeavesNobody(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "roster")
	rec := s.Post("/api/steward/step-down", map[string]any{"then": "roster"})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	assert.Equal(t, map[string]string{s.AgentID(handoverWorker): "standby"}, s.Roster())
	assert.Equal(t, http.StatusNotFound, s.Post("/api/operator-message", map[string]any{"to": "steward", "body": "x"}).Code)

	rec = s.Post("/api/steward/roster/remove", map[string]any{"agent": s.AgentID(handoverWorker)})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	assert.Empty(t, s.Roster())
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
		{http.MethodGet, "/v1/steward/handover?agent=" + s.AgentID(handoverWorker), nil},
		{http.MethodPost, "/v1/steward/handover", map[string]any{"agent": s.AgentID(handoverWorker)}},
		{http.MethodPost, "/v1/steward/step-down", map[string]any{}},
		{http.MethodPost, "/v1/steward/roster/remove", map[string]any{"agent": s.AgentID(handoverWorker)}},
	} {
		rec := testharness.Serve(s.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, route.method, route.path, route.body), handoverWorker))
		assert.Equalf(t, http.StatusForbidden, rec.Code, "%s %s body=%s", route.method, route.path, rec.Body.String())
	}
	assert.Empty(t, s.Roster())
}

// A member description does not make a Steward, also not for an agent that used
// to be one.
func TestStewardHandover_DemotedAgentCannotRejoinByGroupEdit(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "roster")
	require.Equal(t, http.StatusOK, s.Post("/api/steward/step-down", map[string]any{}).Code)

	g, err := db.GetAgentGroupByName("steward")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: g.ID, ConvID: handoverWorker, Descr: "Reusable scribe scope: steward/"}))
	seats := s.Roster()
	assert.Equal(t, "standby", seats[s.AgentID(handoverWorker)])
	assert.Equal(t, http.StatusNotFound, s.Post("/api/operator-message", map[string]any{"to": "steward", "body": "x"}).Code)
}

func TestStewardHandover_RefusedWhenStewardsOptedOut(t *testing.T) {
	s := newStewardHandoverFlow(t)
	setStewardsDisabled(t, true)
	rec := s.Handover(handoverWorker, "roster")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "stewards_disabled")
}

func TestStewardHandover_OperatorSummonReplacesAnOfflineSteward(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "roster")
	s.F.MarkOffline("tclaude-hand1")
	fresh := s.Summon()
	assert.Equal(t, s.AgentID(fresh), activeOf(s.Roster()))
	assert.Equal(t, "standby", s.Roster()[s.AgentID(handoverWorker)])
	_, held := stewardOverrideHeld(t, handoverWorker, agentd.PermFleetRead)
	assert.False(t, held)
}

func TestSteward_SummonWithoutABriefGetsTheDaemons(t *testing.T) {
	s := newStewardHandoverFlow(t)
	rec := testharness.Serve(s.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/scribe", map[string]any{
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
	old := s.Summon()
	require.NoError(t, db.CloseStewardRecord(s.AgentID(old), agentd.PermAgentRename))
	require.NoError(t, db.OfferStewardPermissions(s.AgentID(old), db.StewardRecordOpened))

	s.MustHandover(handoverWorker, "keep")
	_, held := stewardOverrideHeld(t, old, agentd.PermAgentRename)
	assert.False(t, held)
}

// What a promoted agent held by its own birth, as another scribe, is not the role's.
func TestStewardHandover_KeepsAnEarlierScribesOwnGrants(t *testing.T) {
	s := newStewardHandoverFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermFleetRead, db.PermEffectGrant, "<human>:scribe-summon:correlation-id=x"))
	s.MustHandover(handoverWorker, "roster")
	require.Equal(t, http.StatusOK, s.Post("/api/steward/step-down", map[string]any{}).Code)
	assert.Equal(t, "grant", stewardOverride(t, handoverWorker, agentd.PermFleetRead))
}

// A slug the agent held through the role's time is not one the operator took off.
func TestStewardHandover_LaterRevokeIsNotWithheld(t *testing.T) {
	s := newStewardHandoverFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermHostRead, db.PermEffectDeny, "dashboard"))
	s.MustHandover(handoverWorker, "roster")
	require.Equal(t, http.StatusOK, s.Post("/api/steward/step-down", map[string]any{}).Code)
	_, err := db.RevokeAgentPermission(handoverWorker, agentd.PermHostRead)
	require.NoError(t, err)
	assert.NotContains(t, s.Preview(handoverWorker).Withheld, agentd.PermHostRead)
}

func TestSteward_NameBelongsToTheSteward(t *testing.T) {
	s := newStewardHandoverFlow(t)
	rec := testharness.Serve(s.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/scribe", map[string]any{
		"name": "steward", "slugs": []string{agentd.PermFleetRead}, "brief": "Help.",
	})))
	assert.Equalf(t, http.StatusBadRequest, rec.Code, "body=%s", rec.Body.String())
}

// A shut-down Steward stays seated and resumable, and its roster entry says when
// it last ran, which is what the window offers Resume from. Starting fresh is an
// ordinary summon and puts it on the roster.
func TestStewardStopKeepsSeat(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "keep")
	id := s.AgentID(handoverWorker)
	rec := s.Post("/api/steward/stop", map[string]string{"agent_id": id})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Equal(t, id, activeOf(s.Roster()))
	require.False(t, s.RosterRows()[0].Online)
}

func TestStewardDirectoryThenStart(t *testing.T) {
	s := newStewardHandoverFlow(t)
	old := testutil.CanonicalTempDir(t)
	dir := testutil.CanonicalTempDir(t)
	const conv = "00000000-0000-4000-8000-000000000075"
	s.F.HaveAliveCodexSession(conv, "cx-standby", "cx-standby-pane", old)
	id, _, err := db.EnsureAgentForConv(conv, "test")
	require.NoError(t, err)
	body := map[string]string{"agent_id": id}
	saved := s.Post("/api/steward/alternatives", body)
	require.Equal(t, 201, saved.Code, saved.Body.String())
	stop := s.Post("/api/steward/stop", body)
	require.Equal(t, 200, stop.Code, stop.Body.String())
	edited := s.Post("/api/steward/directory", map[string]string{"agent_id": id, "dir": dir})
	require.Equal(t, 200, edited.Code, edited.Body.String())
	// Affected releases could pair the stale display cwd with the right
	// physical path. Start must use the recorded path even in that state.
	profile, err := db.ConversationResumeProfileForConv(conv)
	require.NoError(t, err)
	require.NotNil(t, profile)
	require.True(t, profile.ExplicitResumeDir)
	profile.Cwd = old
	require.NoError(t, db.SetConversationResumeProfile(conv, *profile))
	observer := installObservingResumeSpawner(t, nil)
	start := s.Post("/api/steward/start", body)
	require.Equal(t, 200, start.Code, start.Body.String())
	observer.mu.Lock()
	args := observer.args
	observer.mu.Unlock()
	require.Equal(t, dir, args.Cwd)
	require.True(t, args.CwdDecided)
	require.Equal(t, conv, args.ConvID)
	require.Equal(t, id, s.AgentID(conv))
}

func TestStewardDirectory(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "keep")
	id := s.AgentID(handoverWorker)
	old := testutil.CanonicalTempDir(t)
	dir := testutil.CanonicalTempDir(t)
	profile := db.ConversationResumeProfile{Version: db.RelaunchProfileVersion, Harness: harness.CodexName, Cwd: old}
	require.NoError(t, db.SetConversationResumeProfile(handoverWorker, profile))
	appServer := false
	launch := db.AgentRelaunchProfile{Version: db.RelaunchProfileVersion, CodexAppServer: &appServer}
	require.NoError(t, db.SetAgentRelaunchProfile(id, launch))
	save := func(agent, path string, want int) {
		rec := s.Post("/api/steward/directory", map[string]string{"agent_id": agent, "dir": path})
		require.Equal(t, want, rec.Code, rec.Body.String())
	}
	save(id, dir, 409)
	save(s.AgentID(handoverOther), dir, 409)
	s.F.MarkOffline("tclaude-hand1")
	appServer = true
	require.NoError(t, db.SetAgentRelaunchProfile(id, launch))
	save(id, dir, 409)
	appServer = false
	require.NoError(t, db.SetAgentRelaunchProfile(id, launch))
	save(id, dir+"/missing", 409)
	// json_set appends the folder flag after the source watermark.
	// Re-saving that same record must accept the database's own key order.
	profile.SourceSessionID = "original-launch"
	require.NoError(t, db.SetConversationResumeProfile(handoverWorker, profile))
	first := testutil.CanonicalTempDir(t)
	save(id, first, 200)
	save(id, dir, 200)
	after, err := db.ConversationResumeProfileForConv(handoverWorker)
	require.NoError(t, err)
	require.Equal(t, "original-launch", after.SourceSessionID)
	require.Equal(t, dir, after.Cwd)
	require.True(t, after.ExplicitResumeDir)
	p, err := resumeprovenance.Decode(after.ResumeProvenance)
	require.NoError(t, err)
	require.Equal(t, dir, p.Cwd.Path)
	require.Equal(t, id, activeOf(s.Roster()))
	require.DirExists(t, old)
	launch.CodexAppServer = nil
	require.NoError(t, db.SetAgentRelaunchProfile(id, launch))
	appServer = true
	profile.FallbackRelaunch = &db.AgentRelaunchProfile{Version: db.RelaunchProfileVersion, CodexAppServer: &appServer}
	require.NoError(t, db.SetConversationResumeProfile(handoverWorker, profile))
	save(id, dir, 409)
	profile.FallbackRelaunch = nil
	profile.Harness = harness.GeminiName
	require.NoError(t, db.SetConversationResumeProfile(handoverWorker, profile))
	save(id, dir, 409)
}

func TestSteward_ShutDownCanResumeOrStartFresh(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "keep")
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermNodeExec, db.PermEffectGrant, "<human-dashboard>"))
	s.F.MarkOffline("tclaude-hand1")

	roster := s.RosterRows()
	require.Len(t, roster, 1)
	assert.Equal(t, s.AgentID(handoverWorker), roster[0].AgentID)
	assert.Equal(t, db.StewardSeatActive, roster[0].Seat, "stopping does not take the seat")
	assert.False(t, roster[0].Online)
	assert.NotEmpty(t, roster[0].LastRan)
	assert.Equal(t, []string{agentd.PermNodeExec}, roster[0].Keeps, "Start fresh can say what stays with it")

	fresh := s.Summon()
	roster = s.RosterRows()
	require.Len(t, roster, 2)
	assert.Equal(t, s.AgentID(fresh), roster[0].AgentID)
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
	steward := s.Summon()
	name := agentwire.FreshTitle(steward)
	s.F.HaveAliveSession(steward, "stwd", "tclaude-stwd", s.F.TestCwd("work"))
	agentID := s.AgentID(steward)

	rec := postReincarnate(t, s.Dash, steward, map[string]any{"mode": "clear"})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var out struct {
		NewConv string `json:"new_conv"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEqual(t, steward, out.NewConv)

	assert.Equal(t, agentID, s.AgentID(out.NewConv), "the same agent")
	assert.Equal(t, "grant", stewardOverride(t, out.NewConv, agentd.PermFleetRead), "the same permissions")
	roster := s.RosterRows()
	require.NotEmpty(t, roster)
	assert.Equal(t, agentID, roster[0].AgentID, "the same seat")

	rows, err := db.ListAgentMessagesForConv(out.NewConv, 10)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Contains(t, rows[0].Body, fmt.Sprintf("Your agent name is %q.", name))
	assert.Contains(t, rows[0].Body, "You are still their Steward")
	assert.Contains(t, rows[0].Body, "Your access, set by the operator", "the brief comes back")
}

// The dashboard poll reads Steward liveness from its one tmux listing: the
// roster still tells a running Steward from a stopped one, without a
// has-session probe per Steward on every 2-second poll.
func TestSteward_SnapshotRosterForksNoHasSession(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "keep")
	s.F.MarkOffline("tclaude-hand1")
	fresh := s.Summon()
	s.F.HaveAliveSession(fresh, "stwd", "tclaude-stwd", s.F.TestCwd("stwd"))
	// The handover and the summon leave message deliveries draining in the
	// background, and a delivery probes its recipient's session: let them
	// finish so the count is the snapshot's own.
	agentd.WaitForBackgroundForTest()

	before := s.F.World.Tmux.CommandCount("has-session")
	roster := s.RosterRows()
	assert.Equal(t, 0, s.F.World.Tmux.CommandCount("has-session")-before,
		"the snapshot must not probe each Steward's tmux session")

	online := map[string]bool{}
	for _, row := range roster {
		online[row.AgentID] = row.Online
	}
	require.Contains(t, online, s.AgentID(fresh))
	require.Contains(t, online, s.AgentID(handoverWorker))
	assert.True(t, online[s.AgentID(fresh)], "the running Steward reads online")
	assert.False(t, online[s.AgentID(handoverWorker)], "the stopped Steward reads offline")
}

// A Steward on the roster stops scheduling from outside the role, and takes up
// where it left off in the seat. A job the operator disabled stays disabled, and
// one kept as a normal agent keeps running what it scheduled.
func TestSteward_RosterPausesScheduledJobsUntilReseated(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "keep")
	owner := s.AgentID(handoverWorker)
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

	s.MustHandover(handoverOther, "roster")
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

	s.MustHandover(handoverWorker, "keep")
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

	s.MustHandover(handoverOther, "keep")
	on, _ = enabled(running)
	assert.True(t, on, "one kept as a normal agent keeps its schedule")
}

// A group emptying and coming back is the other thing that pauses and runs a
// job, and it must not cut across the seat in either direction.
func TestSteward_StandbyJobsStayOutOfGroupRetireAndResume(t *testing.T) {
	s := newStewardHandoverFlow(t)
	s.MustHandover(handoverWorker, "keep")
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
	s.MustHandover(handoverOther, "roster")
	_, err = db.ReenableGroupRetiredCronJobs(team.ID)
	require.NoError(t, err)
	on, reason := state()
	assert.False(t, on, "resuming the group does not run a standby's job")
	assert.Equal(t, db.CronDisabledReasonStewardStandby, reason)

	require.NoError(t, db.RemoveAgentGroupMember(team.ID, handoverWorker))
	require.NoError(t, db.RemoveAgentGroupMember(team.ID, handoverOther))
	s.MustHandover(handoverWorker, "keep")
	on, reason = state()
	assert.False(t, on, "reseating does not fire at an empty group")
	assert.Equal(t, db.CronDisabledReasonGroupRetired, reason, "it waits for its group again")
}

func TestStewardAlternativeRepliesThroughInboxBeforeAnyRoleChange(t *testing.T) {
	s := newStewardHandoverFlow(t)
	id := s.AgentID(handoverWorker)
	body := map[string]any{"agent_id": id}
	saved := s.Post("/api/steward/alternatives", body)
	require.Equal(t, 201, saved.Code, saved.Body.String())
	check := func() int64 {
		w := s.Post("/api/steward/check", body)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "waiting")
		require.NotContains(t, w.Body.String(), "ready ")
		msgs, err := db.ListAgentMessagesForConv(handoverWorker, 1)
		require.NoError(t, err)
		require.NotEmpty(t, msgs)
		return msgs[0].ID
	}
	// Spawn initially records the pane wrapper. SessionStart then reports
	// the harness PID for the same launch while the question is in flight.
	row, err := db.FindSessionByConvID(handoverWorker)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.NoError(t, db.SetSessionExitLaunchGeneration(row.ID, strings.Repeat("a", 32)))
	mid := check()
	row.PID++
	require.NoError(t, db.SaveSession(row))
	require.Equal(t, mid, check(), "a corrected PID must not spend another check")
	msg, err := db.GetAgentMessage(mid)
	require.NoError(t, err)
	_, reply, ok := strings.Cut(msg.Body, "exact text: ")
	require.True(t, ok)
	answer := func(sender, text string) int {
		req := testharness.JSONRequest(t, http.MethodPost, fmt.Sprintf("/v1/messages/%d/reply", mid), map[string]string{"body": text})
		return testharness.Serve(s.F.Mux, agentd.AsAgentPeer(req, sender)).Code
	}
	require.Equal(t, 403, answer(handoverOther, reply))
	require.Equal(t, 409, answer(handoverWorker, "ready"))
	require.Equal(t, 200, answer(handoverWorker, reply))
	w := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodGet, "/api/steward/alternatives", nil))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"state":"ready"`)
	// Even reusing the label, conversation, timestamp and PID must not
	// transfer proof to a different launch.
	require.NoError(t, db.SetSessionExitLaunchGeneration(row.ID, strings.Repeat("b", 32)))
	require.Equal(t, 409, answer(handoverWorker, reply))
	require.NotEqual(t, mid, check())
	require.Empty(t, s.Roster(), "responding conveys neither the seat nor a standby position")
	require.False(t, db.IsExternalStewardConv(handoverWorker))
}

func TestStewardAlternativeStartsUnprivilegedBeforeHandover(t *testing.T) {
	s := newStewardHandoverFlow(t)
	old := s.Summon()
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Steward = &config.StewardConfig{Dir: cwd}
	require.NoError(t, config.Save(cfg))
	_, err = db.CreateSpawnProfile(&db.SpawnProfile{Name: "simulated", Harness: harness.DefaultName})
	require.NoError(t, err)
	rec := s.Post("/api/steward/alternatives", map[string]string{"name": "astra", "profile": "simulated"})
	require.Equal(t, 201, rec.Code, rec.Body.String())
	var choice struct {
		ID  string `json:"id"`
		Dir string `json:"dir"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &choice))
	require.NotEmpty(t, choice.ID)
	require.Equal(t, cwd, choice.Dir)
	start := func() string {
		rec := s.Post("/api/steward/start", map[string]string{"id": choice.ID})
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var row struct {
			AgentID string `json:"agent_id"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &row))
		return row.AgentID
	}
	aid := start()
	require.NotEmpty(t, aid)
	conv, err := db.CurrentConvForAgent(aid)
	require.NoError(t, err)
	require.NotEmpty(t, conv)
	name := agentwire.FreshTitle(conv)
	require.Regexp(t, `^astra-[0-9a-f]{8}$`, name)
	row, err := db.FindSessionByConvID(conv)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, cwd, row.Cwd)
	require.False(t, db.IsExternalStewardConv(conv))
	require.Equal(t, s.AgentID(old), activeOf(s.Roster()))
	require.NotContains(t, s.Roster(), aid)
	require.Equal(t, aid, start(), "retrying a start reuses the saved agent")
	s.F.MarkOffline(rowForStewardTest(t, conv))
	require.Equal(t, aid, start(), "resuming follows the same stable identity")
	require.Equal(t, name, agentwire.FreshTitle(conv))
	require.Equal(t, s.AgentID(old), activeOf(s.Roster()))
}

func TestStewardFreshFollowsStoppedSelection(t *testing.T) {
	s := newStewardHandoverFlow(t)
	_, err := db.CreateSpawnProfile(&db.SpawnProfile{Name: "simulated", Harness: harness.CodexName})
	require.NoError(t, err)
	dir := testutil.CanonicalTempDir(t)
	saved := s.Post("/api/steward/alternatives", map[string]string{"name": "astra", "profile": "simulated", "dir": dir})
	require.Equal(t, 201, saved.Code, saved.Body.String())
	var choice struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(saved.Body.Bytes(), &choice))
	start := s.Post("/api/steward/start", map[string]string{"id": choice.ID})
	require.Equal(t, 200, start.Code, start.Body.String())
	var row struct {
		AgentID string `json:"agent_id"`
	}
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &row))
	conv, err := db.CurrentConvForAgent(row.AgentID)
	require.NoError(t, err)
	s.MustHandover(conv, "roster")
	guard := map[string]any{"name": "steward", "scope": map[string]string{"kind": "steward"}, "source_agent_id": row.AgentID}
	require.Equal(t, 409, s.Post("/api/scribe", guard).Code)
	for i := range 2 {
		s.F.MarkOffline(rowForStewardTest(t, conv))
		prior := s.AgentID(conv)
		if i == 0 {
			rec := s.Post("/api/scribe", guard)
			require.Equal(t, 200, rec.Code, rec.Body.String())
			conv = decodeScribeResp(t, rec).ConvID
		} else {
			conv = s.Summon()
		}
		require.NotEqual(t, prior, s.AgentID(conv))
		require.Equal(t, "standby", s.Roster()[prior])
		require.Equal(t, s.AgentID(conv), activeOf(s.Roster()))
		require.Regexp(t, `^astra-[0-9a-f]{8}$`, agentwire.FreshTitle(conv))
		launch, err := db.FindSessionByConvID(conv)
		require.NoError(t, err)
		require.NotNil(t, launch)
		require.Equal(t, dir, launch.Cwd)
		require.Equal(t, harness.CodexName, launch.Harness)
		require.Equal(t, 409, s.Post("/api/scribe", guard).Code)
	}

	s.F.MarkOffline(rowForStewardTest(t, conv))
	guard["source_agent_id"] = s.AgentID(conv)
	_, err = db.DeleteSpawnProfile("simulated")
	require.NoError(t, err)
	rec := s.Post("/api/scribe", guard)
	require.Equal(t, 409, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "simulated")
	require.Equal(t, s.AgentID(conv), activeOf(s.Roster()))
}

func rowForStewardTest(t *testing.T, conv string) string {
	t.Helper()
	row, err := db.FindSessionByConvID(conv)
	require.NoError(t, err)
	require.NotNil(t, row)
	return row.TmuxSession
}

func TestStewardAlternativesRespectOptOut(t *testing.T) {
	s := newStewardHandoverFlow(t)
	setStewardsDisabled(t, true)
	body := map[string]string{"agent_id": s.AgentID(handoverWorker)}
	for _, path := range []string{"alternatives", "start", "check"} {
		rec := s.Post("/api/steward/"+path, body)
		require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "stewards_disabled")
	}
	rows, err := db.ListAgentMessagesForConv(handoverWorker, 1)
	require.NoError(t, err)
	require.Empty(t, rows)
}
