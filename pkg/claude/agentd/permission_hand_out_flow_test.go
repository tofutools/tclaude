package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/configbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// An agent gives others only what it has itself, by every way of giving it; the operator
// gives what they like, and what they approve is theirs to give.
const handLead, handWorker = "hand-lead-aaaa-bbbb-000000000001", "hand-work-aaaa-bbbb-000000000002"

func newHandOut(t *testing.T, slugs ...string) *chatFlow {
	t.Helper()
	f := newFlow(t)
	f.HaveGroup("alpha")
	f.HaveGroup("rich")
	for _, conv := range []string{handLead, handWorker} {
		f.HaveConvWithTitle(conv, conv[5:9])
		f.HaveMember("alpha", conv)
	}
	h := &chatFlow{t, f}
	h.leadHas(slugs...)
	return h
}

func (h *chatFlow) leadHas(slugs ...string) {
	h.t.Helper()
	for _, s := range slugs {
		require.NoError(h.t, db.GrantAgentPermission(handLead, s, "test"))
	}
}

func handOutSlugsOf(t *testing.T, conv string) []string {
	t.Helper()
	slugs, err := db.ListAgentPermissionsForConv(conv)
	require.NoError(t, err)
	return slugs
}

func TestHandOut_Grant(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant)
	grant := func(caller, target, slug string) (int, string) {
		rec := h.call(caller, http.MethodPost, "/v1/permissions/grant", map[string]any{"target": target, "slug": slug})
		return rec.Code, rec.Body.String()
	}
	for _, target := range []string{handWorker, handLead, "default"} {
		code, body := grant(handLead, target, agentd.PermHumanNotify)
		assert.Equal(t, http.StatusForbidden, code, body)
		assert.Contains(t, body, "tclaude agent sudo request "+agentd.PermHumanNotify)
	}
	assert.NotContains(t, handOutSlugsOf(t, handWorker), agentd.PermHumanNotify)
	code, body := grant("", handWorker, agentd.PermHumanNotify)
	assert.Equal(t, http.StatusOK, code, "the operator: %s", body)

	h.leadHas(agentd.PermHumanNotify)
	code, body = grant(handLead, handWorker, agentd.PermHumanNotify)
	assert.Equal(t, http.StatusOK, code, body)

	// The right over all group rights is one of its own, and has them all: it is given only by
	// who has it, and by nobody who is denied one of them.
	code, _ = grant(handLead, handWorker, agentd.PermGroupsAdmin)
	assert.Equal(t, http.StatusForbidden, code)
	h.leadHas(agentd.PermGroupsAdmin)
	code, body = grant(handLead, handWorker, agentd.PermGroupsMembersAdd)
	assert.Equal(t, http.StatusOK, code, "a part of what it has: %s", body)
	require.NoError(t, db.SetAgentPermissionOverride(handLead, agentd.PermGroupsDelete, db.PermEffectDeny, "test"))
	code, body = grant(handLead, handWorker, agentd.PermGroupsAdmin)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, body, agentd.PermGroupsDelete)
}

// What the operator approves is their grant, also when the agent may grant in general.
func TestHandOut_ApprovedByTheOperator(t *testing.T) {
	for _, approve := range []bool{true, false} {
		for _, slugs := range [][]string{{agentd.PermPermissionsGrant}, nil} {
			t.Run(fmt.Sprintf("approve %v, holds %v", approve, slugs), func(t *testing.T) {
				h := newHandOut(t, slugs...)
				t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
				asked, restore := agentd.StubCountingApprovalForTest(approve)
				t.Cleanup(restore)
				req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/permissions/grant",
					map[string]any{"target": handWorker, "slug": agentd.PermHumanNotify}), handLead)
				req.Header.Set("X-Tclaude-Ask-Human", "5s")
				rec := testharness.Serve(h.f.Mux, req)
				assert.Equal(t, int32(1), asked(), "asked once")
				if approve {
					assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					assert.Contains(t, handOutSlugsOf(t, handWorker), agentd.PermHumanNotify)
				} else {
					assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
					assert.NotContains(t, handOutSlugsOf(t, handWorker), agentd.PermHumanNotify)
				}
			})
		}
	}
}

