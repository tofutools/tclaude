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

// These tests follow one two-way cross-node group link through its whole
// lifecycle, once from each end. The daemon under test plays one node and
// the scripted peer plays the other, speaking the real signed protocol, so
// each side's half of the handshake runs through production code.

type xlinkRow struct {
	ID          string `json:"id"`
	Peer        string `json:"peer"`
	Direction   string `json:"direction"`
	LocalState  string `json:"local_state"`
	RemoteState string `json:"remote_state"`
}

// groupXLinks lists a group's links to other nodes as the operator sees them.
func groupXLinks(t *testing.T, f *testharness.Flow, group string) map[string]xlinkRow {
	t.Helper()
	rec := fedHuman(t, f, http.MethodGet, "/v1/groups/"+group+"/links", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rows []xlinkRow
	testharness.DecodeJSON(t, rec, &rows)
	out := map[string]xlinkRow{}
	for _, r := range rows {
		if strings.HasPrefix(r.ID, "xlink_") {
			out[r.Direction] = r
		}
	}
	return out
}

// sharedWithPeer reports whether the operator's federation status lists a
// visibility share of group with the peer (the Access / sharing list).
func sharedWithPeer(t *testing.T, f *testharness.Flow, peer, group string) bool {
	t.Helper()
	rec := fedHuman(t, f, http.MethodGet, "/v1/federation/status", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var v struct {
		PeerGrants []db.FederationPeerGrant `json:"peer_grants"`
	}
	testharness.DecodeJSON(t, rec, &v)
	for _, g := range v.PeerGrants {
		if g.Peer == peer && g.Slug == agentd.PermGroupsVisibilityRead && g.Scope == "group="+group {
			return true
		}
	}
	return false
}

func lastProposalDecision(t *testing.T, p *fedPeer, id string) *proto.PeerProposalDecisionPayload {
	t.Helper()
	agentd.FlushFederationOutboxForTest()
	var out *proto.PeerProposalDecisionPayload
	for _, env := range p.envelopes(proto.KindPeerProposalDecision) {
		var d proto.PeerProposalDecisionPayload
		require.NoError(t, env.DecodePayload(&d))
		if d.ID == id {
			out = &d
		}
	}
	return out
}

// TestFederation_TwoWayLinkFromHereOpensBothDirections is the initiating
// node (the operator's "B"): it asks for a two-way link to a group on the
// peer, the peer accepts every item, and both directions must open here,
// the inbound one included.
func TestFederation_TwoWayLinkFromHereOpensBothDirections(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	g := f.HaveGroup("counterslop")
	f.HaveConvWithTitle("xlink-member-000001", "member")
	f.HaveMember(g.Name, "xlink-member-000001")
	remote := "grp_77777777777777777777777777777777"
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: remote, Name: "counterslop", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept}}}})
	fedEventually(t, "link capable catalog", func() bool { raw, _, _ := db.GetFederationCatalog(p.id.ID()); return strings.Contains(raw, remote) })

	rec := fedHuman(t, f, http.MethodPost, "/v1/groups/"+g.Name+"/links", map[string]any{"to_peer": "bob", "to_group_id": remote, "mode": db.LinkModeMembersToMembers, "bidir": true})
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

	// The peer trusts us fully and accepts every item, applying its own
	// halves of both edges (the share, if any, is ours to apply).
	all, applied := []string{}, []string{}
	for _, item := range proposal.Items {
		all = append(all, item.ID)
		if item.Kind == proto.ProposalGroupLink {
			applied = append(applied, item.ID)
		}
	}
	decision := proto.PeerProposalDecisionPayload{ID: proposal.ID, Revision: 1, RevisionHash: proposalDigest(t, proposal), Decision: "accept", ItemIDs: all, AppliedIDs: applied}
	id := sendProposalControl(p, proto.KindPeerProposalDecision, decision)
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, id).Status, "the peer's acceptance must apply here")

	fedEventually(t, "both directions active on the initiator", func() bool {
		links := groupXLinks(t, f, g.Name)
		return links["out"].LocalState == "active" && links["out"].RemoteState == "active" &&
			links["in"].LocalState == "active" && links["in"].RemoteState == "active"
	})
	// Our receipt tells the peer both of our halves, and our share of the
	// group the inbound edge delivers into, are applied.
	fedEventually(t, "receipt back to the peer", func() bool {
		d := lastProposalDecision(t, p, proposal.ID)
		return d != nil && len(d.AppliedIDs) == len(proposal.Items)
	})
	require.Len(t, proposal.Items, 3, "a two-way request shares our group for the inbound edge")
	require.True(t, sharedWithPeer(t, f, p.id.ID(), g.Name), "the share made for the inbound edge is listed")

	// The peer can deliver over the inbound edge: it sees our group now.
	in := groupXLinks(t, f, g.Name)["in"]
	link, err := db.GetFederationGroupLink(in.ID)
	require.NoError(t, err)
	gid, err := db.FederationGroupIdentity(g.ID)
	require.NoError(t, err)
	mail := p.envelope(proto.KindGroupMail, proto.Endpoint{}, proto.GroupMailPayload{Group: g.Name, Link: &proto.GroupLinkMailAuthority{ProposalID: link.ProposalID, ItemID: link.ItemID, SourceGroupID: remote, GroupID: gid}, Body: "over the inbound edge"})
	p.send(mail)
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, mail.ID).Status)

	// Deleting here removes the edge and tells the peer.
	out := groupXLinks(t, f, g.Name)["out"]
	rec = fedHuman(t, f, http.MethodDelete, "/v1/groups/"+g.Name+"/links/"+out.ID, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	_, listed := groupXLinks(t, f, g.Name)["out"]
	require.False(t, listed, "a deleted link must not stay listed")
	require.True(t, sharedWithPeer(t, f, p.id.ID(), g.Name), "the inbound edge still needs the share")
	fedEventually(t, "revoke sent to the peer", func() bool {
		agentd.FlushFederationOutboxForTest()
		for _, env := range p.envelopes(proto.KindGroupLinkRevoke) {
			var rv proto.GroupLinkRevokePayload
			require.NoError(t, env.DecodePayload(&rv))
			if "xlink_"+rv.ProposalID+"_"+rv.ItemID == out.ID {
				return true
			}
		}
		return false
	})

	// The peer deleting its half removes ours too.
	revoke := p.envelope(proto.KindGroupLinkRevoke, proto.Endpoint{}, proto.GroupLinkRevokePayload{ProposalID: link.ProposalID, ItemID: link.ItemID})
	revoke.From.Agent, revoke.From.Name = "", "operator"
	p.send(revoke)
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, revoke.ID).Status)
	require.Empty(t, groupXLinks(t, f, g.Name), "a link the peer deleted must not stay listed")
	require.False(t, sharedWithPeer(t, f, p.id.ID(), g.Name), "the share made only for the link goes with it")

	// A replayed acceptance never brings a deleted link back.
	fedAckOf(t, p, sendProposalControl(p, proto.KindPeerProposalDecision, decision))
	require.Empty(t, groupXLinks(t, f, g.Name))
}

