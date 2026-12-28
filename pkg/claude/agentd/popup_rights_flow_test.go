package agentd_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

const popupAsks, popupGets, popupOther = "popr-asks-aaaa-bbbb-000000000001", "popr-gets-aaaa-bbbb-000000000002", "popr-othr-aaaa-bbbb-000000000003"

func newPopupFlow(t *testing.T) *testharness.Flow {
	t.Helper()
	f := newFlow(t)
	f.HaveGroup("alpha")
	for _, conv := range []string{popupAsks, popupGets, popupOther} {
		f.HaveConvWithTitle(conv, conv[5:9])
		f.HaveMember("alpha", conv)
	}
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	return f
}

// askPopup sends body, raw JSON, as popupAsks with --ask-human.
func askPopup(f *testharness.Flow, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	return testharness.Serve(f.Mux, agentd.AsAgentPeer(req, popupAsks))
}

// A popup for a request that gives rights says first which rights, and to whom.
func TestPopup_NamesTheRightsAndTheAgentFirst(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
		says                     []string
	}{
		{"a grant", http.MethodPost, "/v1/permissions/grant", `{"target":"gets","slug":"\u0068uman.notify` + strings.Repeat(" ", 5000) + `"}`,
			[]string{`Permission: "human.notify"`, `Agent: agt_`, `"gets"`}},
		{"a grant for everybody", http.MethodPost, "/v1/permissions/grant", `{"target":"default","slug":"human.notify"}`,
			[]string{`Permission: "human.notify"`, "Agent: every agent, by the default list"}},
		{"a deny", http.MethodPost, "/v1/permissions/deny", `{"target":"gets","slug":"human.notify"}`,
			[]string{`Denies the permission: "human.notify"`, `Agent: agt_`}},
		{"a path in disguise", http.MethodPost, "/%761/permissions/grant", `{"target":"gets","slug":"human.notify"}`,
			[]string{`Permission: "human.notify"`, `Agent: agt_`}},
		{"a limit that reads like another", http.MethodPost, "/v1/permissions/grant", `{"target":"gets","slug":"agent.spawn","scope":{"group":["a","b spawn_profile=c"]}}`,
			[]string{`It is limited to: group "a" or "b spawn_profile=c"`}},
		{"a revoke with nothing there", http.MethodPost, "/v1/permissions/revoke", `{"target":"gets","slug":"human.notify"}`,
			[]string{`Changes nothing`, `Agent: agt_`}},
		{"an owner", http.MethodPost, "/v1/groups/alpha/owners", `{"conv":"gets"}`,
			[]string{`Owner of the group: "alpha"`, `Agent: agt_`}},
		{"a group's grants", http.MethodPatch, "/v1/groups/alpha", `{"permissions":["human.notify"]}`,
			[]string{`For every member of the group "alpha", now and later`, `Permissions: human.notify`}},
		{"a group's grants, a long limit last", http.MethodPatch, "/v1/groups/alpha", `{"permissions":[{"slug":"agent.spawn","scope":{"group":["` + strings.Repeat("a", 500) + `"]}},"human.notify"],"descr":"` + strings.Repeat("x", 70<<10) + `"}`,
			[]string{"Permissions: agent.spawn, human.notify\nInstead of what the default list gives: agent.spawn\nagent.spawn is limited to: group \"aaa"}},
		{"no grants, said with an empty one", http.MethodPatch, "/v1/groups/alpha", `{"permissions":[""]}`,
			[]string{"Permissions: none"}},
		{"what owners have", http.MethodPatch, "/v1/groups/alpha", `{"owner_scopes":{}}`,
			[]string{`For every owner of the group "alpha", now and later: all that owners have, with no limit`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPopupFlow(t)
			shown, restore := agentd.StubCapturingApprovalForTest(false)
			t.Cleanup(restore)
			rec := askPopup(f, tc.method, tc.path, tc.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Len(t, *shown, 1, rec.Body.String())
			first, rest, found := strings.Cut((*shown)[0].Body, "\n\nRequest:\n")
			require.True(t, found)
			assert.Less(t, len(first), 1000)
			for _, says := range tc.says {
				assert.Contains(t, first, says)
			}
			if len(tc.body) > 64<<10 {
				assert.True(t, strings.HasPrefix(rest, "[This request is too long to show"), "it says that it is cut")
			}
		})
	}
}