func TestHandOut_Ownership(t *testing.T) {
	h := newHandOut(t, agentd.PermGroupsOwnersManage)
	own := func(caller, group, conv string) int {
		return h.call(caller, http.MethodPost, "/v1/groups/"+group+"/owners", map[string]any{"conv": conv}).Code
	}
	assert.Equal(t, http.StatusForbidden, own(handLead, "rich", handLead), "itself")
	assert.Equal(t, http.StatusForbidden, own(handLead, "rich", handWorker))
	require.Equal(t, http.StatusOK, own("", "alpha", handLead), "the operator")
	assert.Equal(t, http.StatusOK, own(handLead, "alpha", handWorker), "an owner of the group has what an owner has")
	assert.Equal(t, http.StatusForbidden, own(handLead, "rich", handWorker), "in that group, not in another")
}

func TestHandOut_OwnerScopesAndGroupGrants(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke,
		agentd.PermGroupsSettingsOwnerScopes, agentd.PermGroupsSettingsMemberPermissions)
	patch := func(caller string, body map[string]any) (int, string) {
		rec := h.call(caller, http.MethodPatch, "/v1/groups/rich", body)
		return rec.Code, rec.Body.String()
	}
	narrow := map[string]any{"owner_scopes": map[string]any{agentd.PermGroupsMembersSpawn: map[string]any{"spawn_profile": []string{"p1"}}}}
	code, body := patch(handLead, narrow)
	assert.Equal(t, http.StatusOK, code, "narrower is no gift: %s", body)
	code, _ = patch(handLead, map[string]any{"owner_scopes": map[string]any{}})
	assert.Equal(t, http.StatusForbidden, code, "wider is")

	code, _ = patch(handLead, map[string]any{"permissions": []string{agentd.PermHumanNotify}})
	assert.Equal(t, http.StatusForbidden, code)
	code, body = patch("", map[string]any{"permissions": []string{agentd.PermHumanNotify}})
	require.Equal(t, http.StatusOK, code, body)
	h.leadHas(agentd.PermHumanClipboard)
	code, body = patch(handLead, map[string]any{"permissions": []string{agentd.PermHumanNotify, agentd.PermHumanClipboard}})
	assert.Equal(t, http.StatusOK, code, "what the group has stays, and is not judged again: %s", body)
}

func TestHandOut_DefaultListByABundle(t *testing.T) {
	h := newHandOut(t, agentd.PermConfigImport)
	var b configbundle.Bundle
	testharness.DecodeJSON(t, h.call("", http.MethodGet, "/v1/config-bundle/export?only=default-permissions", nil), &b)
	b.Sections["default-permissions"][0].Value = json.RawMessage(`["human.notify"]`)
	in := map[string]any{"apply": true, "replace": true, "bundle": b}
	has := func() bool {
		cfg, err := config.Load()
		require.NoError(t, err)
		return cfg.HasDefaultPermission(agentd.PermHumanNotify)
	}
	rec := h.call(handLead, http.MethodPost, "/v1/config-bundle/import", in)
	assert.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, has())
	rec = h.call("", http.MethodPost, "/v1/config-bundle/import", in)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, has())
}

