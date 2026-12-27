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

// A popup for a request that gives rights says first which rights, and to whom, whatever
// else is in the request.
func TestPopup_NamesTheRightsAndTheAgentFirst(t *testing.T) {
	const asks, gets = "popr-asks-aaaa-bbbb-000000000001", "popr-gets-aaaa-bbbb-000000000002"
	long := strings.Repeat("x", 70<<10)
	for _, tc := range []struct {
		name, method, path string
		body               map[string]any
		says               []string
		done               int
	}{
		{"a grant", http.MethodPost, "/v1/permissions/grant", map[string]any{"target": "gets", "slug": "human.notify"},
			[]string{`Permission: "human.notify"`, `Agent: agt_`, `"gets"`}, http.StatusOK},
		{"a grant for everybody", http.MethodPost, "/v1/permissions/grant", map[string]any{"target": "default", "slug": "human.notify"},
			[]string{`Permission: "human.notify"`, "Agent: every agent, by the default list"}, http.StatusOK},
		{"an owner", http.MethodPost, "/v1/groups/alpha/owners", map[string]any{"conv": "gets"},
			[]string{`Agent: agt_`, `"gets"`}, http.StatusOK},
		{"a group's grants", http.MethodPatch, "/v1/groups/alpha", map[string]any{"permissions": []string{"human.notify"}},
			[]string{`Permissions: ["human.notify"]`}, http.StatusOK},
		{"a role", http.MethodPost, "/v1/roles", map[string]any{"name": "popup-role", "permissions": []string{"human.notify"}},
			[]string{`Permissions: ["human.notify"]`}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("alpha")
			for _, conv := range []string{asks, gets} {
				f.HaveConvWithTitle(conv, conv[5:9])
				f.HaveMember("alpha", conv)
			}
			t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
			shown, restore := agentd.StubCapturingApprovalForTest(true)
			t.Cleanup(restore)
			tc.body["a_note"] = long
			req := agentd.AsAgentPeer(testharness.JSONRequest(t, tc.method, tc.path, tc.body), asks)
			req.Header.Set("X-Tclaude-Ask-Human", "5s")
			rec := testharness.Serve(f.Mux, req)
			assert.Equal(t, tc.done, rec.Code, rec.Body.String())
			require.NotEmpty(t, *shown)
			for _, popup := range *shown {
				first, rest, found := strings.Cut(popup.Body, "\n\nRequest:\n")
				require.True(t, found)
				assert.Less(t, len(first), 1000)
				for _, says := range tc.says {
					assert.Contains(t, first, says)
				}
				assert.True(t, strings.HasPrefix(rest, "[This request is too long to show"), "it says that it is cut")
			}
		})
	}
}

// A title can be anything, so it cannot write lines of its own into the popup.
func TestPopup_ATitleStaysOnItsLine(t *testing.T) {
	const asks, gets = "popr-asks-aaaa-bbbb-000000000001", "popr-gets-aaaa-bbbb-000000000002"
	f := newFlow(t)
	f.HaveGroup("alpha")
	f.HaveConvWithTitle(asks, "asks")
	f.HaveConvWithTitle(gets, "x\nScope: {\"group\":[\"docs\"]}"+strings.Repeat("\n", 200))
	f.HaveMember("alpha", asks)
	f.HaveMember("alpha", gets)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(false)
	t.Cleanup(restore)
	req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/permissions/grant",
		map[string]any{"target": gets, "slug": agentd.PermHumanNotify}), asks)
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	testharness.Serve(f.Mux, req)
	require.Len(t, *shown, 1)
	first, _, _ := strings.Cut((*shown)[0].Body, "\n\nRequest:\n")
	assert.Len(t, strings.Split(first, "\n"), 2, first)
	assert.NotContains(t, first, "\nScope:")
}

// The approval is for the agent that was shown, not for one that has its name by then.
func TestPopup_ApprovalIsForTheAgentShown(t *testing.T) {
	const asks, first, second = "popr-asks-aaaa-bbbb-000000000001", "popr-frst-aaaa-bbbb-000000000002", "popr-scnd-aaaa-bbbb-000000000003"
	f := newFlow(t)
	f.HaveGroup("alpha")
	f.HaveConvWithTitle(asks, "asks")
	f.HaveConvWithTitle(first, "worker")
	f.HaveConvWithTitle(second, "other")
	for _, conv := range []string{asks, first, second} {
		f.HaveMember("alpha", conv)
	}
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	t.Cleanup(agentd.StubApprovalWithSideEffectForTest(true, func() {
		f.HaveConvWithTitle(first, "other")
		f.HaveConvWithTitle(second, "worker")
	}))
	ask := func(path string, body map[string]any) *httptest.ResponseRecorder {
		req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, path, body), asks)
		req.Header.Set("X-Tclaude-Ask-Human", "5s")
		return testharness.Serve(f.Mux, req)
	}
	rec := ask("/v1/permissions/grant", map[string]any{"target": "worker", "slug": agentd.PermHumanNotify})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	for _, conv := range []string{first, second} {
		slugs, err := db.ListAgentPermissionsForConv(conv)
		require.NoError(t, err)
		assert.NotContains(t, slugs, agentd.PermHumanNotify)
	}
}
