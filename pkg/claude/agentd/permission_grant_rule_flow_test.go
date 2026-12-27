package agentd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

const (
	ruleSlug  = agentd.PermGroupsMembersSpawn
	ruleAlpha = `{"group":["alpha"]}`
)

func ownRowOf(t *testing.T, conv, slug string) db.PermissionOverride {
	t.Helper()
	rows, err := db.ListAgentPermissionOverrideRowsForConv(conv)
	require.NoError(t, err)
	for _, row := range rows {
		if row.Slug == slug {
			return row.Override()
		}
	}
	return db.PermissionOverride{}
}

func scopedGrant(rule db.GrantRule) db.PermissionOverride {
	return db.PermissionOverride{Effect: db.PermEffectGrant, Scope: ruleAlpha, Rule: rule}
}

// groupGives sets what the group grants its members.
func groupGives(t *testing.T, name string, grants ...db.PermissionGrant) {
	t.Helper()
	g, err := db.GetAgentGroupByName(name)
	require.NoError(t, err)
	for i := range grants {
		grants[i].ScopeSpecified = true
	}
	require.NoError(t, db.ReplaceAgentGroupPermissionGrants(g.ID, grants, "test"))
}

func groupRowOf(t *testing.T, name, slug string) db.AgentGroupPermission {
	t.Helper()
	g, err := db.GetAgentGroupByName(name)
	require.NoError(t, err)
	rows, err := db.ListAgentGroupPermissionRows(g.ID)
	require.NoError(t, err)
	for _, row := range rows {
		if row.Slug == slug {
			return row
		}
	}
	return db.AgentGroupPermission{}
}

// The operator's grant adds or holds back as they say, and the answer and the listing tell
// which.
func TestGrantRule_GrantSaysWhatItDoes(t *testing.T) {
	h := newHandOut(t)
	groupGives(t, "alpha", db.PermissionGrant{Slug: ruleSlug})
	grant := func(rule string) (out struct{ Rule, Effect string }, notes string) {
		t.Helper()
		body := map[string]any{"target": handWorker, "slug": ruleSlug, "scope": map[string]any{"group": []string{"rich"}}}
		if rule != "" {
			body["rule"] = rule
		}
		rec := h.call("", http.MethodPost, "/v1/permissions/grant", body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out, rec.Body.String()
	}
	listed := func() string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		require.Zero(t, agent.RunPermissionsLs(handWorker, false, &stdout, &stderr), stderr.String())
		return stdout.String()
	}
	bridgeAgentClientToMuxAsAgent(t, h.f.Mux, handWorker)

	out, notes := grant("")
	assert.Empty(t, out.Rule, "who does not say holds back")
	assert.Contains(t, notes, "instead of what group alpha gives")
	assert.Contains(t, listed(), "held back: group alpha")

	out, notes = grant("adds")
	assert.Equal(t, "adds", out.Rule)
	assert.Contains(t, notes, "It adds to what group alpha gives. Use --instead")
	assert.Contains(t, listed(), "      group alpha\n")
	assert.NotContains(t, listed(), "held back")

	out, _ = grant("")
	assert.Equal(t, "adds", out.Rule, "a grant that is there keeps its rule")
	out, _ = grant("instead")
	assert.Equal(t, "instead", out.Rule)

	for _, body := range []map[string]any{
		{"target": handWorker, "slug": ruleSlug, "rule": "adds"},
		{"target": handWorker, "slug": ruleSlug, "scope": map[string]any{"group": []string{"rich"}}, "rule": "whatever"},
	} {
		rec := h.call("", http.MethodPost, "/v1/permissions/grant", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}
}

// An agent that takes away what holds somebody back gives them what was held back: it needs
// that itself.
func TestGrantRule_LettingThroughIsGiving(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke)
	groupGives(t, "rich", db.PermissionGrant{Slug: ruleSlug})
	h.f.HaveMember("rich", handWorker)
	hold := func(row db.PermissionOverride) {
		t.Helper()
		require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, row, "test"))
	}
	require.NoError(t, db.SetAgentPermission(handLead, ruleSlug, scopedGrant(db.GrantAdds), "test"))
	adds := func() (int, string) {
		rec := h.call(handLead, http.MethodPost, "/v1/permissions/grant", map[string]any{
			"target": handWorker, "slug": ruleSlug, "scope": map[string]any{"group": []string{"alpha"}}, "rule": "adds"})
		return rec.Code, rec.Body.String()
	}
	revoke := func() (int, string) {
		rec := h.call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handWorker, "slug": ruleSlug})
		return rec.Code, rec.Body.String()
	}
	for name, row := range map[string]db.PermissionOverride{"from before": scopedGrant(""), "by choice": scopedGrant(db.GrantInstead)} {
		hold(row)
		for what, call := range map[string]func() (int, string){"adds": adds, "revoke": revoke} {
			code, body := call()
			assert.Equal(t, http.StatusForbidden, code, "%s, %s: %s", name, what, body)
			assert.Contains(t, body, "lets through what a grant holds back")
			assert.Equal(t, row, ownRowOf(t, handWorker, ruleSlug))
		}
	}
	// A grant that adds, in place of a deny, lets the group's through as well.
	hold(db.Deny())
	code, body := adds()
	assert.Equal(t, http.StatusForbidden, code, body)

	// One that holds nothing back is taken away as before.
	hold(scopedGrant(db.GrantAdds))
	code, body = revoke()
	assert.Equal(t, http.StatusOK, code, body)

	// Who has all of it may.
	require.NoError(t, db.SetAgentPermission(handLead, ruleSlug, db.Grant(), "test"))
	hold(scopedGrant(""))
	code, body = adds()
	assert.Equal(t, http.StatusOK, code, body)
	hold(scopedGrant(""))
	code, body = revoke()
	assert.Equal(t, http.StatusOK, code, body)
}