// A schedule runs with the rights of who it belongs to.
func TestHandOut_ScheduleOfTheOperator(t *testing.T) {
	h := newHandOut(t, agentd.PermGroupsMessagesSchedule, agentd.PermGroupsMembersSpawn)
	for _, conv := range []string{handLead, handWorker} {
		haveLaunchedIn(t, conv, h.f.World.HomeDir, harness.DefaultName, harness.ClaudeSandboxOff)
	}
	_, err := db.CreateSpawnProfile(&db.SpawnProfile{Name: "p1"})
	require.NoError(t, err)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	id, err := db.InsertAgentCronJob(&db.AgentCronJob{Name: "nudge", TargetKind: db.CronTargetGroup, GroupID: g.ID,
		IntervalSeconds: 600, Body: "check in", Enabled: true, OperatorAuthored: true})
	require.NoError(t, err)
	patch := func(caller string, body map[string]any) *db.AgentCronJob {
		t.Helper()
		rec := h.call(caller, http.MethodPatch, fmt.Sprintf("/v1/cron/%d", id), body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		job, err := db.GetAgentCronJob(id)
		require.NoError(t, err)
		return job
	}
	job := patch(handLead, map[string]any{"interval": "20m", "enabled": false, "body": "check in"})
	assert.True(t, job.OperatorAuthored, "when it runs is no matter of rights")
	job = patch("", map[string]any{"body": "report"})
	assert.True(t, job.OperatorAuthored)
	job = patch(handLead, map[string]any{"action_kind": "spawn", "spawn_profile": "p1", "spawn_instruction_template": "other"})
	assert.False(t, job.OperatorAuthored)
	assert.Equal(t, handLead, job.OwnerConv)
	assert.Equal(t, db.CronActionSpawn, job.ActionKind)

	// A worker that may change it does not start agents with the lead's rights either.
	require.NoError(t, db.GrantAgentPermission(handWorker, agentd.PermGroupsMessagesSchedule, "test"))
	require.NoError(t, db.GrantAgentPermission(handWorker, agentd.PermGroupsMembersSpawn, "test"))
	job = patch(handWorker, map[string]any{"spawn_instruction_template": "mine"})
	assert.Equal(t, handWorker, job.OwnerConv)
}

// What was handed out stays when the sudo ends, and the operator is told before they approve.
func TestHandOut_SudoPopupSaysWhatStays(t *testing.T) {
	h := newHandOut(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(false)
	t.Cleanup(restore)
	says := func(slug string) bool {
		t.Helper()
		*shown = nil
		h.call(handLead, http.MethodPost, "/v1/sudo", map[string]any{"slugs": []string{slug}, "duration": "5m"})
		require.Len(t, *shown, 1)
		return strings.Contains((*shown)[0].Body, "stays after it ends")
	}
	assert.False(t, says(agentd.PermHumanNotify))
	assert.True(t, says(agentd.PermGroupsOwnersManage))
	h.leadHas(agentd.PermPermissionsGrant)
	assert.True(t, says(agentd.PermHumanNotify), "an agent that may grant can hand on whatever it gets")
}

// A sudo grant for a number of uses is for those: handing it on would make it one for good.
func TestHandOut_SudoForAUseIsNotHandedOn(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant)
	now := time.Now()
	sudo := func(uses int64) {
		_, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: handLead, Slug: agentd.PermHumanNotify,
			GrantedAt: now, ExpiresAt: now.Add(time.Hour), GrantedBy: "test", UsesLimit: uses, UsesLeft: uses})
		require.NoError(t, err)
	}
	grant := func() int {
		return h.call(handLead, http.MethodPost, "/v1/permissions/grant",
			map[string]any{"target": handWorker, "slug": agentd.PermHumanNotify}).Code
	}
	sudo(1)
	assert.Equal(t, http.StatusForbidden, grant())
	sudo(0)
	assert.Equal(t, http.StatusOK, grant(), "one without a number is held while it lasts")
}

// An owner makes others owners of their group, whatever number of channels they have
// themselves, but not when they are denied something that owners have.
func TestHandOut_CoOwners(t *testing.T) {
	h := newHandOut(t, agentd.PermGroupsOwnersManage)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, handLead, "test"))
	require.NoError(t, db.GrantAgentPermissionWithScope(handLead, agentd.PermChatChannelsCreate, `{"group":["alpha"],"max":["10"]}`, "test"))
	own := func() int {
		return h.call(handLead, http.MethodPost, "/v1/groups/alpha/owners", map[string]any{"conv": handWorker}).Code
	}
	assert.Equal(t, http.StatusOK, own())
	require.NoError(t, db.SetAgentPermissionOverride(handLead, agentd.PermGroupsMembersSpawn, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, own())
}

