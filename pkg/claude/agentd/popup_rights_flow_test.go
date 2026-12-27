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
	"github.com/tofutools/tclaude/pkg/testharness"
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
		{"an owner", http.MethodPost, "/v1/groups/alpha/owners", `{"conv":"gets"}`,
			[]string{`Owner of the group: "alpha"`, `Agent: agt_`}},
		{"a group's grants", http.MethodPatch, "/v1/groups/alpha", `{"permissions":["human.notify"]}`,
			[]string{`For every member of the group "alpha", now and later`, `Permissions: ["human.notify"]`}},
		{"a role", http.MethodPost, "/v1/roles", `{"name":"popup-role","brief":"` + strings.Repeat("x", 70<<10) + `","permissions":["human.notify"]}`,
			[]string{`Permissions: ["human.notify"]`}},
		{"a template", http.MethodPost, "/v1/templates", `{"name":"popup-tpl","agents":[{"name":"dev","is_owner":true,"permissions":["human.notify"]}]}`,
			[]string{`agents "dev": Makes a group owner: true`, `agents "dev": Permissions: ["human.notify"]`}},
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
		{"deeper", http.MethodPost, "/v1/roles", `{"name":"r","permissions":[{"slug":"human.notify","scope":{"group":["a"],"group":["b"]}}]}`, "group"},
		{"one that the handler does not read", http.MethodPatch, "/v1/groups/alpha", `{"permissions":["human.notify"],"target":"gets"}`, "target"},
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
	rec := askPopup(f, http.MethodPost, "/v1/permissions/grant", `{"slug":"human.notify","target":"gets","from_a_newer_version":1}`)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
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
