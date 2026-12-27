package agentd_test

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func setFedTrustLevel(t *testing.T, fh *fedHarness, level string) {
	t.Helper()
	rec := fedHuman(t, fh.f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{
		"instance": "bob", "level": level, "confirm_fingerprint": proto.Fingerprint(fh.peer.id.Pub),
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestFederation_TrustLevelCatalogAndConfirmation(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	f.HaveGroup("one")
	f.HaveGroup("two")
	f.HaveGroup("archived")
	require.NoError(t, db.ArchiveAgentGroup("archived"))
	rec := fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": "bob", "level": "unrestricted"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), proto.Fingerprint(p.id.Pub))
	peer, err := db.GetFederationPeer(p.id.ID())
	require.NoError(t, err)
	require.Equal(t, db.FederationTrustRestricted, peer.TrustLevel)
	setFedTrustLevel(t, fh, "unrestricted")
	latest := func() proto.CatalogPayload {
		cats := p.envelopes(proto.KindCatalog)
		if len(cats) == 0 {
			return proto.CatalogPayload{}
		}
		var cat proto.CatalogPayload
		require.NoError(t, cats[len(cats)-1].DecodePayload(&cat))
		return cat
	}
	fedEventually(t, "all live groups visible", func() bool { return len(latest().Groups) == 2 })
	for _, g := range latest().Groups {
		require.ElementsMatch(t, proto.AllCaps, g.Caps)
	}
	rec = fedHuman(t, f, http.MethodGet, "/v1/federation/status", nil)
	require.Contains(t, rec.Body.String(), `"level":"unrestricted"`)
	setFedTrustLevel(t, fh, "restricted")
	fedEventually(t, "downgraded catalog empty", func() bool { return len(latest().Groups) == 0 })
	rec = fedHuman(t, f, http.MethodGet, "/v1/federation/status", nil)
	require.Contains(t, rec.Body.String(), `"level":"restricted"`)
	rec = fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": "bob", "level": "unknown"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": "bob", "level": "unrestricted", "confirm_fingerprint": proto.Fingerprint(p.id.Pub)}), "agent"))
	require.Equal(t, http.StatusForbidden, rec.Code)
}