// A request that could be read as something else than what it does is refused before the
// operator is asked, and says which field. Without a popup it goes through as before.
func TestPopup_RefusesAnUnclearRequest(t *testing.T) {
	for _, tc := range []struct{ name, method, path, body, field string }{
		{"a field twice", http.MethodPost, "/v1/permissions/grant", `{"slug":"human.notify","slug":null,"target":"gets"}`, "slug"},
		{"in another case", http.MethodPost, "/v1/permissions/grant", `{"slug":"human.notify","target":"gets","Target":"othr"}`, "Target"},
		{"deeper", http.MethodPatch, "/v1/groups/alpha", `{"permissions":[{"slug":"human.notify","scope":{"group":["a"],"group":["b"]}}]}`, "group"},
		{"one that the handler does not read", http.MethodPatch, "/v1/groups/alpha", `{"permissions":["human.notify"],"target":"gets"}`, "target"},
		{"behind a number that is none", http.MethodPost, "/v1/permissions/grant", `{"target":"gets","n":1e999,"slug":"human.notify","slug":"human.notify"}`, "slug"},
		{"a limit too long to show", http.MethodPatch, "/v1/groups/alpha", `{"permissions":[{"slug":"agent.spawn","scope":{"group":["` + strings.Repeat("a", 2000) + `"]}}]}`, "too long"},
		{"more after the end", http.MethodPost, "/v1/permissions/grant", `{"slug":"human.notify","target":"gets"}{"target":"othr"}`, "after the end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPopupFlow(t)
			shown, restore := agentd.StubCapturingApprovalForTest(true)
			t.Cleanup(restore)
			rec := askPopup(f, tc.method, tc.path, tc.body)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.field)
			assert.Empty(t, *shown)
		})
	}
	f := newPopupFlow(t)
	require.NoError(t, db.GrantAgentPermission(popupAsks, agentd.PermPermissionsGrant, "test"))
	require.NoError(t, db.GrantAgentPermission(popupAsks, agentd.PermHumanNotify, "test"))
	rec := askPopup(f, http.MethodPost, "/v1/permissions/grant", `{"slug":"human.notify","target":"gets","from_a_newer_version":1}`)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Taking back a deny gives a right, and a grant's limit can go with it: the popup says so, and
// the approval holds for what it said.
func TestPopup_ARevokeSaysWhatItLifts(t *testing.T) {
	f := newPopupFlow(t)
	shown, restore := agentd.StubCapturingApprovalForTest(false)
	t.Cleanup(restore)
	revoke := func() int {
		*shown = nil
		return askPopup(f, http.MethodPost, "/v1/permissions/revoke", `{"target":"gets","slug":"human.notify"}`).Code
	}
	require.NoError(t, db.SetAgentPermissionOverride(popupGets, agentd.PermHumanNotify, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, revoke())
	require.Len(t, *shown, 1)
	assert.True(t, strings.HasPrefix((*shown)[0].Body, `Lifts the deny of the permission: "human.notify"`), (*shown)[0].Body)

	require.NoError(t, db.GrantAgentPermission(popupGets, agentd.PermHumanNotify, "test"))
	assert.Equal(t, http.StatusForbidden, revoke())
	require.Len(t, *shown, 1)
	assert.True(t, strings.HasPrefix((*shown)[0].Body, `Takes away the agent's own grant of the permission: "human.notify"`), (*shown)[0].Body)

	require.NoError(t, db.GrantAgentPermissionWithScope(popupGets, agentd.PermHumanNotify, `{"group":["alpha"]}`, "test"))
	assert.Equal(t, http.StatusForbidden, revoke())
	require.Len(t, *shown, 1)
	assert.True(t, strings.HasPrefix((*shown)[0].Body, `Lifts the limit on the permission: "human.notify"`), (*shown)[0].Body)

	t.Cleanup(agentd.StubApprovalWithSideEffectForTest(true, func() {
		require.NoError(t, db.SetAgentPermissionOverride(popupGets, agentd.PermHumanNotify, db.PermEffectDeny, "test"))
	}))
	assert.Equal(t, http.StatusConflict, revoke(), "it is a deny by then")
}

// A name alone keeps the limit that a group's grant has; an empty limit takes it away.
func TestPopup_AGroupsGrantAndItsLimit(t *testing.T) {
	f := newPopupFlow(t)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.ReplaceAgentGroupPermissionGrants(g.ID, []db.PermissionGrant{{Slug: agentd.PermAgentSpawn, Scope: `{"group":["a"]}`}}, "test"))
	shown, restore := agentd.StubCapturingApprovalForTest(false)
	t.Cleanup(restore)
	for body, says := range map[string]string{
		`{"permissions":["agent.spawn"]}`:                     `agent.spawn is limited to: group "a"`,
		`{"permissions":[{"slug":"agent.spawn","scope":{}}]}`: "Without the limit that is there now: agent.spawn",
	} {
		*shown = nil
		askPopup(f, http.MethodPatch, "/v1/groups/alpha", body)
		require.Len(t, *shown, 1)
		assert.Contains(t, (*shown)[0].Body, says)
	}

	// The limit that was shown is the one that is written, also when the stored one is gone.
	for _, slug := range []string{agentd.PermGroupsSettingsMemberPermissions, agentd.PermPermissionsRevoke} {
		require.NoError(t, db.GrantAgentPermission(popupAsks, slug, "test"))
	}
	asked := 0
	t.Cleanup(agentd.StubApprovalWithSideEffectForTest(true, func() {
		asked++
		_ = db.ReplaceAgentGroupPermissionGrants(g.ID, nil, "test")
	}))
	rec := askPopup(f, http.MethodPatch, "/v1/groups/alpha", `{"permissions":["agent.spawn"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rows, err := db.ListAgentGroupPermissionRows(g.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, asked, "with one popup, the last look at what is stored is the one shown")
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"group":["a"]}`, rows[0].ScopeJSON)
}