// twoWayOfferFromPeer is the proposal a current initiator sends for a
// two-way link from the peer's group to ours: both edges plus the share of
// the peer's group that the reverse edge needs.
func twoWayOfferFromPeer(p *fedPeer, ours, oursName string) proto.PeerProposalPayload {
	theirs := "grp_88888888888888888888888888888888"
	toUs := proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalGroupLink, Host: p.agentdID, GroupID: ours, GroupName: oursName, Source: p.id.ID(), SourceGroupID: theirs, SourceGroupName: "theirs", Mode: db.LinkModeMembersToMembers, Status: "pending"}
	toThem := proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalGroupLink, Host: p.id.ID(), GroupID: theirs, GroupName: "theirs", Source: p.agentdID, SourceGroupID: ours, SourceGroupName: oursName, Mode: db.LinkModeMembersToMembers, Status: "pending"}
	share := proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalShareVisibility, Host: p.id.ID(), GroupID: theirs, GroupName: "theirs", Status: "pending"}
	return proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: p.id.ID(), Author: p.id.ID(), Revision: 1, Deadline: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), Items: []proto.ProposalItem{toUs, toThem, share}}
}

func accessRequestFor(t *testing.T, f *testharness.Flow, id string) bool {
	t.Helper()
	rec := fedHuman(t, f, http.MethodGet, "/v1/federation/proposals/"+id, nil)
	if rec.Code == http.StatusNotFound {
		return false // not received yet
	}
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var view struct {
		Awaiting string `json:"awaiting"`
	}
	testharness.DecodeJSON(t, rec, &view)
	return view.Awaiting == "us"
}

