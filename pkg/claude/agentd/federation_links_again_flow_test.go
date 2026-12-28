package agentd_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// cameBack is each link of an answer's links_again, "in" or "out", and whether its channels are open.
func cameBack(t *testing.T, rec *httptest.ResponseRecorder) map[string]bool {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var answer struct {
		Links []struct {
			Machine, Group, Direction string
			RemoteGroup               string `json:"remote_group"`
			Messages, Channels        bool
		} `json:"links_again"`
	}
	testharness.DecodeJSON(t, rec, &answer)
	out := map[string]bool{}
	for _, l := range answer.Links {
		assert.Equal(t, []any{"bob", "web", "counterslop", true}, []any{l.Machine, l.Group, l.RemoteGroup, l.Messages})
		out[l.Direction] = l.Channels
	}
	return out
}

// toldOfLinks are the messages to the operator on links that came back, newest first.
func toldOfLinks(t *testing.T) []string {
	t.Helper()
	all, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, db.MaxHumanMessagesPage)
	require.NoError(t, err)
	var out []string
	for _, m := range all {
		if m.FromTitle == "Federation" {
			out = append(out, m.Subject+"\n"+m.Body)
		}
	}
	return out
}

// Whoever brings back the trust in a machine or the sharing of a group reads in the answer which
// old links work again with that, and nobody reads of one that did all along.
func TestFederation_AChangeSaysWhichLinksItBringsBack(t *testing.T) {
	fh := newFedHarness(t)
	f, bob := fh.F, fh.Peer.Id.ID()
	setChatMachines(t, true, true)
	f.HaveGroup("web")
	fedPool(t, fh, "rigs", false)
	post := func(path string, body map[string]any) *httptest.ResponseRecorder {
		return fedHuman(t, f, http.MethodPost, "/v1/federation/"+path, body)
	}
	unshare := func() {
		t.Helper()
		require.Equal(t, http.StatusOK, post("peers/untrust", map[string]any{"instance": bob}).Code)
		// Trusted anew: the preview named the links, so the answer doesn't.
		require.Empty(t, cameBack(t, post("peers/trust", map[string]any{"instance": bob, "label": "bob"})))
	}
	share := map[string]any{"peer": "bob", "slug": agentd.PermGroupsVisibilityRead, "scope": "group=web"}
	openTwoWayLink(t, fh, "web", nil)
	require.Empty(t, cameBack(t, post("grants", map[string]any{"peer": "bob", "slug": agentd.PermMessageDirect, "scope": "group=web"})), "they work all along")

	unshare()
	in := map[string]bool{"in": true}
	assert.Equal(t, in, cameBack(t, post("grants", share)))
	assert.Empty(t, cameBack(t, post("grants", share)), "once")

	unshare()
	assert.Equal(t, in, cameBack(t, post("peers/trust", map[string]any{"instance": bob, "label": "bob", "level": "unrestricted", "confirm_fingerprint": proto.Fingerprint(fh.Peer.Id.Pub)})), "raised")

	unshare()
	share["peer"] = "group:rigs"
	assert.Empty(t, cameBack(t, post("grants", share)), "bob isn't in the pool")
	assert.Equal(t, in, cameBack(t, post("nodes/groups/rigs/members", map[string]any{"peer": "bob"})))

	unshare()
	p := fedNodeProfile(t, fh, "rig", db.FederationNodeProfileSpec{Pools: []string{"rigs"}})
	apply := map[string]any{"peer": "bob"}
	rec := post("profiles/rig/apply", apply)
	var plan db.FederationNodeProfilePlan
	testharness.DecodeJSON(t, rec, &plan)
	require.Equal(t, p.ID, plan.Profile.ID)
	assert.Empty(t, cameBack(t, post("profiles/rig/apply", apply)), "a preview changes nothing")
	apply["apply"], apply["preview_token"] = true, plan.Token
	assert.Equal(t, in, cameBack(t, post("profiles/rig/apply", apply)))
	assert.Empty(t, toldOfLinks(t), "the answers say it, so no message does")
}

