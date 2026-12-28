package agentd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: a lead may publish routes in alpha, and has a sudo grant of it for
// beta. Through spawning, granting and asking for more sudo, it can pass on
// either of the two, and never anything wider.
func TestScopedSudo_ConfersNoMoreThanBothSources(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const lead, peer = "sudo-lead-aaaa-bbbb-cccc-000000000001", "sudo-peer-aaaa-bbbb-cccc-000000000002"
	haveSpawnCapableMember(t, f, "alpha", lead)
	f.HaveConvWithTitle(peer, "peer")
	f.HaveMember("alpha", peer)
	grantScoped(t, f, lead, agentd.PermGroupsMembersSpawn, nil)
	grantScoped(t, f, lead, agentd.PermPermissionsGrant, nil)
	grantScoped(t, f, lead, agentd.PermRoutesPublish, map[string]any{"group": []string{"alpha"}})
	_, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: lead, Slug: agentd.PermRoutesPublish, ScopeJSON: `{"group":["beta"]}`,
		GrantedBy: "test", GrantedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		groups []string
		want   int
	}{
		"held":       {[]string{"alpha"}, http.StatusOK},
		"sudo":       {[]string{"beta"}, http.StatusOK},
		"neither":    {[]string{"gamma"}, http.StatusForbidden},
		"sudo-more":  {[]string{"beta", "gamma"}, http.StatusForbidden},
		"everything": {nil, http.StatusForbidden},
	} {
		grant := map[string]any{"effect": db.PermEffectGrant}
		body := map[string]any{"target": peer, "slug": agentd.PermRoutesPublish}
		if tc.groups != nil {
			grant["scope"] = map[string]any{"group": tc.groups}
			body["scope"] = grant["scope"]
		}
		res := spawnConferring(t, f, lead, "alpha", "worker-"+name, map[string]any{agentd.PermRoutesPublish: grant})
		assert.Equal(t, tc.want, res.Code, "spawn, %s: %s", name, res.Body)
		rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/permissions/grant", body), lead))
		assert.Equal(t, tc.want, rec.Code, "grant, %s: %s", name, rec.Body.String())
	}

	// A sudo grant gives no say over the next one: that is the operator's.
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	asked, restore := agentd.StubCountingApprovalForTest(false)
	t.Cleanup(restore)
	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/sudo",
		map[string]any{"slugs": []string{agentd.PermRoutesPublish}, "duration": "5m"}), lead))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.EqualValues(t, 1, asked())
	grants, err := db.ListActiveSudoGrants(lead)
	require.NoError(t, err)
	assert.Len(t, grants, 1)
}