// TestFederation_TwoWayLinkToHereUnrestrictedAutoAccepts is the receiving
// node (the operator's "A"): a peer with unrestricted trust may already
// link our groups itself, so its two-way request opens both directions
// without asking the operator.
func TestFederation_TwoWayLinkToHereUnrestrictedAutoAccepts(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	setFedTrustLevel(t, fh, db.FederationTrustUnrestricted)
	g := f.HaveGroup("counterslop")
	gid, err := db.FederationGroupIdentity(g.ID)
	require.NoError(t, err)
	proposal := twoWayOfferFromPeer(p, gid, g.Name)
	sendProposalControl(p, proto.KindPeerProposal, proposal)

	fedEventually(t, "both directions applied without a prompt", func() bool {
		links := groupXLinks(t, f, g.Name)
		return links["out"].LocalState == "active" && links["in"].LocalState == "active"
	})
	require.False(t, accessRequestFor(t, f, proposal.ID), "an unrestricted peer's link must not wait for the operator")
	var d *proto.PeerProposalDecisionPayload
	fedEventually(t, "acceptance sent to the initiator", func() bool {
		d = lastProposalDecision(t, p, proposal.ID)
		return d != nil
	})
	require.Equal(t, "accept", d.Decision)
	require.Len(t, d.ItemIDs, len(proposal.Items))
	require.Len(t, d.AppliedIDs, 2, "both edges are applied here; the share is the peer's")

	// The initiator's receipt completes both edges.
	receipt := *d
	receipt.AppliedIDs = []string{proposal.Items[0].ID, proposal.Items[1].ID, proposal.Items[2].ID}
	id := sendProposalControl(p, proto.KindPeerProposalDecision, receipt)
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, id).Status)
	links := groupXLinks(t, f, g.Name)
	require.Equal(t, "active", links["out"].RemoteState)
	require.Equal(t, "active", links["in"].RemoteState)
	require.False(t, linkChannelsOff(t, links["in"].ID), "it could open the chat channels itself")
}

// TestFederation_TwoWayLinkToHereRestrictedPromptsOnce is the same request
// from a restricted peer: the operator decides once, and that acceptance
// reaches the initiator covering both edges.
func TestFederation_TwoWayLinkToHereRestrictedPromptsOnce(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	g := f.HaveGroup("counterslop")
	gid, err := db.FederationGroupIdentity(g.ID)
	require.NoError(t, err)
	// The initiator could only pick our group because we share it.
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}))
	proposal := twoWayOfferFromPeer(p, gid, g.Name)
	sendProposalControl(p, proto.KindPeerProposal, proposal)
	fedEventually(t, "operator prompted", func() bool { return accessRequestFor(t, f, proposal.ID) })
	links := groupXLinks(t, f, g.Name)
	require.Equal(t, "pending", links["out"].LocalState)
	require.Equal(t, "pending", links["in"].LocalState)

	ids := []string{proposal.Items[0].ID, proposal.Items[1].ID, proposal.Items[2].ID}
	rec := fedHuman(t, f, http.MethodPost, "/v1/federation/proposals/"+proposal.ID+"/decision", map[string]any{"revision": 1, "decision": "accept", "item_ids": ids})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	links = groupXLinks(t, f, g.Name)
	require.Equal(t, "active", links["out"].LocalState)
	require.Equal(t, "active", links["in"].LocalState)
	var d *proto.PeerProposalDecisionPayload
	fedEventually(t, "acceptance sent to the initiator", func() bool {
		d = lastProposalDecision(t, p, proposal.ID)
		return d != nil
	})
	require.ElementsMatch(t, ids, d.ItemIDs)
}