// A title can be anything, so it cannot write lines of its own into the popup.
func TestPopup_ATitleStaysOnItsLine(t *testing.T) {
	f := newPopupFlow(t)
	f.HaveConvWithTitle(popupGets, "x\nScope: {\"group\":[\"docs\"]}"+strings.Repeat("\n", 200))
	shown, restore := agentd.StubCapturingApprovalForTest(false)
	t.Cleanup(restore)
	askPopup(f, http.MethodPost, "/v1/permissions/grant", `{"target":"`+popupGets+`","slug":"human.notify"}`)
	require.Len(t, *shown, 1)
	first, _, _ := strings.Cut((*shown)[0].Body, "\n\nRequest:\n")
	assert.Len(t, strings.Split(first, "\n"), 2, first)
}

// What is approved is done: the agent that was shown is the one that gets it.
func TestPopup_ApprovedOwnerMemberAndMove(t *testing.T) {
	f := newPopupFlow(t)
	f.HaveGroup("beta")
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	rec := askPopup(f, http.MethodPost, "/v1/groups/beta/owners", `{"conv":"gets"}`)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = askPopup(f, http.MethodPost, "/v1/groups/beta/members", `{"conv":"gets"}`)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// A move asks at both groups, and says at both where the agent goes.
	*shown = nil
	f.HaveConvWithTitle(popupOther, "with/slash")
	rec = askPopup(f, http.MethodPost, "/v1/groups/alpha/members/with%2Fslash/move", `{"to":"beta","keep_sandbox":true}`)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, *shown, 2)
	for _, popup := range *shown {
		assert.True(t, strings.HasPrefix(popup.Body, `Member of the group: "beta", with what its members have`+"\nAgent: agt_"), popup.Body)
		assert.Contains(t, popup.Body, "It keeps the sandbox profile")
	}
}

// A body that is too long to be read closely is refused, not cut.
func TestPopup_RefusesABodyTooLong(t *testing.T) {
	f := newPopupFlow(t)
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	rec := askPopup(f, http.MethodPost, "/v1/permissions/grant", `{"target":"gets","slug":"human.notify"`+strings.Repeat(" ", 3<<20)+`}`)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.Empty(t, *shown)
}

// The approval is for the agent that was shown, not for one that has its name by then.
func TestPopup_ApprovalIsForTheAgentShown(t *testing.T) {
	f := newPopupFlow(t)
	t.Cleanup(agentd.StubApprovalWithSideEffectForTest(true, func() {
		f.HaveConvWithTitle(popupGets, "somebody")
		f.HaveConvWithTitle(popupOther, "gets")
	}))
	rec := askPopup(f, http.MethodPost, "/v1/permissions/grant", `{"target":"gets","slug":"human.notify"}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	for _, conv := range []string{popupGets, popupOther} {
		slugs, err := db.ListAgentPermissionsForConv(conv)
		require.NoError(t, err)
		assert.NotContains(t, slugs, agentd.PermHumanNotify)
	}
}
