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

// richGives has the operator give the members of the group rich a permission.
func (h *chatFlow) richGives(slug string) *db.AgentGroup {
	h.t.Helper()
	g, err := db.GetAgentGroupByName("rich")
	require.NoError(h.t, err)
	require.NoError(h.t, db.ReplaceAgentGroupPermissionGrants(g.ID, []db.PermissionGrant{{Slug: slug}}, "test"))
	return g
}

// askHuman is call with --ask-human.
func (h *chatFlow) askHuman(conv, method, path string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	req := testharness.JSONRequest(h.t, method, path, body)
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, conv))
}

func (h *chatFlow) in(group, conv string) bool {
	h.t.Helper()
	g, err := db.GetAgentGroupByName(group)
	require.NoError(h.t, err)
	m, err := db.FindMemberInGroup(g.ID, conv)
	require.NoError(h.t, err)
	return m != nil
}

// Whoever may add members decides who is one. Only itself an agent does not put into a group
// that gives more than it has.
func TestHandOut_JoiningAGroup(t *testing.T) {
	for _, tc := range []struct{ name, path string }{
		{"added", "/v1/groups/rich/members"},
		{"moved", "/v1/groups/alpha/members/" + handLead + "/move"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOut(t, agentd.PermGroupsMembersAdd, agentd.PermGroupsMembersRemove)
			h.richGives(agentd.PermHumanNotify)
			t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
			body := map[string]any{"conv": handLead}
			if tc.name == "moved" {
				body = map[string]any{"to": "rich"}
			}
			rec := h.call(handLead, http.MethodPost, tc.path, body)
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), agentd.PermHumanNotify)
			assert.Contains(t, rec.Body.String(), "X-Tclaude-Ask-Human")
			assert.False(t, h.in("rich", handLead))

			// Another agent it adds as before.
			rec = h.call(handLead, http.MethodPost, "/v1/groups/rich/members", map[string]any{"conv": handWorker})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			shown, restore := agentd.StubCapturingApprovalForTest(true)
			t.Cleanup(restore)
			rec = h.askHuman(handLead, http.MethodPost, tc.path, body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Len(t, *shown, 1)
			assert.Contains(t, (*shown)[0].Body, "- "+agentd.PermHumanNotify)
			assert.True(t, h.in("rich", handLead))
			assert.Equal(t, tc.name != "moved", h.in("alpha", handLead))
		})
	}
	t.Run("with what the group gives", func(t *testing.T) {
		h := newHandOut(t, agentd.PermGroupsMembersAdd, agentd.PermHumanNotify)
		h.richGives(agentd.PermHumanNotify)
		rec := h.call(handLead, http.MethodPost, "/v1/groups/rich/members", map[string]any{"conv": handLead})
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
	t.Run("one popup for both", func(t *testing.T) {
		h := newHandOut(t)
		h.richGives(agentd.PermHumanNotify)
		t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
		shown, restore := agentd.StubCapturingApprovalForTest(true)
		t.Cleanup(restore)
		rec := h.askHuman(handLead, http.MethodPost, "/v1/groups/rich/members", map[string]any{"conv": handLead})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, *shown, 1)
		assert.Contains(t, (*shown)[0].Body, "- "+agentd.PermHumanNotify)
	})
	t.Run("a group that gives more meanwhile", func(t *testing.T) {
		h := newHandOut(t, agentd.PermGroupsMembersAdd)
		h.richGives(agentd.PermHumanNotify)
		t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
		t.Cleanup(agentd.StubApprovalFuncForTest(func(string) bool {
			h.richGives(agentd.PermGroupsCreate)
			return true
		}))
		rec := h.askHuman(handLead, http.MethodPost, "/v1/groups/rich/members", map[string]any{"conv": handLead})
		assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		assert.False(t, h.in("rich", handLead))
	})
}