// Owner scopes that name another group give nothing now, and all when the group gets that name.
func TestHandOut_OwnerScopesOfAnotherGroupsName(t *testing.T) {
	h := newHandOut(t, agentd.PermGroupsOwnersManage)
	for _, slug := range agentd.OwnerImpliedSlugs() {
		if slug != agentd.PermGroupsMembersSpawn {
			h.leadHas(slug)
		}
	}
	rec := h.call("", http.MethodPatch, "/v1/groups/rich",
		map[string]any{"owner_scopes": map[string]any{agentd.PermGroupsMembersSpawn: map[string]any{"group": []string{"other"}}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	own := func() *httptest.ResponseRecorder {
		return h.call(handLead, http.MethodPost, "/v1/groups/rich/owners", map[string]any{"conv": handLead})
	}
	rec = own()
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), agentd.PermGroupsMembersSpawn)
	h.leadHas(agentd.PermGroupsMembersSpawn)
	rec = own()
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The operator is shown what a group's members and owners would get, and approves that.
func TestHandOut_GroupSettingsApproved(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke, agentd.PermGroupsSettingsMemberPermissions)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch, "/v1/groups/rich",
		map[string]any{"permissions": []string{agentd.PermHumanNotify}}), handLead)
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	rec := testharness.Serve(h.f.Mux, req)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, agentd.PermHumanNotify)
	assert.Contains(t, (*shown)[0].Body, "rich")
}

// The popup says what is given and to whom.
func TestHandOut_PopupNamesTheGrant(t *testing.T) {
	h := newHandOut(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/permissions/grant",
		map[string]any{"target": "default", "slug": agentd.PermHumanNotify}), handLead)
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	rec := testharness.Serve(h.f.Mux, req)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, agentd.PermHumanNotify)
	assert.Contains(t, (*shown)[0].Body, "every agent, by the default list")
}

// Taking away an owner scope that names another group gives the owners what it kept from them.
func TestHandOut_ClearingAnOwnerScopeOfAnotherName(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke, agentd.PermGroupsSettingsOwnerScopes)
	scoped := func(group string) map[string]any {
		return map[string]any{"owner_scopes": map[string]any{agentd.PermGroupsMembersSpawn: map[string]any{"group": []string{group}}}}
	}
	patch := func(caller string, body map[string]any) int {
		return h.call(caller, http.MethodPatch, "/v1/groups/rich", body).Code
	}
	require.Equal(t, http.StatusOK, patch("", scoped("other")))
	assert.Equal(t, http.StatusOK, patch(handLead, scoped("other")), "as it is")
	assert.Equal(t, http.StatusForbidden, patch(handLead, map[string]any{"owner_scopes": map[string]any{}}))
	assert.Equal(t, http.StatusForbidden, patch(handLead, scoped("rich")))
}

