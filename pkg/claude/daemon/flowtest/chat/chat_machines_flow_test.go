package chat_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// What a link between machines gives in the chat, on the machine that has the channel and on the
// one that asks: the open channels of the linked group, while everything about the link is on.
func TestChatMachines_WhatALinkGives(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	f, bob := fh.F, fh.Peer.Id.ID()
	flowtest.SetChatMachines(t, true, true)
	g := f.HaveGroup("counterslop")
	other := f.HaveGroup("not-linked")
	const member, owner, stranger = "chat-link-member-01", "chat-link-owner-001", "chat-link-stranger1"
	for _, conv := range []string{member, owner, stranger} {
		f.HaveConvWithTitle(conv, conv)
	}
	f.HaveMember(g.Name, member)
	f.HaveMember(other.Name, stranger)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, owner, "test"))
	out, in := flowtest.OpenTwoWayLink(t, fh, g.Name, nil)
	d, err := db.Open()
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := d.Exec(q, args...)
		require.NoError(t, err)
	}

	main, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	topic, err := db.CreateChatChannel(db.NewChatChannel{GroupID: g.ID, Name: "plans", CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	private, err := db.CreateChatChannel(db.NewChatChannel{GroupID: g.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	elsewhere, err := db.ChatMainChannel(other.ID)
	require.NoError(t, err)
	operator := db.ChatElsewhere{Machine: bob}.String()
	ann := db.ChatElsewhere{Machine: bob, Agent: "agt_ann"}.String()

	// from is what somebody of the other machine may do here.
	from := func(who, channel string) bool {
		t.Helper()
		read, post := chat.ChatRightsOfElsewhereForTest(t, who, channel)
		require.Equal(t, read, post, "a link gives both")
		return read
	}
	for _, who := range []string{operator, ann} {
		assert.True(t, from(who, main.ID))
		assert.True(t, from(who, topic.ID))
		assert.False(t, from(who, private.ID), "a private channel")
		assert.False(t, from(who, elsewhere.ID), "a group without a link")
	}
	for _, who := range []string{"", db.ChatOperator, "agt_ann", "peer:" + bob + "x"} {
		assert.False(t, from(who, main.ID), "%q", who)
	}
	// to is what somebody here may do over there.
	to := func(conv, slug string) bool {
		t.Helper()
		return agentd.ChatLinkToMachineForTest(t, conv, slug, bob, flowtest.LinkRemoteGroup)
	}
	both := func(conv string) bool { return to(conv, agentd.PermChatRead) && to(conv, agentd.PermChatPost) }
	assert.True(t, both(""), "the operator")
	assert.True(t, both(member))
	assert.False(t, to(stranger, agentd.PermChatRead))
	assert.False(t, agentd.ChatLinkToMachineForTest(t, member, agentd.PermChatRead, bob, "another group"))

	// Whatever is off about the link's half here ends it, and comes back with it.
	flags := map[string]string{
		"messages only":             "channels_off = 1",
		"no messages":               "messaging_off = 1",
		"revoked here":              "local_state = 'revoked'",
		"not answered":              "local_state = 'pending'",
		"revoked there":             "remote_state = 'revoked'",
		"not known from over there": "remote_state = 'unknown'",
		"deleted":                   "local_state = 'deleted'",
	}
	for what, set := range flags {
		exec(`UPDATE federation_group_links SET `+set+` WHERE id = ?`, in.ID)
		assert.False(t, from(operator, main.ID) || from(ann, main.ID), "in: %s", what)
		assert.True(t, both(member), "in: %s: the other direction is its own", what)
		exec(`UPDATE federation_group_links SET local_state = 'active', remote_state = 'active', channels_off = 0, messaging_off = 0 WHERE id = ?`, in.ID)
		exec(`UPDATE federation_group_links SET `+set+` WHERE id = ?`, out.ID)
		assert.False(t, to("", agentd.PermChatRead) || to(member, agentd.PermChatRead), "out: %s", what)
		assert.True(t, from(ann, main.ID), "out: %s: the other direction is its own", what)
		exec(`UPDATE federation_group_links SET local_state = 'active', remote_state = 'active', channels_off = 0, messaging_off = 0 WHERE id = ?`, out.ID)
	}
	assert.True(t, from(ann, main.ID) && both(member))

	// Unrestricted trust is no link.
	exec(`UPDATE federation_peers SET trust_level = 'unrestricted' WHERE instance_id = ?`, bob)
	assert.False(t, from(operator, elsewhere.ID) || from(ann, elsewhere.ID) || from(operator, private.ID))
	exec(`UPDATE federation_peers SET trust_level = 'restricted' WHERE instance_id = ?`, bob)

	// The machine's agents can be shut out, its operator not with them.
	require.NoError(t, db.SetFederationPeerAgentViews(bob, db.FederationPeerAgentViewsDeny))
	assert.False(t, from(ann, main.ID))
	assert.True(t, from(operator, main.ID))
	require.NoError(t, db.SetFederationPeerAgentViews(bob, db.FederationPeerAgentViewsAllow))

	// Only the owners, by the link's mode.
	exec(`UPDATE federation_group_links SET mode = 'owners->members' WHERE id = ?`, out.ID)
	assert.False(t, to(member, agentd.PermChatRead))
	assert.True(t, both(owner))
	exec(`UPDATE federation_group_links SET mode = 'members->members' WHERE id = ?`, out.ID)

	// A deny here holds over a link, one of reading for both.
	deny := func(slug, verb string) {
		t.Helper()
		rec := flowtest.PostPermissionScope(t, f, verb, map[string]any{"target": member, "slug": slug})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body)
	}
	deny(agentd.PermChatPost, "deny")
	assert.True(t, to(member, agentd.PermChatRead))
	assert.False(t, to(member, agentd.PermChatPost))
	deny(agentd.PermChatPost, "revoke")
	deny(agentd.PermChatRead, "deny")
	assert.False(t, to(member, agentd.PermChatRead) || to(member, agentd.PermChatPost))
	deny(agentd.PermChatRead, "revoke")
	assert.True(t, both(member))

	// Not across machines, or no chat at all.
	for _, on := range [][2]bool{{true, false}, {false, true}, {false, false}} {
		flowtest.SetChatMachines(t, on[0], on[1])
		assert.False(t, from(operator, main.ID) || from(ann, main.ID) || to("", agentd.PermChatRead) || to(member, agentd.PermChatRead), "%v", on)
	}
	flowtest.SetChatMachines(t, true, true)

	// An archived group.
	exec(`UPDATE agent_groups SET archived_at = 1 WHERE id = ?`, g.ID)
	assert.False(t, from(operator, main.ID) || from(ann, topic.ID) || to("", agentd.PermChatRead) || to(member, agentd.PermChatRead))
	exec(`UPDATE agent_groups SET archived_at = NULL WHERE id = ?`, g.ID)

	_, err = db.UntrustFederationPeer(bob)
	require.NoError(t, err)
	assert.False(t, from(operator, main.ID) || from(ann, main.ID), "a machine that is not linked any more")
	assert.False(t, to("", agentd.PermChatRead) || to(member, agentd.PermChatRead), "nor to it")
}

// The switch at a link between machines: shown and taken only while the chat is used across them.
func TestChatMachines_TheSwitchAtALink(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	f := fh.F
	g := f.HaveGroup("counterslop")
	flowtest.SetChatMachines(t, true, true)
	_, in := flowtest.OpenTwoWayLink(t, fh, g.Name, nil)
	path := "/v1/groups/" + g.Name + "/links"
	shown := func() any {
		t.Helper()
		var rows []map[string]any
		testharness.DecodeJSON(t, flowtest.FedHuman(t, f, http.MethodGet, path, nil), &rows)
		for _, r := range rows {
			if r["id"] == in.ID {
				return r["channels"]
			}
		}
		t.Fatal("the link is not listed")
		return nil
	}
	set := func(on bool) int {
		return flowtest.FedHuman(t, f, http.MethodPatch, path+"/"+in.ID, map[string]any{"channels": on}).Code
	}
	assert.Equal(t, true, shown())
	assert.Equal(t, http.StatusOK, set(false))
	assert.Equal(t, false, shown())
	assert.Equal(t, flowtest.XlinkFlags{Members: "on", Messaging: "on"}, flowtest.GroupXLinkFlags(t, f, g.Name, in.ID), "the others stay")
	assert.Equal(t, http.StatusOK, set(true))
	flowtest.SetChatMachines(t, false, true)
	assert.Nil(t, shown())
	assert.Equal(t, http.StatusBadRequest, set(false))
}

// Whoever of the two proposed a link first, it opens channels here when the operator agreed to it
// as it is: by a counter of their own, or by accepting one of the other machine.
func TestChatMachines_ALinkThatWasNegotiated(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	f, p := fh.F, fh.Peer
	flowtest.SetChatMachines(t, true, true)
	g := f.HaveGroup("negotiated")
	gid, err := db.FederationGroupIdentity(g.ID)
	require.NoError(t, err)
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.Id.ID(), Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}))
	flowtest.SendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: flowtest.LinkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept}}}})
	flowtest.FedEventually(t, "catalog", func() bool {
		raw, _, _ := db.GetFederationCatalog(p.Id.ID())
		return strings.Contains(raw, flowtest.LinkRemoteGroup)
	})
	into := func(mode string) proto.ProposalItem {
		return proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalGroupLink, Host: p.AgentdID, GroupID: gid, GroupName: g.Name,
			Source: p.Id.ID(), SourceGroupID: flowtest.LinkRemoteGroup, SourceGroupName: "counterslop", Mode: mode, Status: "pending"}
	}
	decide := func(t *testing.T, id string, body map[string]any) {
		t.Helper()
		rec := flowtest.FedHuman(t, f, http.MethodPost, "/v1/federation/proposals/"+id+"/decision", body)
		require.Less(t, rec.Code, 300, rec.Body.String())
	}
	active := func(t *testing.T, id string) {
		t.Helper()
		flowtest.FedEventually(t, "the link is active here", func() bool {
			l, _ := db.GetFederationGroupLink(id)
			return l != nil && l.LocalState == "active"
		})
	}

	t.Run("our operator counters", func(t *testing.T) {
		item := into(db.LinkModeMembersToMembers)
		first := proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: p.Id.ID(), Author: p.Id.ID(), Revision: 1, Deadline: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), Items: []proto.ProposalItem{item}}
		link := "xlink_" + first.ID + "_" + item.ID
		flowtest.SendProposalControl(p, proto.KindPeerProposal, first)
		flowtest.FedEventually(t, "the proposal is here", func() bool { l, _ := db.GetFederationGroupLink(link); return l != nil })
		require.True(t, flowtest.LinkChannelsOff(t, link), "nobody here agreed yet")
		item.Mode = db.LinkModeOwnersToMembers
		decide(t, first.ID, map[string]any{"revision": 1, "decision": "counter", "items": []proto.ProposalItem{item}})
		var next proto.PeerProposalPayload
		flowtest.FedEventually(t, "our counter at the peer", func() bool {
			agentd.FlushFederationOutboxForTest()
			for _, env := range p.Envelopes(proto.KindPeerProposal) {
				var got proto.PeerProposalPayload // a new one each time: a field that is left out would stay
				if env.DecodePayload(&got) == nil && got.ID == first.ID && got.Revision == 2 {
					next = got
					return true
				}
			}
			return false
		})
		id := flowtest.SendProposalControl(p, proto.KindPeerProposalDecision, proto.PeerProposalDecisionPayload{ID: next.ID, Revision: 2, RevisionHash: flowtest.ProposalDigest(t, next), Decision: "accept", ItemIDs: []string{item.ID}, AppliedIDs: []string{item.ID}})
		require.Equal(t, proto.AckAccepted, flowtest.FedAckOf(t, p, id).Status)
		active(t, link)
		assert.False(t, flowtest.LinkChannelsOff(t, link))
	})

	t.Run("the other machine counters", func(t *testing.T) {
		source := f.HaveGroup("our-side")
		rec := flowtest.FedHuman(t, f, http.MethodPost, "/v1/groups/"+source.Name+"/links", map[string]any{"to_peer": "bob", "to_group_id": flowtest.LinkRemoteGroup, "mode": db.LinkModeMembersToMembers})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		var ours proto.PeerProposalPayload
		flowtest.FedEventually(t, "our proposal at the peer", func() bool {
			agentd.FlushFederationOutboxForTest()
			for _, env := range p.Envelopes(proto.KindPeerProposal) {
				var got proto.PeerProposalPayload // a new one each time: a field that is left out would stay
				if env.DecodePayload(&got) == nil && got.Origin == p.AgentdID && got.Revision == 1 {
					ours = got
					return true
				}
			}
			return false
		})
		added := into(db.LinkModeMembersToMembers)
		counter := ours
		counter.Items = append(append([]proto.ProposalItem(nil), ours.Items...), added)
		counter.Author, counter.Revision, counter.PreviousHash = p.Id.ID(), 2, flowtest.ProposalDigest(t, ours)
		flowtest.SendProposalControl(p, proto.KindPeerProposal, counter)
		link := "xlink_" + ours.ID + "_" + added.ID
		flowtest.FedEventually(t, "the counter is here", func() bool { l, _ := db.GetFederationGroupLink(link); return l != nil })
		require.True(t, flowtest.LinkChannelsOff(t, link), "nobody here agreed yet")
		var ids []string
		for _, item := range counter.Items {
			ids = append(ids, item.ID)
		}
		decide(t, ours.ID, map[string]any{"revision": 2, "decision": "accept", "item_ids": ids})
		active(t, link)
		assert.False(t, flowtest.LinkChannelsOff(t, link))
	})
}
