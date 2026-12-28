package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// The list of links says of an active link that carries nothing why, also without the chat: in the
// group's list and in the dashboard.
func TestFederation_LinkListSaysWhatRests(t *testing.T) {
	fh := newFedHarness(t)
	f, bob := fh.F, fh.Peer.Id.ID()
	g := f.HaveGroup("web")
	out, in := openTwoWayLink(t, fh, g.Name, nil)
	dash := agentd.BuildDashboardHandlerForTest()
	type row struct {
		ID    any    `json:"id"`
		Rests string `json:"rests"`
	}
	rests := func() map[any]string {
		t.Helper()
		var rows []row
		testharness.DecodeJSON(t, fedHuman(t, f, http.MethodGet, "/v1/groups/web/links", nil), &rows)
		var snap struct {
			Links []row `json:"links"`
		}
		req := testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil)
		req.Header.Set("Origin", "http://127.0.0.1:0")
		rec := testharness.Serve(dash, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		testharness.DecodeJSON(t, rec, &snap)
		assert.ElementsMatch(t, rows, snap.Links, "both say the same")
		got := map[any]string{}
		for _, r := range rows {
			got[r.ID] = r.Rests
		}
		return got
	}
	trust := func(verb string, body map[string]any) {
		t.Helper()
		body["instance"] = bob
		require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/"+verb, body).Code)
	}
	assert.Equal(t, map[any]string{in.ID: "", out.ID: ""}, rests())
	trust("untrust", map[string]any{})
	assert.Equal(t, map[any]string{in.ID: bob + " isn't trusted", out.ID: bob + " isn't trusted"}, rests())
	trust("trust", map[string]any{"label": "bob"})
	assert.Equal(t, map[any]string{in.ID: "web isn't shared with bob", out.ID: ""}, rests())
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: bob, Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}))
	assert.Equal(t, map[any]string{in.ID: "", out.ID: ""}, rests())
}