// Every wave of an agent's deploy gives what was judged at the deploy: neither a profile that
// was off then, nor what a profile got since.
func TestHandOut_LaterWavesOfADeploy(t *testing.T) {
	h := newHandOut(t)
	spawned := h.f.AsHuman().SpawnWith("alpha", map[string]any{"name": "deployer"})
	require.Equal(t, http.StatusOK, spawned.Code)
	deployer := spawned.ConvID
	require.NoError(t, db.GrantAgentPermission(deployer, agentd.PermTemplatesUse, "test"))
	for name, slug := range map[string]string{"off": agentd.PermHumanNotify, "wider": ""} {
		body := map[string]any{"name": name, "harness": "claude"}
		if slug != "" {
			body["permission_overrides"] = map[string]any{slug: "grant"}
		}
		require.Equal(t, http.StatusCreated, createProfile(t, h.f, body).Code)
	}
	off, err := db.ResolveSpawnProfile("off")
	require.NoError(t, err)
	off.Disabled, off.DisabledReason = true, "for now"
	require.NoError(t, db.UpdateSpawnProfile(off))
	require.Equal(t, http.StatusCreated, humanReq(t, h.f, http.MethodPost, "/v1/templates", map[string]any{"name": "staged",
		"agents": []any{
			map[string]any{"name": "lead", "role": "lead"},
			map[string]any{"name": "late", "role": "late", "wave": 1, "spawn_profile": "off"},
			map[string]any{"name": "dev", "role": "dev", "wave": 1, "spawn_profile": "wider"},
		}}).Code)

	deploy := map[string]any{"group_name": "made", "mission": "m", "cwd": t.TempDir()}
	rec := agentReqProof(t, h.f, deployer, http.MethodPost, "/v1/templates/staged/deploy", deploy)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var res struct {
		Failed        int `json:"failed"`
		PendingAgents int `json:"pending_agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
	assert.Equal(t, 1, res.Failed, "the deploy says that the one with the profile that is off will not come: %s", rec.Body)
	assert.Equal(t, 1, res.PendingAgents)
	agentd.WaitForBackgroundForTest()

	off.Disabled = false
	require.NoError(t, db.UpdateSpawnProfile(off))
	wider, err := db.ResolveSpawnProfile("wider")
	require.NoError(t, err)
	wider.PermissionOverrides = map[string]db.PermissionOverride{agentd.PermHumanNotify: {Effect: db.PermEffectGrant}}
	require.NoError(t, db.UpdateSpawnProfile(wider))

	lead := memberByRole(t, "made", "lead")
	require.NotEmpty(t, lead, rec.Body.String())
	settleWaveMember(t, h.f, lead)
	agentd.WaitForBackgroundForTest()
	assert.Empty(t, memberByRole(t, "made", "late"), "its rights were not judged at the deploy")
	dev := memberByRole(t, "made", "dev")
	require.NotEmpty(t, dev)
	assert.NotContains(t, handOutSlugsOf(t, dev), agentd.PermHumanNotify)
}

// A name alone in a group's grants keeps the limit that is there, and is judged with it: an
// agent that leaves it as it is needs nothing for it.
func TestHandOut_GroupGrantThatStaysAsItIs(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke, agentd.PermGroupsSettingsMemberPermissions, agentd.PermHumanNotify)
	g, err := db.GetAgentGroupByName("rich")
	require.NoError(t, err)
	limited := `{"group":["alpha"]}`
	require.NoError(t, db.ReplaceAgentGroupPermissionGrants(g.ID, []db.PermissionGrant{
		{Slug: agentd.PermGroupsMembersSpawn, Scope: limited, ScopeSpecified: true}}, "test"))
	rec := h.call(handLead, http.MethodPatch, "/v1/groups/rich",
		map[string]any{"permissions": []string{agentd.PermGroupsMembersSpawn, agentd.PermHumanNotify}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rows, err := db.ListAgentGroupPermissionRows(g.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		if row.Slug == agentd.PermGroupsMembersSpawn {
			assert.JSONEq(t, limited, row.ScopeJSON)
		}
	}
}

// A group can change while the operator looks at what a deploy into it gives.
func TestHandOut_GroupArchivedWhileAsking(t *testing.T) {
	h := newHandOut(t)
	spawned := h.f.AsHuman().SpawnWith("alpha", map[string]any{"name": "deployer"})
	require.Equal(t, http.StatusOK, spawned.Code)
	for _, slug := range []string{agentd.PermTemplatesUse, agentd.PermAgentSpawn, agentd.PermGroupsMembersSpawn} {
		require.NoError(t, db.GrantAgentPermission(spawned.ConvID, slug, "test"))
	}
	require.Equal(t, http.StatusCreated, humanReq(t, h.f, http.MethodPost, "/v1/templates", map[string]any{"name": "more",
		"agents": []any{map[string]any{"name": "dev", "role": "dev", "permissions": []string{agentd.PermHumanNotify}}}}).Code)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	asked := 0
	t.Cleanup(agentd.StubApprovalWithSideEffectForTest(true, func() {
		asked++
		require.NoError(t, db.ArchiveAgentGroup("rich"))
	}))
	body := map[string]any{"group_name": "rich", "task": "t", "cwd": t.TempDir()}
	send := func() *httptest.ResponseRecorder {
		req := testharness.JSONRequest(t, http.MethodPost, "/v1/templates/more/reinforce", body)
		req.Header.Set("X-Tclaude-Ask-Human", "5s")
		return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, spawned.ConvID))
	}
	rec := send()
	if proof := proofAsked.FindStringSubmatch(rec.Body.String()); proof != nil {
		require.NoError(t, os.WriteFile(filepath.Join(proof[1], ".tclaude-write-proof-"+proof[2]), nil, 0o600))
		body["write_proof_token"] = proof[2]
		rec = send()
	}
	assert.Equal(t, 1, asked, rec.Body.String())
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Zero(t, memberCount(t, "rich"))
}