func TestFederation_TrustDowngradeCatalogOrdering(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	f.HaveGroup("visible-before-downgrade")
	agentd.WaitForBackgroundForTest()
	fedEventually(t, "initial restricted catalog received", func() bool {
		return len(p.envelopes(proto.KindCatalog)) > 0
	})

	// Hold the first catalog built under unrestricted trust after it selected
	// its groups but before it is sent, while it still owns the peer's catalog
	// lock, so a concurrent downgrade has the opportunity to publish its
	// withdrawal first on the broken path. Holding the built catalog, rather
	// than the status gather, pins exactly that build: the federation status
	// ticker also gathers outside any catalog lock once the peer is
	// unrestricted, and a build can reuse a gather another goroutine started.
	building := make(chan struct{})
	released := make(chan struct{})
	var enter, leave sync.Once
	var heldAt time.Time
	release := func() { leave.Do(func() { close(released) }) }
	restore := agentd.SetCatalogBuiltHookForTest(func(cat *proto.CatalogPayload) {
		if len(cat.Groups) == 0 {
			return
		}
		enter.Do(func() { heldAt = cat.NodeAt; close(building) })
		<-released
	})
	t.Cleanup(func() {
		release()
		restoreAfterBackgroundDrain(restore)
	})
	// Only the held build and catalogs built after it count. One built under
	// the old restricted trust can still be on its way to the peer when the
	// held build starts (hub delivery is asynchronous), and is empty just like
	// the downgrade's. A wall-clock mark taken here cannot tell them apart: a
	// build stamps NodeAt after reading trust, so a restricted build that
	// started before the upgrade can be stamped after the mark. Builds are
	// serialized per peer, so the held build's own stamp is the boundary.
	sinceUpgrade := func() []proto.CatalogPayload {
		var out []proto.CatalogPayload
		for _, env := range p.envelopes(proto.KindCatalog) {
			var cat proto.CatalogPayload
			require.NoError(t, env.DecodePayload(&cat))
			if cat.NodeAt.After(heldAt) || cat.NodeAt.Equal(heldAt) && len(cat.Groups) > 0 {
				out = append(out, cat)
			}
		}
		return out
	}
	setFedTrustLevel(t, fh, "unrestricted")
	select {
	case <-building:
	case <-time.After(5 * time.Second):
		t.Fatal("unrestricted catalog was not built")
	}
	setFedTrustLevel(t, fh, "restricted")
	// With the first build held, a replacement must wait. This bounded window
	// catches the old path's empty catalog overtaking the unrestricted build.
	testutil.Never(t, func() bool {
		return len(sinceUpgrade()) > 0
	}, 200*time.Millisecond, 5*time.Millisecond, "downgrade catalog overtook the in-flight build")
	release()

	done := make(chan struct{})
	go func() { agentd.WaitForBackgroundForTest(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("catalog sends did not finish after releasing the build")
	}
	fedEventually(t, "ordered trust catalogs received", func() bool {
		return len(sinceUpgrade()) >= 2
	})
	cats := sinceUpgrade()
	first, last := cats[0], cats[len(cats)-1]
	require.Len(t, first.Groups, 1)
	require.Empty(t, last.Groups, "the final catalog must reflect restricted trust")
}

func TestFederation_UnrestrictedRequestingGrantsAndDowngrade(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	const alice = "fed-trust-alice-bbbb-cccc-000000000001"
	f.HaveGroup("team")
	f.HaveConvWithTitle(alice, "alice")
	f.HaveMember("team", alice)
	p.send(p.envelope(proto.KindCatalog, proto.Endpoint{}, proto.CatalogPayload{Groups: []proto.CatalogGroup{{
		Name: "builders", Caps: []string{proto.CapRoster, proto.CapMail, proto.CapSpawn},
		Members: []proto.CatalogMember{{Agent: "agt_bobremote0000000000000000", Name: "bob-agent"}},
	}}}))
	fedEventually(t, "remote catalog", func() bool {
		for _, r := range fedStatus(t, f).Remote {
			if r.Label == "bob" && len(r.Groups) == 1 {
				return true
			}
		}
		return false
	})
	send := func(want int) {
		t.Helper()
		rec := postMessage(t, f, alice, map[string]any{"to": "bob-agent@bob", "body": "review"})
		require.Equal(t, want, rec.Code, rec.Body.String())
	}
	require.NoError(t, db.GrantAgentPermission(alice, agentd.PermMessageDirect, "test"))
	send(http.StatusForbidden)
	setFedTrustLevel(t, fh, "unrestricted")
	send(http.StatusOK)
	setFedTrustLevel(t, fh, "restricted")
	send(http.StatusForbidden)
	setFedTrustLevel(t, fh, "unrestricted")
	rec := postPermissionScope(t, f, "grant", map[string]any{"target": alice, "slug": agentd.PermGroupsMembersSpawn, "scope": map[string]any{"group": []string{"team"}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body)
	spawn := func(want int) {
		t.Helper()
		rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/federation/spawn-requests", map[string]any{"peer": "bob", "group": "builders", "brief": "review"}), alice))
		require.Equal(t, want, rec.Code, rec.Body.String())
	}
	spawn(http.StatusForbidden)
	require.NoError(t, db.GrantAgentPermission(alice, agentd.PermGroupsMembersSpawn, "test"))
	spawn(http.StatusOK)
	// An unscoped grant contributed by membership also counts remotely.
	group, err := db.GetAgentGroupByName("team")
	require.NoError(t, err)
	_, err = db.RevokeAgentPermission(alice, agentd.PermMessageDirect)
	require.NoError(t, err)
	require.NoError(t, db.ReplaceAgentGroupPermissions(group.ID, []string{agentd.PermMessageDirect}, "test"))
	send(http.StatusOK)
	require.NoError(t, db.SetAgentPermissionOverride(alice, agentd.PermMessageDirect, db.PermEffectDeny, "test"))
	send(http.StatusForbidden)
	_, err = db.RevokeAgentPermission(alice, agentd.PermMessageDirect)
	require.NoError(t, err)
	require.NoError(t, db.ReplaceAgentGroupPermissions(group.ID, nil, "test"))
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Agent == nil {
		cfg.Agent = &config.AgentConfig{}
	}
	cfg.Agent.DefaultPermissions = []string{agentd.PermMessageDirect}
	require.NoError(t, config.Save(cfg))
	send(http.StatusOK)
	setFedTrustLevel(t, fh, "restricted")
	send(http.StatusForbidden)
}
