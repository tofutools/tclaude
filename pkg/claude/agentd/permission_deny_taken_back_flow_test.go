package agentd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func byDefault(t *testing.T, slugs ...string) {
	t.Helper()
	require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{DefaultPermissions: append([]string{}, slugs...)}}))
}

// An agent that takes back somebody's deny, or puts a grant in its place, gives what counts then:
// it needs that itself.
func TestDenyTakenBack_IsGiving(t *testing.T) {
	const owned = agentd.PermGroupsMembersRename
	owns := func(t *testing.T, h *chatFlow, conv string) {
		g, err := db.GetAgentGroupByName("rich")
		require.NoError(t, err)
		require.NoError(t, db.AddAgentGroupOwner(g.ID, conv, "test"))
	}
	for _, tc := range []struct {
		name, slug string
		gives      func(t *testing.T, h *chatFlow)
		has        func(t *testing.T, h *chatFlow) // what the lead needs
	}{
		{"by a group", ruleSlug, func(t *testing.T, h *chatFlow) {
			groupGives(t, "rich", db.PermissionGrant{Slug: ruleSlug})
			h.F.HaveMember("rich", handWorker)
		}, nil},
		{"by the defaults", ruleSlug, func(t *testing.T, h *chatFlow) {
			byDefault(t, ruleSlug)
			require.NoError(t, db.SetAgentPermission(handLead, ruleSlug, scopedGrant(db.GrantInstead), "test"))
		}, nil},
		{"by owning a group", owned, func(t *testing.T, h *chatFlow) { owns(t, h, handWorker) },
			func(t *testing.T, h *chatFlow) { owns(t, h, handLead) }},
		{"by being in a group", agentd.PermChatPost, func(t *testing.T, h *chatFlow) { h.F.HaveMember("rich", handWorker) },
			func(t *testing.T, h *chatFlow) { h.F.HaveMember("rich", handLead) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke)
			tc.gives(t, h)
			require.NoError(t, db.SetAgentPermission(handWorker, tc.slug, db.Deny(), "test"))
			revoke := func() (int, string) {
				rec := h.Call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": tc.slug})
				return rec.Code, rec.Body.String()
			}
			grant := func() (int, string) {
				rec := h.Call(handLead, http.MethodPost, "/v1/permissions/grant", map[string]any{
					"target": handWorker, "slug": tc.slug, "scope": map[string]any{"group": []string{"alpha"}}, "rule": "adds"})
				return rec.Code, rec.Body.String()
			}
			for _, call := range []func() (int, string){revoke, grant} {
				code, body := call()
				assert.Equal(t, http.StatusForbidden, code, body)
				assert.Equal(t, db.Deny(), ownRowOf(t, handWorker, tc.slug))
			}
			if tc.has == nil {
				require.NoError(t, db.SetAgentPermission(handLead, tc.slug, db.Grant(), "test"))
			} else {
				tc.has(t, h)
			}
			code, body := revoke()
			assert.Equal(t, http.StatusOK, code, body)
		})
	}
}

// Where nothing comes to count, anybody with permissions.revoke may take a deny back, and what an
// agent has by being in the same group it may let through for a colleague, unless it is denied it.
func TestDenyTakenBack_WithoutMoreThanOneHas(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsRevoke)
	revoke := func(slug string) (int, string) {
		require.NoError(t, db.SetAgentPermission(handWorker, slug, db.Deny(), "test"))
		rec := h.Call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": slug})
		return rec.Code, rec.Body.String()
	}
	code, body := revoke(ruleSlug)
	assert.Equal(t, http.StatusOK, code, body)
	code, body = revoke(agentd.PermChatPost)
	assert.Equal(t, http.StatusOK, code, body)
	require.NoError(t, db.SetAgentPermission(handLead, agentd.PermChatPost, db.Deny(), "test"))
	code, body = revoke(agentd.PermChatPost)
	assert.Equal(t, http.StatusForbidden, code, body)
}

// Being in a group says nothing for somebody outside it, whom another group lets in.
func TestDenyTakenBack_ForSomebodyOutsideTheGroup(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsRevoke)
	h.F.HaveGroup("own")
	h.F.HaveMember("own", handLead)
	groupGives(t, "rich", db.PermissionGrant{Slug: agentd.PermChatPost, Scope: `{"group":["own"]}`, Rule: db.GrantAdds})
	h.F.HaveMember("rich", handWorker)
	h.F.HaveMember("rich", handLead)
	require.NoError(t, db.SetAgentPermission(handLead, agentd.PermChatPost, db.PermissionOverride{Effect: db.PermEffectGrant, Scope: ruleAlpha, Rule: db.GrantInstead}, "test"))
	require.NoError(t, db.SetAgentPermission(handWorker, agentd.PermChatPost, db.Deny(), "test"))
	rec := h.Call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": agentd.PermChatPost})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

