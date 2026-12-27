package agentd_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// A cross-node group link lets its members see the linked group's members,
// derived from the link with no stored grant. These tests drive both halves:
// the daemon under test is the node whose members look (the link's sending
// side), then the node whose group is looked at (its receiving side), with
// the scripted peer playing the other node over the real signed protocol.

const linkRemoteGroup = "grp_88888888888888888888888888888888"

// openTwoWayLink links group here with the peer's "counterslop" in both
// directions, the peer accepting everything, and returns the two edges.
func openTwoWayLink(t *testing.T, fh *fedHarness, group string, body map[string]any) (out, in xlinkRow) {
	t.Helper()
	f, p := fh.f, fh.peer
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: linkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept}}}})
	fedEventually(t, "link capable catalog", func() bool {
		raw, _, _ := db.GetFederationCatalog(p.id.ID())
		return strings.Contains(raw, linkRemoteGroup)
	})
	req := map[string]any{"to_peer": "bob", "to_group_id": linkRemoteGroup, "mode": db.LinkModeMembersToMembers, "bidir": true}
	for k, v := range body {
		req[k] = v
	}
	rec := fedHuman(t, f, http.MethodPost, "/v1/groups/"+group+"/links", req)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var proposal proto.PeerProposalPayload
	fedEventually(t, "two-way proposal at peer", func() bool {
		agentd.FlushFederationOutboxForTest()
		envs := p.envelopes(proto.KindPeerProposal)
		if len(envs) == 0 {
			return false
		}
		require.NoError(t, envs[len(envs)-1].DecodePayload(&proposal))
		return true
	})
	all, applied := []string{}, []string{}
	for _, item := range proposal.Items {
		all = append(all, item.ID)
		if item.Kind == proto.ProposalGroupLink {
			applied = append(applied, item.ID)
		}
	}
	decision := proto.PeerProposalDecisionPayload{ID: proposal.ID, Revision: 1, RevisionHash: proposalDigest(t, proposal), Decision: "accept", ItemIDs: all, AppliedIDs: applied}
	id := sendProposalControl(p, proto.KindPeerProposalDecision, decision)
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, id).Status)
	fedEventually(t, "both directions active", func() bool {
		links := groupXLinks(t, f, group)
		return links["out"].LocalState == "active" && links["out"].RemoteState == "active" &&
			links["in"].LocalState == "active" && links["in"].RemoteState == "active"
	})
	links := groupXLinks(t, f, group)
	return links["out"], links["in"]
}

