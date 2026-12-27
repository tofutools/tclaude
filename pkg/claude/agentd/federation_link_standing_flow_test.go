package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type carriage struct {
	Messages bool   `json:"messages"`
	Channels bool   `json:"channels"`
	Why      string `json:"why"`
}

type trustPreview struct {
	Was   string `json:"was"`
	Level string `json:"level"`
	Links []struct {
		ID           string   `json:"id"`
		Group        string   `json:"group"`
		RemoteGroup  string   `json:"remote_group"`
		Direction    string   `json:"direction"`
		Restricted   carriage `json:"restricted"`
		Unrestricted carriage `json:"unrestricted"`
	} `json:"links"`
}

// What the operator is told that a link carries is what it lets through, and what the preview of
// a trust says is what comes of it.
func TestFederation_WhatALinkCarriesIsWhatIsSaid(t *testing.T) {
	fh := newFedHarness(t)
	f, bob := fh.f, fh.peer.id.ID()
	setChatMachines(t, true, true)
	g := f.HaveGroup("web")
	out, in := openTwoWayLink(t, fh, g.Name, nil)
	// carries is what a link carries, as it is said and as it is.
	carries := func(id string) carriage {
		t.Helper()
		l, err := db.GetFederationGroupLink(id)
		require.NoError(t, err)
		mail, channels, why, reallyMail, reallyChannels := agentd.LinkCarriesForTest(t, l)
		assert.Equal(t, reallyMail, mail, "messages of %s", l.Direction)
		assert.Equal(t, reallyChannels, channels, "channels of %s", l.Direction)
		return carriage{mail, channels, why}
	}
	preview := func() trustPreview {
		t.Helper()
		var p trustPreview
		testharness.DecodeJSON(t, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": bob, "preview": true}), &p)
		return p
	}
	// foretold sets the level, and holds what the preview said before against what is then.
	foretold := func(level string) {
		t.Helper()
		p := preview()
		require.Len(t, p.Links, 2)
		rec := fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": bob, "level": level, "confirm_fingerprint": proto.Fingerprint(fh.peer.id.Pub)})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		for _, l := range p.Links {
			assert.Equal(t, "web", l.Group)
			assert.Equal(t, "counterslop", l.RemoteGroup)
			want := l.Restricted
			if level == "unrestricted" {
				want = l.Unrestricted
			}
			assert.Equal(t, want, carries(l.ID), "%s, %s", l.Direction, level)
		}
	}
	set := func(id string, body map[string]any) {
		t.Helper()
		require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+id, body).Code)
	}
	all, mail := carriage{Messages: true, Channels: true}, carriage{Messages: true}

	assert.Equal(t, all, carries(in.ID))
	assert.Equal(t, all, carries(out.ID))
	foretold("unrestricted")
	assert.Equal(t, "unrestricted", preview().Was)
	foretold("restricted")
	assert.Equal(t, all, carries(in.ID), "the group is shared, so it stays")

	for _, id := range []string{in.ID, out.ID} {
		set(id, map[string]any{"channels": false})
		assert.Equal(t, mail, carries(id))
		set(id, map[string]any{"channels": true, "messaging": false})
		assert.Equal(t, carriage{Why: "off"}, carries(id))
		set(id, map[string]any{"messaging": true})
	}

	// Taken back, and given again: the grants are gone with it, so the way in rests.
	require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": bob}).Code)
	assert.Equal(t, carriage{Why: "untrusted"}, carries(in.ID))
	assert.Empty(t, preview().Was)
	peer, err := db.GetFederationPeer(bob)
	require.NoError(t, err)
	assert.Nil(t, peer, "a preview trusts nobody")
	foretold("restricted")
	assert.Equal(t, carriage{Why: "unshared"}, carries(in.ID))
	assert.Equal(t, all, carries(out.ID))
	foretold("unrestricted")
	assert.Equal(t, all, carries(in.ID), "it sees every group")
	foretold("restricted")
	assert.Equal(t, carriage{Why: "unshared"}, carries(in.ID))
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: bob, Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}))
	assert.Equal(t, all, carries(in.ID))

	setChatMachines(t, true, false)
	assert.Equal(t, mail, carries(in.ID))
	assert.Equal(t, mail, carries(out.ID))
	setChatMachines(t, true, true)
	d, err := db.Open()
	require.NoError(t, err)
	for state, why := range map[string]string{"unknown": "unconfirmed", "revoked": "not_active", "active": ""} {
		_, err = d.Exec(`UPDATE federation_group_links SET remote_state=?`, state)
		require.NoError(t, err)
		assert.Equal(t, why, carries(in.ID).Why)
		assert.Equal(t, why, carries(out.ID).Why)
	}
	_, err = d.Exec(`UPDATE federation_group_links SET remote_state='active'`)
	require.NoError(t, err)
	// Neither confirmed nor shared: sharing alone doesn't do.
	_, err = d.Exec(`UPDATE federation_group_links SET remote_state='unknown'`)
	require.NoError(t, err)
	_, err = db.DeleteFederationPeerGrant(bob, agentd.PermGroupsVisibilityRead, db.FederationGroupScope(g.ID))
	require.NoError(t, err)
	assert.Equal(t, carriage{Why: "unshared"}, carries(in.ID))
	for _, l := range preview().Links {
		assert.Equal(t, carriage{Why: "unconfirmed"}, l.Unrestricted)
	}
	require.NoError(t, db.ArchiveAgentGroup("web"))
	assert.Empty(t, preview().Links, "an archived group's link isn't named, confirmed or not")
	_, err = d.Exec(`UPDATE federation_group_links SET remote_state='active'`)
	require.NoError(t, err)
	assert.Equal(t, carriage{Why: "no_group"}, carries(in.ID))
	assert.Equal(t, carriage{Why: "no_group"}, carries(out.ID))
	assert.Empty(t, preview().Links)
}