// Nobody frees itself.
func TestGrantRule_NotOnesOwn(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke)
	groupGives(t, "alpha", db.PermissionGrant{Slug: ruleSlug})
	require.NoError(t, db.SetAgentPermission(handLead, ruleSlug, scopedGrant(""), "test"))
	rec := h.call(handLead, http.MethodPost, "/v1/permissions/grant", map[string]any{
		"target": handLead, "slug": ruleSlug, "scope": map[string]any{"group": []string{"alpha"}}, "rule": "adds"})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = h.call(handLead, http.MethodPost, "/v1/permissions/revoke", map[string]any{"target": handLead, "slug": ruleSlug})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, scopedGrant(""), ownRowOf(t, handLead, ruleSlug))
}

// The popup of a grant and of a revoke says what gets through.
func TestGrantRule_PopupSaysWhatItLetsThrough(t *testing.T) {
	h := newHandOut(t)
	groupGives(t, "rich", db.PermissionGrant{Slug: ruleSlug})
	h.f.HaveMember("rich", handWorker)
	require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, scopedGrant(""), "test"))
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/permissions/grant", map[string]any{
		"target": handWorker, "slug": ruleSlug, "scope": map[string]any{"group": []string{"alpha"}}, "rule": "adds"}), handLead)
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	rec := testharness.Serve(h.f.Mux, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, "It adds to what its groups or the default list give")
	assert.Contains(t, (*shown)[0].Body, "what its own entry holds back now")
	assert.Contains(t, (*shown)[0].Body, ruleSlug+", with no limit")
}