// TestFederation_RevokedLinkCanBeDeleted: a link that ended up revoked (here
// a withdrawn request) is still listed until the operator deletes it, and
// deleting it removes it.
func TestFederation_RevokedLinkCanBeDeleted(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	g := f.HaveGroup("withdrawn-link")
	remote := "grp_99999999999999999999999999999999"
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: remote, Name: "remote", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept}}}})
	fedEventually(t, "link capable catalog", func() bool { raw, _, _ := db.GetFederationCatalog(p.id.ID()); return strings.Contains(raw, remote) })
	rec := fedHuman(t, f, http.MethodPost, "/v1/groups/"+g.Name+"/links", map[string]any{"to_peer": "bob", "to_group_id": remote})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	out := groupXLinks(t, f, g.Name)["out"]
	link, err := db.GetFederationGroupLink(out.ID)
	require.NoError(t, err)
	rec = fedHuman(t, f, http.MethodPost, "/v1/federation/proposals/"+link.ProposalID+"/decision", map[string]any{"revision": 1, "decision": "withdraw"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "revoked", groupXLinks(t, f, g.Name)["out"].LocalState)

	rec = fedHuman(t, f, http.MethodDelete, "/v1/groups/"+g.Name+"/links/"+out.ID, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Empty(t, groupXLinks(t, f, g.Name), "deleting a revoked link removes it")
	rec = fedHuman(t, f, http.MethodDelete, "/v1/groups/"+g.Name+"/links/"+out.ID, nil)
	require.Equal(t, http.StatusNotFound, rec.Code, "a deleted link is gone")
}

// TestFederation_TwoWayLinkKeepsEarlierShare: a group already shared with
// the peer is not re-shared by a two-way request, and deleting the link
// leaves that earlier share alone.
func TestFederation_TwoWayLinkKeepsEarlierShare(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	g := f.HaveGroup("already-shared")
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}))
	remote := "grp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: remote, Name: "remote", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept}}}})
	fedEventually(t, "link capable catalog", func() bool { raw, _, _ := db.GetFederationCatalog(p.id.ID()); return strings.Contains(raw, remote) })
	rec := fedHuman(t, f, http.MethodPost, "/v1/groups/"+g.Name+"/links", map[string]any{"to_peer": "bob", "to_group_id": remote, "bidir": true})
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
	require.Len(t, proposal.Items, 2, "an already shared group is not shared again")
	ids := []string{proposal.Items[0].ID, proposal.Items[1].ID}
	decision := proto.PeerProposalDecisionPayload{ID: proposal.ID, Revision: 1, RevisionHash: proposalDigest(t, proposal), Decision: "accept", ItemIDs: ids, AppliedIDs: ids}
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, sendProposalControl(p, proto.KindPeerProposalDecision, decision)).Status)
	in := groupXLinks(t, f, g.Name)["in"]
	require.Equal(t, "active", in.LocalState)
	rec = fedHuman(t, f, http.MethodDelete, "/v1/groups/"+g.Name+"/links/"+in.ID, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.True(t, sharedWithPeer(t, f, p.id.ID(), g.Name), "a share that predates the link stays")
}