// A profile that shares the group brings the way in back at once, and the preview knows it.
func TestFederation_TrustPreviewCountsWhatTheProfileShares(t *testing.T) {
	fh := newFedHarness(t)
	f, bob := fh.f, fh.peer.id.ID()
	g := f.HaveGroup("web")
	_, in := openTwoWayLink(t, fh, g.Name, nil)
	require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": bob}).Code)
	require.NoError(t, db.SaveFederationNodeProfile(&db.FederationNodeProfile{Name: "shares-web", Definition: db.FederationNodeProfileSpec{TrustLevel: "restricted", Labels: []string{},
		PeerGrants: []db.FederationPeerGrant{{Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}}}}))
	require.NoError(t, db.SaveFederationNodeProfile(&db.FederationNodeProfile{Name: "shares-nothing", Definition: db.FederationNodeProfileSpec{TrustLevel: "restricted", Labels: []string{}}}))
	// foretold is why the way in will carry nothing, by the preview; "" if it will.
	foretold := func(profile string) (why, token string) {
		t.Helper()
		var p struct {
			trustPreview
			Plan *struct {
				Token string `json:"preview_token"`
			} `json:"plan"`
		}
		testharness.DecodeJSON(t, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": bob, "preview": true, "profile": profile}), &p)
		require.Len(t, p.Links, 2)
		if p.Plan != nil {
			token = p.Plan.Token
		}
		for _, l := range p.Links {
			if l.ID == in.ID {
				why = l.Restricted.Why
			}
		}
		return why, token
	}
	why, _ := foretold("")
	assert.Equal(t, "unshared", why)
	for _, step := range []struct{ profile, why string }{{"shares-web", ""}, {"shares-nothing", "unshared"}} {
		why, token := foretold(step.profile)
		assert.Equal(t, step.why, why, step.profile)
		rec := fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": bob, "profile": step.profile, "preview_token": token})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		l, err := db.GetFederationGroupLink(in.ID)
		require.NoError(t, err)
		_, _, now, mail, _ := agentd.LinkCarriesForTest(t, l)
		assert.Equal(t, step.why, now, step.profile)
		assert.Equal(t, step.why == "", mail, step.profile)
	}
}

// The one message about the links: which open channels, which stay for messages, and why.
func TestChatMachines_TheNoticeOfTheLinks(t *testing.T) {
	fh := newFedHarness(t)
	setChatMachines(t, true, true)
	subject, body, err := agentd.MachineLinksNoticeForTest()
	require.NoError(t, err)
	assert.Empty(t, subject+body, "nothing for somebody without such a link")

	fh.f.HaveGroup("web")
	out, in := openTwoWayLink(t, fh, "web", nil)
	notice := func() string {
		t.Helper()
		subject, body, err := agentd.MachineLinksNoticeForTest()
		require.NoError(t, err)
		assert.Equal(t, "Links between machines now cover open channels too", subject)
		return body
	}
	const start = "The chat works between linked machines: a link between groups also opens the open chat channels of the group that it leads to, to read all of them and to post there. It also covers the files in posts, reactions, and marking as done the threads that one began or is asked in: these come with a later version. Links used to carry messages only. Private channels and direct messages stay closed.\n"
	there := "\nChannels on other machines, open from here if that machine opens them too:\n- “counterslop” on bob: the agents of “web”, and you\n"
	end := func(id string) string {
		return "\nNothing has to be done. To change one, click \"chat channels\" or \"messages only\" at the link (Groups, then the links), or: `tclaude agent groups link set web " + id + " --channels off` (or `on`). Messages go on as before."
	}
	assert.Equal(t, start+"\nChannels here, open to others:\n- “web”: the agents of “counterslop” on bob, and the operator there\n"+there+end(in.ID), notice())

	require.NoError(t, db.SetFederationPeerAgentViews(fh.peer.id.ID(), db.FederationPeerAgentViewsDeny))
	assert.Contains(t, notice(), "- “web”: the operator of bob, by the link from “counterslop”\n")
	require.NoError(t, db.SetFederationPeerAgentViews(fh.peer.id.ID(), db.FederationPeerAgentViewsAllow))

	off, hidden, shown := true, true, false
	stays := "\nThese links carry messages only, as before:\n- “counterslop” on bob into “web”: "
	_, err = db.SetFederationGroupLinkFlags(in.ID, &hidden, nil, &off)
	require.NoError(t, err)
	assert.Contains(t, notice(), start+there+stays+"bob doesn't see who is in the group either\n")
	_, err = db.SetFederationGroupLinkFlags(in.ID, &shown, nil, nil)
	require.NoError(t, err)
	assert.Contains(t, notice(), stays+"it was accepted by a standing permission (groups.link.accept), or it is set so here\n")

	// Trusted again, the way in rests until the group is shared.
	on := false
	_, err = db.SetFederationGroupLinkFlags(in.ID, nil, nil, &on)
	require.NoError(t, err)
	bob := fh.peer.id.ID()
	require.Equal(t, http.StatusOK, fedHuman(t, fh.f, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": bob}).Code)
	_, body, err = agentd.MachineLinksNoticeForTest()
	require.NoError(t, err)
	assert.Empty(t, body, "a machine that isn't trusted now")
	require.Equal(t, http.StatusOK, fedHuman(t, fh.f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": bob, "label": "bob"}).Code)
	assert.Equal(t, start+there+"\nThese links carry nothing now. When that changes, they carry messages and open channels too:\n- “counterslop” on bob into “web”: “web” isn't shared with bob\n"+end(out.ID), notice())

	// A link without messages has nothing to tell.
	for _, id := range []string{in.ID, out.ID} {
		_, err = db.SetFederationGroupLinkFlags(id, nil, &off, nil)
		require.NoError(t, err)
	}
	subject, body, err = agentd.MachineLinksNoticeForTest()
	require.NoError(t, err)
	assert.Empty(t, subject+body)
}