// A number holds against membership: who is held to one itself does not lift it for another.
func TestDenyTakenBack_ANumberOverMembership(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsRevoke)
	const slug = agentd.PermChatChannelsCreate
	number := func(n string) db.PermissionOverride {
		return db.PermissionOverride{Effect: db.PermEffectGrant, Scope: `{"group":["alpha"],"max":["` + n + `"]}`, Rule: db.GrantInstead}
	}
	revoke := func(own db.PermissionOverride) (int, string) {
		require.NoError(t, db.SetAgentPermission(handWorker, slug, own, "test"))
		rec := h.Call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": slug})
		return rec.Code, rec.Body.String()
	}
	require.NoError(t, db.SetAgentPermission(handLead, slug, number("1"), "test"))
	code, body := revoke(number("1"))
	assert.Equal(t, http.StatusForbidden, code, body)
	code, body = revoke(number("10"))
	assert.Equal(t, http.StatusOK, code, "more than the config's number, which it has without: %s", body)
	_, err := db.RevokeAgentPermission(handLead, slug)
	require.NoError(t, err)
	code, body = revoke(number("1"))
	assert.Equal(t, http.StatusOK, code, "who has the config's number may: %s", body)
}

// What an approved revoke lets through is what the popup said, also for a grant without a scope.
func TestDenyTakenBack_ApprovedForAGrantWithoutAScope(t *testing.T) {
	h := newHandOut(t)
	const slug = agentd.PermChatChannelsCreateUngrouped
	groupGives(t, "alpha", db.PermissionGrant{Slug: slug, Scope: `{"max":["10"]}`, Rule: db.GrantAdds})
	require.NoError(t, db.SetAgentPermission(handWorker, slug, db.Grant(), "test"))
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	t.Cleanup(agentd.StubApprovalWithSideEffectForTest(true, func() {}))
	req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/permissions/revoke",
		map[string]any{"target": handWorker, "slug": slug}), handLead)
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	rec := testharness.Serve(h.F.Mux, req)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A deny and then a revoke give no more than the revoke alone.
func TestDenyTakenBack_AfterTheGrantItReplaced(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke)
	byDefault(t, ruleSlug)
	require.NoError(t, db.SetAgentPermission(handLead, ruleSlug, scopedGrant(db.GrantInstead), "test"))
	require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, scopedGrant(db.GrantInstead), "test"))
	call := func(verb string) (int, string) {
		rec := h.Call(handLead, http.MethodPost, "/v1/permissions/"+verb, map[string]any{"target": handWorker, "slug": ruleSlug})
		return rec.Code, rec.Body.String()
	}
	code, body := call("revoke")
	assert.Equal(t, http.StatusForbidden, code, body)
	code, body = call("deny")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "takes the place of the agent's own grant")
	code, body = call("revoke")
	assert.Equal(t, http.StatusForbidden, code, body)
	assert.Equal(t, db.Deny(), ownRowOf(t, handWorker, ruleSlug))
}

// In a group a route counts that group's grants alone: one that holds the defaults back in
// another group says nothing for this one.
func TestDenyTakenBack_RoutesAreJudgedByGroup(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsRevoke)
	byDefault(t, agentd.PermRoutesConsume)
	held := db.PermissionGrant{Slug: agentd.PermRoutesConsume, Scope: `{"group":["rich"]}`, Rule: db.GrantInstead}
	groupGives(t, "rich", held)
	h.F.HaveMember("rich", handWorker)
	require.NoError(t, db.SetAgentPermission(handLead, held.Slug,
		db.PermissionOverride{Effect: db.PermEffectGrant, Scope: held.Scope, Rule: db.GrantInstead}, "test"))
	require.NoError(t, db.SetAgentPermission(handWorker, held.Slug, db.Deny(), "test"))
	rec := h.Call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": held.Slug})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