// A group's grant that holds back the defaults is let go only by who has what it holds back.
func TestGrantRule_AGroupsGrantHoldsBackTheDefaults(t *testing.T) {
	h := newHandOut(t, agentd.PermPermissionsGrant, agentd.PermPermissionsRevoke, agentd.PermGroupsSettingsMemberPermissions)
	require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{DefaultPermissions: []string{ruleSlug}}}))
	// The lead has it for alpha alone, also by the defaults.
	require.NoError(t, db.SetAgentPermission(handLead, ruleSlug, scopedGrant(db.GrantInstead), "test"))
	patch := func(caller string, grants ...any) (int, string) {
		if grants == nil {
			grants = []any{}
		}
		rec := h.call(caller, http.MethodPatch, "/v1/groups/rich", map[string]any{"permissions": grants})
		return rec.Code, rec.Body.String()
	}
	entry := func(rule string) map[string]any {
		out := map[string]any{"slug": ruleSlug, "scope": map[string]any{"group": []string{"alpha"}}}
		if rule != "" {
			out["rule"] = rule
		}
		return out
	}
	for _, stored := range []db.GrantRule{"", db.GrantInstead} {
		groupGives(t, "rich", db.PermissionGrant{Slug: ruleSlug, Scope: ruleAlpha, Rule: stored})
		for _, next := range [][]any{nil, {entry("adds")}} {
			code, body := patch(handLead, next...)
			assert.Equal(t, http.StatusForbidden, code, body)
			assert.Contains(t, body, "holds back")
		}
		// A save that says nothing of the rule changes none.
		for _, same := range []any{entry(""), ruleSlug} {
			code, body := patch(handLead, same)
			assert.Equal(t, http.StatusOK, code, body)
			assert.Equal(t, stored, groupRowOf(t, "rich", ruleSlug).Rule)
			code, body = patch("", same)
			assert.Equal(t, http.StatusOK, code, body)
			assert.Equal(t, stored, groupRowOf(t, "rich", ruleSlug).Rule)
		}
	}
	code, body := patch("", entry("adds"))
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, db.GrantAdds, groupRowOf(t, "rich", ruleSlug).Rule)
	code, body = patch(handLead)
	assert.Equal(t, http.StatusOK, code, "one that adds goes as before: %s", body)
}

// The editor saves every row it shows. One that nobody touched keeps its rule.
func TestGrantRule_EditorKeepsWhatNobodyTouched(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newHandOut(t)
	mux := agentd.BuildDashboardHandlerForTest()
	save := func(extra map[string]any) (int, string) {
		body := map[string]any{"conv": handWorker, "overrides": map[string]string{ruleSlug: "grant"}}
		for k, v := range extra {
			body[k] = v
		}
		return postScopedPerms(t, mux, body)
	}
	alpha := map[string]any{ruleSlug: map[string]any{"group": []string{"alpha"}}}
	rich := map[string]any{ruleSlug: map[string]any{"group": []string{"rich"}}}
	for _, stored := range []db.GrantRule{"", db.GrantAdds, db.GrantInstead} {
		// "Not there" first, so that the row is new.
		_, err := db.RevokeAgentPermission(handWorker, ruleSlug)
		require.NoError(t, err)
		require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, scopedGrant(stored), "test"))
		for _, body := range []map[string]any{nil, {"scopes": alpha}} {
			code, answer := save(body)
			require.Equal(t, http.StatusOK, code, answer)
			assert.Contains(t, answer, `"changed":0`)
			assert.Equal(t, scopedGrant(stored), ownRowOf(t, handWorker, ruleSlug))
		}
		code, answer := save(map[string]any{"scopes": rich})
		require.Equal(t, http.StatusOK, code, answer)
		assert.Equal(t, stored, ownRowOf(t, handWorker, ruleSlug).Rule, "another scope, the same rule")
		code, answer = save(map[string]any{"scopes": rich, "rules": map[string]string{ruleSlug: "adds"}})
		require.Equal(t, http.StatusOK, code, answer)
		assert.Equal(t, db.GrantAdds, ownRowOf(t, handWorker, ruleSlug).Rule)
	}
	code, answer := save(map[string]any{"rules": map[string]string{ruleSlug: "whatever"}})
	assert.Equal(t, http.StatusBadRequest, code, answer)
}