func setLinkMemberVisibility(t *testing.T, f *testharness.Flow, group, id string, visible bool) {
	t.Helper()
	rec := fedHuman(t, f, http.MethodPatch, "/v1/groups/"+group+"/links/"+id, map[string]any{"member_visibility": visible})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// TestFederation_LinkLetsMembersSeeTheLinkedGroupsMembers is the write-up's
// acceptance, on the node whose members look: with no agents.status.read
// grant, a member of the linked group lists the remote group's members, the
// listing says the link is why, and it ends with the link's direction or an
// explicit deny.
func TestFederation_LinkLetsMembersSeeTheLinkedGroupsMembers(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	g := f.HaveGroup("counterslop")
	const member, outsider = "link-viewer-000001", "link-outsider-0001"
	f.HaveConvWithTitle(member, "viewer")
	f.HaveMember(g.Name, member)
	f.HaveConvWithTitle(outsider, "outsider")
	out, _ := openTwoWayLink(t, fh, g.Name, nil)

	// The peer shares the remote group's member status (its own half).
	at := time.Now().UTC()
	lead := proto.AgentStatus{Agent: "agt_remotelead", Name: "lead", Role: "lead", Status: "idle", Online: true}
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: linkRemoteGroup, Name: "counterslop",
		Caps:          []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept, proto.CapAgentStatus},
		AgentStatuses: []proto.AgentStatus{lead}, AgentStatusesAt: at, AgentStatusesUpdatedAt: at}}})

	type row struct {
		Agent       string             `json:"agent"`
		Name        string             `json:"name"`
		Role        string             `json:"role"`
		RemoteGroup string             `json:"remote_group"`
		Mail        bool               `json:"mail"`
		Address     string             `json:"address"`
		State       *proto.AgentStatus `json:"state"`
	}
	list := func(conv string) []row {
		rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/federation/reachable", nil), conv))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var rows []row
		testharness.DecodeJSON(t, rec, &rows)
		return rows
	}
	sees := func(conv string) bool {
		for _, r := range list(conv) {
			if r.Agent == lead.Agent && r.State != nil {
				return true
			}
		}
		return false
	}
	fedEventually(t, "the member lists the linked group's members", func() bool { return sees(member) })
	for _, r := range list(member) {
		if r.Agent == lead.Agent {
			require.Equal(t, "lead", r.Role)
			require.Equal(t, "counterslop", r.RemoteGroup)
			require.True(t, r.Mail, "the link lets the member message them")
		}
	}
	require.False(t, sees(outsider), "an agent outside the linked group sees nothing")
	// The address the listing gives is one the member can message.
	messaged := false
	for _, r := range list(member) {
		if r.Agent == lead.Agent {
			sent := postMessage(t, f, member, map[string]any{"to": r.Address, "body": "found you"})
			require.Equal(t, http.StatusOK, sent.Code, "message %s: %s", r.Address, sent.Body.String())
			messaged = true
		}
	}
	require.True(t, messaged, "the listing names the remote lead")
	overrides, err := db.ListAgentPermissionOverrideRowsForConv(member)
	require.NoError(t, err)
	require.Empty(t, overrides, "the visibility is derived, not a stored grant")

	// permissions ls says where it comes from, and with what scope.
	rec := fedHuman(t, f, http.MethodGet, "/v1/permissions?target="+member, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var perms struct {
		Effective  []string          `json:"effective"`
		Provenance map[string]string `json:"provenance"`
	}
	testharness.DecodeJSON(t, rec, &perms)
	require.Contains(t, perms.Effective, agentd.PermAgentsStatusRead)
	prov := perms.Provenance[agentd.PermAgentsStatusRead]
	require.True(t, strings.HasPrefix(prov, "link:link "+out.ID+": counterslop -> counterslop@bob"), prov)
	require.Contains(t, prov, "peer="+p.id.ID()+"/counterslop")

	// This node's half can be turned off and on again.
	setLinkMemberVisibility(t, f, g.Name, out.ID, false)
	require.False(t, sees(member), "turned off on the link")
	setLinkMemberVisibility(t, f, g.Name, out.ID, true)
	require.True(t, sees(member))

	// An explicit deny still wins over the link.
	require.NoError(t, db.SetAgentPermissionOverride(member, agentd.PermAgentsStatusRead, db.PermEffectDeny, "test"))
	require.False(t, sees(member), "a deny of agents.status.read blocks the listing")
	_, err = db.RevokeAgentPermission(member, agentd.PermAgentsStatusRead)
	require.NoError(t, err)
	require.True(t, sees(member))

	// Making the link one-way (deleting our outbound edge) ends it, with no
	// stored grant to clean up.
	rec = fedHuman(t, f, http.MethodDelete, "/v1/groups/"+g.Name+"/links/"+out.ID, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.False(t, sees(member), "the side that lost its outbound edge no longer sees the members")
	overrides, err = db.ListAgentPermissionOverrideRowsForConv(member)
	require.NoError(t, err)
	require.Empty(t, overrides)
}

// TestFederation_InboundLinkSharesMemberStatusWithTheLinkingPeer is the other
// half, on the node whose group is looked at: an inbound link shares that
// group's member status with the linking peer, without the operator
// sharing it, until the link or its visibility goes.
func TestFederation_InboundLinkSharesMemberStatusWithTheLinkingPeer(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	g := f.HaveGroup("counterslop")
	const alice = "link-alice-0000001"
	f.HaveConvWithTitle(alice, "alice")
	f.HaveMember(g.Name, alice)
	f.HaveAliveSession(alice, "link-alice-session", "tclaude-link-alice", f.TestCwd("work"))
	f.SetSessionStatus(alice, "working")
	aid, err := db.AgentIDForConv(alice)
	require.NoError(t, err)

	latest := func() *proto.CatalogGroup {
		agentd.FlushFederationOutboxForTest()
		es := p.envelopes(proto.KindCatalog)
		if len(es) == 0 {
			return nil
		}
		var c proto.CatalogPayload
		require.NoError(t, es[len(es)-1].DecodePayload(&c))
		for i := range c.Groups {
			if c.Groups[i].Name == g.Name {
				return &c.Groups[i]
			}
		}
		return nil
	}
	sharesStatus := func() bool {
		c := latest()
		if c == nil || !c.HasCap(proto.CapAgentStatus) {
			return false
		}
		for _, s := range c.AgentStatuses {
			if s.Agent == aid {
				return true
			}
		}
		return false
	}
	_, in := openTwoWayLink(t, fh, g.Name, nil)
	fedEventually(t, "the linked peer sees the group's member status", sharesStatus)

	setLinkMemberVisibility(t, f, g.Name, in.ID, false)
	fedEventually(t, "turned off on the inbound edge", func() bool { c := latest(); return c != nil && !c.HasCap(proto.CapAgentStatus) })
	setLinkMemberVisibility(t, f, g.Name, in.ID, true)
	fedEventually(t, "turned on again", sharesStatus)

	rec := fedHuman(t, f, http.MethodDelete, "/v1/groups/"+g.Name+"/links/"+in.ID, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	fedEventually(t, "deleting the inbound edge stops the share", func() bool { c := latest(); return c == nil || !c.HasCap(proto.CapAgentStatus) })
}

// TestFederation_LinkMemberStatusFollowsTheGroupsSharing: a link shows the
// group's members while the group is shared with the peer, as it carries
// messages only then.
func TestFederation_LinkMemberStatusFollowsTheGroupsSharing(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	bob := p.id.ID()
	linked, shared := f.HaveGroup("counterslop"), f.HaveGroup("shared")
	const alice, carol = "link-alice-0000001", "link-carol-0000001"
	for conv, group := range map[string]string{alice: linked.Name, carol: shared.Name} {
		f.HaveConvWithTitle(conv, conv)
		f.HaveMember(group, conv)
		f.HaveAliveSession(conv, conv+"-session", "tclaude-"+conv, f.TestCwd("work-"+group))
		f.SetSessionStatus(conv, "working")
	}
	openTwoWayLink(t, fh, linked.Name, nil)
	// told are the groups in the updates the peer was sent from the given one
	// on, and whether carol's status is among them.
	told := func(from int, status string) (groups map[string]bool, carols bool) {
		groups = map[string]bool{}
		for _, e := range p.envelopes(proto.KindAgentStatusUpdate)[from:] {
			var u proto.AgentStatusUpdatePayload
			require.NoError(t, e.DecodePayload(&u))
			for _, g := range u.Groups {
				groups[g.Name] = true
				carols = carols || g.Name == shared.Name && len(g.Statuses) == 1 && g.Statuses[0].Status == status
			}
		}
		return groups, carols
	}
	allows := func(group int64) bool { return agentd.FedPeerAllowsForTest(bob, group, agentd.PermAgentsStatusRead) }
	require.True(t, allows(linked.ID), "the link gives it")
	fedEventually(t, "the linked group's status is sent", func() bool { groups, _ := told(0, ""); return groups[linked.Name] })

	require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": bob}).Code)
	from := len(p.envelopes(proto.KindAgentStatusUpdate))
	require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": bob, "label": "bob"}).Code)
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: bob, Slug: agentd.PermAgentsStatusRead, Scope: db.FederationGroupScope(shared.ID)}))
	require.False(t, allows(linked.ID), "while it isn't shared")
	f.SetSessionStatus(alice, "idle")
	f.SetSessionStatus(carol, "idle")
	fedEventually(t, "the shared group's new status is sent", func() bool { _, ok := told(from, "idle"); return ok })
	groups, _ := told(from, "idle")
	require.Equal(t, map[string]bool{shared.Name: true}, groups, "only the shared group is in it")

	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: bob, Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(linked.ID)}))
	require.True(t, allows(linked.ID), "shared again, the link gives it again")
	setFedTrustLevel(t, fh, "unrestricted")
	require.True(t, allows(linked.ID))
}