// What the operator approves is what they were shown.
func TestDenyTakenBack_ChangedWhileTheOperatorIsAsked(t *testing.T) {
	alpha := map[string]any{"group": []string{"alpha"}}
	held := db.PermissionGrant{Slug: ruleSlug, Scope: ruleAlpha, Rule: db.GrantInstead}
	for _, tc := range []struct {
		name, method, path string
		body               map[string]any
		own                db.PermissionOverride
		meanwhile          func(t *testing.T)
	}{
		{"a default, at a revoke", http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": ruleSlug},
			scopedGrant(db.GrantInstead), func(t *testing.T) { byDefault(t, ruleSlug) }},
		{"a default, at the revoke of a deny", http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": ruleSlug},
			db.Deny(), func(t *testing.T) { byDefault(t, ruleSlug) }},
		{"a default, at a grant", http.MethodPost, "/v1/permissions/grant", map[string]any{"target": handWorker, "slug": ruleSlug, "scope": alpha, "rule": "adds"},
			db.Deny(), func(t *testing.T) { byDefault(t, ruleSlug) }},
		{"the grant, at a grant", http.MethodPost, "/v1/permissions/grant", map[string]any{"target": handWorker, "slug": ruleSlug, "scope": alpha, "rule": "adds"},
			scopedGrant(db.GrantInstead), func(t *testing.T) {
				require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, db.Deny(), "test"))
			}},
		{"a default, at a group's rows", http.MethodPatch, "/v1/groups/rich", map[string]any{"permissions": []any{}},
			db.Deny(), func(t *testing.T) { byDefault(t, ruleSlug) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOut(t)
			byDefault(t)
			groupGives(t, "rich", held)
			require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, tc.own, "test"))
			t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
			asked, questions := 0, 1
			if tc.method == http.MethodPatch {
				questions = 3 // the group's settings, the revoke, and what it gives
			}
			t.Cleanup(agentd.StubApprovalWithSideEffectForTest(true, func() {
				// Each question shows what holds then: only the last one can be out of date.
				if asked++; asked == questions {
					tc.meanwhile(t)
				}
			}))
			req := agentd.AsAgentPeer(testharness.JSONRequest(t, tc.method, tc.path, tc.body), handLead)
			req.Header.Set("X-Tclaude-Ask-Human", "5s")
			rec := testharness.Serve(h.F.Mux, req)
			assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
			assert.Equal(t, questions, asked)
			assert.Equal(t, held.Scope, groupRowOf(t, "rich", ruleSlug).ScopeJSON)
			assert.NotEmpty(t, ownRowOf(t, handWorker, ruleSlug).Effect, "the entry is not taken away")
		})
	}
}

// Settings that cannot be read say nothing of the defaults: nothing is let through then.
func TestDenyTakenBack_UnreadableSettings(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsRevoke)
	require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, db.Deny(), "test"))
	byDefault(t)
	require.NoError(t, os.WriteFile(config.ConfigPath(), []byte("{not json"), 0o600))
	rec := h.Call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": ruleSlug})
	assert.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, db.Deny(), ownRowOf(t, handWorker, ruleSlug))
}

// A retired agent keeps its denies, and the answer to a reinstate names them. Its grants go, those
// that hold it back as well.
func TestDeny_StandsThroughARetirement(t *testing.T) {
	for _, verb := range []string{"reinstate", "promote"} {
		t.Run(verb, func(t *testing.T) {
			h := newHandOut(t, agentd.PermPermissionsRevoke)
			require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, db.Deny(), "test"))
			require.NoError(t, db.SetAgentPermission(handWorker, agentd.PermGroupsMembersRename,
				db.PermissionOverride{Effect: db.PermEffectGrant, Scope: ruleAlpha, Rule: db.GrantInstead}, "test"))
			out, err := db.RetireAgentAuthorizationByConv(handWorker, "human", "test")
			require.NoError(t, err)
			require.True(t, out.Retired)
			assert.Equal(t, int64(1), out.PermsRevoked)

			// An agent doesn't take it back meanwhile.
			taken := h.Call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": ruleSlug})
			assert.Equal(t, http.StatusConflict, taken.Code, taken.Body.String())

			// The listings over all agents leave a retired one out; a look at it shows its denies.
			t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
			mux := agentd.BuildDashboardHandlerForTest()
			snapshot := func() string {
				rec := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
				require.Equal(t, http.StatusOK, rec.Code)
				var body struct {
					Permissions struct{ Overrides map[string]map[string]string }
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				return body.Permissions.Overrides[handWorker][ruleSlug]
			}
			assert.Empty(t, snapshot())
			rec := h.Call("", http.MethodGet, "/v1/permissions", nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), handWorker)
			rec = h.Call("", http.MethodGet, "/v1/permissions?target="+handWorker, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), `"effect":"deny"`)
			bridgeAgentClientToMuxAsAgent(t, h.F.Mux, handLead)
			var stdout, stderr bytes.Buffer
			require.Zero(t, agent.RunPermissionsLs(handWorker, false, &stdout, &stderr), stderr.String())
			assert.Contains(t, stdout.String(), "Denied: "+ruleSlug+"\n")

			rec = h.Call("", http.MethodPost, "/v1/agent/"+handWorker+"/"+verb, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var answer struct{ Denied []string }
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
			assert.Equal(t, []string{ruleSlug}, answer.Denied)
			assert.Equal(t, db.Deny(), ownRowOf(t, handWorker, ruleSlug))
			assert.Empty(t, ownRowOf(t, handWorker, agentd.PermGroupsMembersRename).Effect)
			assert.Equal(t, db.PermEffectDeny, snapshot(), "listed again")
		})
	}
}