// The rule goes with the grant into whatever carries it.
func TestGrantRule_GoesWithTheGrant(t *testing.T) {
	for _, rule := range []db.GrantRule{"", db.GrantAdds, db.GrantInstead} {
		t.Run("rule "+string(rule), func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("alpha")
			entry := map[string]any{"slug": ruleSlug, "scope": map[string]any{"group": []string{"alpha"}}}
			override := map[string]any{"effect": "grant", "scope": map[string]any{"group": []string{"alpha"}}}
			if rule != "" {
				entry["rule"], override["rule"] = string(rule), string(rule)
			}
			spawned := func(name string, extra map[string]any) {
				t.Helper()
				body := map[string]any{"name": name}
				for k, v := range extra {
					body[k] = v
				}
				rec := humanReq(t, f, http.MethodPost, "/v1/groups/alpha/spawn", body)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var res struct {
					ConvID string `json:"conv_id"`
				}
				testharness.DecodeJSON(t, rec, &res)
				assert.Equal(t, scopedGrant(rule), ownRowOf(t, res.ConvID, ruleSlug), name)
			}
			spawned("by-request", map[string]any{"permission_overrides": map[string]any{ruleSlug: override}})

			require.Equal(t, http.StatusCreated, createRole(t, f, map[string]any{"name": "spawner", "permissions": []any{entry}}).Code)
			spawned("by-role", map[string]any{"role_refs": []string{"spawner"}})

			require.Equal(t, http.StatusCreated, createProfile(t, f, map[string]any{
				"name": "kit", "permission_overrides": map[string]any{ruleSlug: override}}).Code)
			spawned("by-profile", map[string]any{"profile": "kit"})

			require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
				"name": "team", "agents": []map[string]any{{"name": "w", "permissions": []any{entry}}}}).Code)
			rec := humanReq(t, f, http.MethodPost, "/v1/templates/team/instantiate", map[string]any{"group_name": "team-one"})
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			var res instantiateResult
			testharness.DecodeJSON(t, rec, &res)
			require.Equal(t, 1, res.Spawned, "%+v", res.Agents)
			agentd.WaitForBackgroundForTest()
			assert.Equal(t, scopedGrant(rule), ownRowOf(t, res.Agents[0].ConvID, ruleSlug), "by a template")
		})
	}
}

// Re-applying a profile that lets its grant add, or has it no more, is judged as revoking is.
func TestGrantRule_ReapplyLetsThrough(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	groupGives(t, "alpha", db.PermissionGrant{Slug: agentd.PermGroupsMembersSpawn})
	held := map[string]any{"effect": "grant", "scope": map[string]any{"group": []string{"alpha"}}}
	adds := map[string]any{"effect": "grant", "scope": map[string]any{"group": []string{"alpha"}}, "rule": "adds"}
	const caller = "regr-1111-2222-3333-5555"
	f.HaveGroup("others")
	f.HaveMember("others", caller)
	for _, slug := range []string{agentd.PermProfilesManage, agentd.PermAgentMorph, agentd.PermPermissionsGrant} {
		require.NoError(t, db.GrantAgentPermission(caller, slug, "test"))
	}
	require.NoError(t, db.SetAgentPermission(caller, ruleSlug, scopedGrant(db.GrantInstead), "test"))
	for name, next := range map[string]map[string]any{"adding": {ruleSlug: adds}, "gone": {}} {
		profile := "worker-" + name
		require.Equal(t, http.StatusCreated, createProfile(t, f, profileBody(profile, map[string]any{
			"permission_overrides": map[string]any{ruleSlug: held}})).Code)
		a := spawnStopped(t, f, "alpha", map[string]any{"name": name, "profile": profile})
		require.Equal(t, scopedGrant(""), ownRowOf(t, a.ConvID, ruleSlug))
		patchProfile(t, f, profile, map[string]any{"permission_overrides": next})
		reapply := func(by string) (int, string) {
			path, body := "/v1/spawn-profiles/"+profile+"/reapply", map[string]any{"agent_id": a.AgentID}
			if by == "" {
				rec := humanReq(t, f, http.MethodPost, path, body)
				return rec.Code, rec.Body.String()
			}
			rec := agentReq(t, f, by, http.MethodPost, path, body)
			return rec.Code, rec.Body.String()
		}
		code, raw := reapply(caller)
		assert.Equal(t, http.StatusForbidden, code, "%s: %s", name, raw)
		assert.Contains(t, raw, "holds back")
		assert.Equal(t, scopedGrant(""), ownRowOf(t, a.ConvID, ruleSlug))
		code, raw = reapply("")
		assert.Equal(t, http.StatusOK, code, "the operator, %s: %s", name, raw)
		assert.NotEqual(t, scopedGrant(""), ownRowOf(t, a.ConvID, ruleSlug))
	}
}