// A clone of another agent has that agent's rights: they are the cloner's to give, or not.
func TestHandOut_CloneOfAnotherAgent(t *testing.T) {
	h := newHandOut(t)
	lead := h.f.AsHuman().SpawnWith("alpha", map[string]any{"name": "cloner"})
	source := h.f.AsHuman().SpawnWith("alpha", map[string]any{"name": "source"})
	require.Equal(t, http.StatusOK, lead.Code)
	require.Equal(t, http.StatusOK, source.Code)
	require.NoError(t, db.GrantAgentPermission(lead.ConvID, agentd.PermAgentClone, "test"))
	require.NoError(t, db.GrantAgentPermission(source.ConvID, agentd.PermHumanNotify, "test"))
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))

	path, body := "/v1/agent/"+source.ConvID+"/clone", map[string]any{"no_copy_conv": true}
	rec := h.call(lead.ConvID, http.MethodPost, path, body)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), agentd.PermHumanNotify)

	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	rec = h.askHuman(lead.ConvID, http.MethodPost, path, body)
	require.Equal(t, http.StatusOK, rec.Code, "a refused clone uses up no slot: %s", rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, "A clone of agent ")
	assert.Contains(t, (*shown)[0].Body, "- member of alpha, with what members have there")
	assert.Contains(t, (*shown)[0].Body, "- "+agentd.PermHumanNotify)
	var out struct {
		NewConv string `json:"new_conv"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Contains(t, handOutSlugsOf(t, out.NewConv), agentd.PermHumanNotify)
}

// A cloned group gives its members and owners what the source does.
func TestHandOut_CloneOfAGroup(t *testing.T) {
	h := newHandOut(t, agentd.PermGroupsClone)
	rich := h.richGives(agentd.PermHumanNotify)
	settings := map[string]any{"new_name": "copy", "no_clone_members": true, "copy_owners": false}
	rec := h.call(handLead, http.MethodPost, "/v1/groups/rich/clone", settings)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), agentd.PermHumanNotify)
	made, err := db.GetAgentGroupByName("copy")
	require.NoError(t, err)
	assert.Nil(t, made)

	h.leadHas(agentd.PermHumanNotify)
	rec = h.call(handLead, http.MethodPost, "/v1/groups/rich/clone", settings)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// An owner copies the group with its owners, but not what an owner has and it is denied.
	require.NoError(t, db.AddAgentGroupOwner(rich.ID, handLead, "test"))
	clone := func(conv, name string, ask bool) *httptest.ResponseRecorder {
		body := map[string]any{"new_name": name, "no_clone_members": true}
		if ask {
			return h.askHuman(conv, http.MethodPost, "/v1/groups/rich/clone", body)
		}
		return h.call(conv, http.MethodPost, "/v1/groups/rich/clone", body)
	}
	rec = clone(handLead, "by-owner", false)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	copied, err := db.GetAgentGroupByName("by-owner")
	require.NoError(t, err)
	owns, err := db.IsAgentGroupOwner(copied.ID, handLead)
	require.NoError(t, err)
	assert.True(t, owns)
	require.NoError(t, db.SetAgentPermissionOverride(handLead, agentd.PermGroupsMembersRemove, db.PermEffectDeny, "test"))
	rec = clone(handLead, "by-denied-owner", false)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), agentd.PermGroupsMembersRemove)

	// Who is not an owner needs what appointing owners takes, or asks.
	h.f.HaveMember("rich", handWorker)
	for _, slug := range []string{agentd.PermGroupsClone, agentd.PermHumanNotify} {
		require.NoError(t, db.GrantAgentPermission(handWorker, slug, "test"))
	}
	rec = clone(handWorker, "by-member", false)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), agentd.PermGroupsOwnersManage)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	rec = clone(handWorker, "by-member", true)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, "Owner of it: agent ")
	require.NoError(t, db.GrantAgentPermission(handWorker, agentd.PermGroupsCreate, "test"))
	rec = clone(handWorker, "by-creator", false)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The owner in a template owns the group that the deploy makes: for an agent that may make
// groups, or that has what an owner has. The operator deploys what they like.
func TestHandOut_OwnerInADeploy(t *testing.T) {
	h := newHandOut(t)
	spawned := h.f.AsHuman().SpawnWith("alpha", map[string]any{"name": "deployer"})
	require.Equal(t, http.StatusOK, spawned.Code)
	require.NoError(t, db.GrantAgentPermission(spawned.ConvID, agentd.PermTemplatesUse, "test"))
	require.Equal(t, http.StatusCreated, humanReq(t, h.f, http.MethodPost, "/v1/templates", map[string]any{"name": "crew",
		"agents": []any{map[string]any{"name": "lead", "role": "lead", "is_owner": true}}}).Code)
	deploy := func(group string) map[string]any {
		return map[string]any{"group_name": group, "mission": "m", "cwd": t.TempDir()}
	}
	rec := agentReqProof(t, h.f, spawned.ConvID, http.MethodPost, "/v1/templates/crew/deploy", deploy("made"))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), agentd.PermGroupsOwnersManage)
	made, err := db.GetAgentGroupByName("made")
	require.NoError(t, err)
	assert.Nil(t, made)

	require.NoError(t, db.GrantAgentPermission(spawned.ConvID, agentd.PermGroupsCreate, "test"))
	rec = agentReqProof(t, h.f, spawned.ConvID, http.MethodPost, "/v1/templates/crew/deploy", deploy("made"))
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusCreated, humanReq(t, h.f, http.MethodPost, "/v1/templates/crew/deploy", deploy("made2")).Code)
}

// A template says what a deploy gives each agent, by its role and profile too.
func TestTemplate_SaysWhatADeployGives(t *testing.T) {
	h := newHandOut(t)
	require.Equal(t, http.StatusCreated, humanReq(t, h.f, http.MethodPost, "/v1/roles",
		map[string]any{"name": "spawner", "permissions": []string{"agent.spawn"}}).Code)
	require.Equal(t, http.StatusCreated, createProfile(t, h.f, map[string]any{"name": "wide", "role_refs": []string{"spawner"},
		"permission_overrides": map[string]any{agentd.PermHumanNotify: "grant", agentd.PermChatPost: "deny"}}).Code)
	require.Equal(t, http.StatusCreated, humanReq(t, h.f, http.MethodPost, "/v1/templates", map[string]any{"name": "crew",
		"agents": []any{
			map[string]any{"name": "lead", "spawn_profile": "wide", "permissions": []any{agentd.PermChatPost}},
			map[string]any{"name": "dev"},
		}}).Code)
	rec := humanReq(t, h.f, http.MethodGet, "/v1/templates/crew", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var out struct {
		Agents []struct {
			Gives map[string]string `json:"effective_permission_overrides"`
		} `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Agents, 2)
	assert.Equal(t, map[string]string{agentd.PermHumanNotify: "grant", "agent.spawn": "grant", agentd.PermChatPost: "grant"}, out.Agents[0].Gives)
	assert.Empty(t, out.Agents[1].Gives)
}