// Where nobody sees an answer, a message says it.
func TestFederation_AMessageSaysWhichLinksCameBack(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.F, fh.Peer
	bob := p.Id.ID()
	setChatMachines(t, true, true)
	web, shared := f.HaveGroup("web"), f.HaveGroup("shared")
	openTwoWayLink(t, fh, "web", nil)
	require.Empty(t, toldOfLinks(t), "new links aren't old ones")
	bearer := fedEnrollmentToken(t, fh)
	unshare := func() {
		t.Helper()
		require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": bob}).Code)
	}
	trust := func() {
		t.Helper()
		require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": bob, "label": "bob", "no_default_profile": true}).Code)
	}
	told := func(n int) string {
		t.Helper()
		fedEventually(t, "the message", func() bool { return len(toldOfLinks(t)) == n })
		return toldOfLinks(t)[0]
	}

	unshare()
	req := fedEnrollmentMessage(t, p, proto.KindEnrollRequest, "", proto.EnrollmentRequest{Token: bearer})
	p.Send(req)
	require.True(t, fedEnrollmentResult(t, p, req.ID).Accepted)
	node := "node-" + bob
	assert.Equal(t, "Old links with "+node+" work again\n"+node+" enrolled again with a token, and these links between groups carry something again:\n\n- “web” into “counterslop” on "+node+": messages, and that group's open chat channels\n\nTo change or remove one: Groups, the group's Links.", told(1))

	unshare()
	trust()
	webID, err := db.FederationGroupIdentity(web.ID)
	require.NoError(t, err)
	item := proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalShareVisibility, Host: p.AgentdID, GroupID: webID, GroupName: "web", Status: "pending"}
	proposal := proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: bob, Author: bob, Revision: 1, Deadline: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), Items: []proto.ProposalItem{item}}
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, sendProposalControl(p, proto.KindPeerProposal, proposal)).Status)
	rec := fedHuman(t, f, http.MethodPost, "/v1/federation/proposals/"+proposal.ID+"/decision", map[string]any{"revision": 1, "decision": "accept", "item_ids": []string{item.ID}})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	in := "- “counterslop” on bob into “web”: messages, and the open chat channels of “web”"
	said := told(2)
	assert.Contains(t, said, "You accepted a proposal of bob, and these links")
	assert.Contains(t, said, in)

	unshare()
	trust()
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: bob, Slug: agentd.PermGroupsRosterRead, Scope: db.FederationGroupScope(shared.ID)}))
	rec = testharness.Serve(agentd.PeerViewHandler(bob), testharness.JSONRequest(t, http.MethodPost, "/api/peer-access-requests", map[string]any{"permission": agentd.PermMessageDirect}))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var row db.FederationPeerAccessRequest
	testharness.DecodeJSON(t, rec, &row)
	require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/access-requests/"+row.ID+"/decision", map[string]any{"decision": "approve"}).Code)
	said = told(3)
	assert.Contains(t, said, "An access request of bob was approved, and these links")
	assert.Contains(t, said, in)

	unshare()
	trust()
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true})
	fedEventually(t, "a proposal of ours", func() bool {
		return fedHuman(t, f, http.MethodPost, "/v1/federation/proposals", map[string]any{"peer": "bob", "items": []map[string]any{{"kind": proto.ProposalShareVisibility, "host": "us", "group_id": "web"}}}).Code == http.StatusAccepted
	})
	var ours proto.PeerProposalPayload
	fedEventually(t, "it is there", func() bool {
		agentd.FlushFederationOutboxForTest()
		all := p.Envelopes(proto.KindPeerProposal)
		ours = proto.PeerProposalPayload{}
		require.NoError(t, all[len(all)-1].DecodePayload(&ours))
		return len(ours.Items) == 1 && ours.Items[0].Kind == proto.ProposalShareVisibility
	})
	accept := proto.PeerProposalDecisionPayload{ID: ours.ID, Revision: 1, RevisionHash: proposalDigest(t, ours), Decision: "accept", ItemIDs: []string{ours.Items[0].ID}}
	require.Equal(t, proto.AckAccepted, fedAckOf(t, p, sendProposalControl(p, proto.KindPeerProposalDecision, accept)).Status)
	said = told(4)
	assert.Contains(t, said, "bob accepted a proposal of yours, and these links")
	assert.Contains(t, said, in)
}