// TestFederation_LinkCreatedWithoutMemberVisibility: the operator can opt
// out when creating the link; both of this node's halves stay off.
func TestFederation_LinkCreatedWithoutMemberVisibility(t *testing.T) {
	fh := newFedHarness(t)
	f := fh.f
	g := f.HaveGroup("counterslop")
	out, in := openTwoWayLink(t, fh, g.Name, map[string]any{"member_visibility": false})
	for _, id := range []string{out.ID, in.ID} {
		l, err := db.GetFederationGroupLink(id)
		require.NoError(t, err)
		require.True(t, l.MembersHidden, id)
	}
	rec := fedHuman(t, f, http.MethodGet, "/v1/groups/"+g.Name+"/links", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"member_visibility":false`)
}

// TestFederation_PeerProposedLinkSharesMembersOnlyWithOperatorConsent: a link
// the peer proposes into our group shares our members' status only if our
// operator accepted it. A delegated auto-accept (groups.link.accept)
// authorizes the edge alone; messaging over it still works.
func TestFederation_PeerProposedLinkSharesMembersOnlyWithOperatorConsent(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	auto, manual := f.HaveGroup("auto-ingress"), f.HaveGroup("manual-ingress")
	autoID, err := db.FederationGroupIdentity(auto.ID)
	require.NoError(t, err)
	manualID, err := db.FederationGroupIdentity(manual.ID)
	require.NoError(t, err)
	for _, g := range []int64{auto.ID, manual.ID} {
		require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g)}))
	}
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermGroupsLinkAccept, Scope: db.FederationGroupScope(auto.ID)}))
	item := func(gid, name string) proto.ProposalItem {
		return proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalGroupLink, Host: p.agentdID, GroupID: gid, GroupName: name, Source: p.id.ID(), SourceGroupID: linkRemoteGroup, SourceGroupName: "counterslop", Mode: db.LinkModeMembersToMembers, Status: "pending"}
	}
	autoItem, manualItem := item(autoID, auto.Name), item(manualID, manual.Name)
	proposal := proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: p.id.ID(), Author: p.id.ID(), Revision: 1, Deadline: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), Items: []proto.ProposalItem{autoItem, manualItem}}
	sendProposalControl(p, proto.KindPeerProposal, proposal)
	autoLink := "xlink_" + proposal.ID + "_" + autoItem.ID
	fedEventually(t, "the delegated ingress auto-applies", func() bool {
		l, _ := db.GetFederationGroupLink(autoLink)
		return l != nil && l.LocalState == "active"
	})
	require.Equal(t, xlinkFlags{members: "off", messaging: "on"}, groupXLinkFlags(t, f, auto.Name, autoLink),
		"a delegation authorizes the edge, not sharing who is in the group")

	rec := fedHuman(t, f, http.MethodPost, "/v1/federation/proposals/"+proposal.ID+"/decision", map[string]any{"revision": 1, "decision": "accept_items", "item_ids": []string{manualItem.ID}})
	require.Less(t, rec.Code, 300, rec.Body.String())
	manualLink := "xlink_" + proposal.ID + "_" + manualItem.ID
	fedEventually(t, "the operator's accept applies", func() bool {
		l, _ := db.GetFederationGroupLink(manualLink)
		return l != nil && l.LocalState == "active"
	})
	require.Equal(t, xlinkFlags{members: "on", messaging: "on"}, groupXLinkFlags(t, f, manual.Name, manualLink),
		"the operator accepted the link, and member visibility is on by default")
	require.Equal(t, "off", groupXLinkFlags(t, f, auto.Name, autoLink).members, "accepting another item does not share this one")
	require.True(t, linkChannelsOff(t, autoLink), "nor does a delegation open the chat channels")
	require.False(t, linkChannelsOff(t, manualLink))
}

// TestFederation_PeerCounterAddingAnInboundLinkDoesNotShareMembers: a counter
// keeps the proposal's origin, so consent is decided per item. An inbound
// edge the peer adds to our operator's proposal, auto-accepted through a
// groups.link.accept delegation, keeps our group's member status withheld.
func TestFederation_PeerCounterAddingAnInboundLinkDoesNotShareMembers(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	source, target := f.HaveGroup("our-source"), f.HaveGroup("delegated-target")
	targetID, err := db.FederationGroupIdentity(target.ID)
	require.NoError(t, err)
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(target.ID)}))
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermGroupsLinkAccept, Scope: db.FederationGroupScope(target.ID)}))
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: linkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept}}}})
	fedEventually(t, "catalog", func() bool { raw, _, _ := db.GetFederationCatalog(p.id.ID()); return strings.Contains(raw, linkRemoteGroup) })
	created := fedHuman(t, f, http.MethodPost, "/v1/groups/"+source.Name+"/links", map[string]any{"to_peer": "bob", "to_group_id": linkRemoteGroup, "mode": db.LinkModeMembersToMembers})
	require.Equal(t, http.StatusAccepted, created.Code, created.Body.String())
	var original proto.PeerProposalPayload
	fedEventually(t, "our proposal at the peer", func() bool {
		agentd.FlushFederationOutboxForTest()
		envs := p.envelopes(proto.KindPeerProposal)
		if len(envs) == 0 {
			return false
		}
		require.NoError(t, envs[len(envs)-1].DecodePayload(&original))
		return true
	})
	added := proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalGroupLink, Host: p.agentdID, GroupID: targetID, GroupName: target.Name, Source: p.id.ID(), SourceGroupID: linkRemoteGroup, SourceGroupName: "counterslop", Mode: db.LinkModeMembersToMembers, Status: "pending"}
	counter := original
	counter.Items = append(append([]proto.ProposalItem(nil), original.Items...), added)
	counter.Author, counter.Revision, counter.PreviousHash = p.id.ID(), 2, proposalDigest(t, original)
	sendProposalControl(p, proto.KindPeerProposal, counter)
	addedLink := "xlink_" + original.ID + "_" + added.ID
	fedEventually(t, "the peer-added inbound edge auto-applies", func() bool {
		l, _ := db.GetFederationGroupLink(addedLink)
		return l != nil && l.LocalState == "active"
	})
	require.Equal(t, xlinkFlags{members: "off", messaging: "on"}, groupXLinkFlags(t, f, target.Name, addedLink),
		"an edge the peer added under a delegation does not share our members")
	require.True(t, linkChannelsOff(t, addedLink))
}

func linkChannelsOff(t *testing.T, id string) bool {
	t.Helper()
	l, err := db.GetFederationGroupLink(id)
	require.NoError(t, err)
	require.NotNil(t, l)
	return l.ChannelsOff
}
