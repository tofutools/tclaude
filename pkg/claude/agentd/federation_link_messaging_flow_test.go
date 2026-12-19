package agentd_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testharness"
)

func setLinkMessaging(t *testing.T, f *testharness.Flow, group, id string, on bool) {
	t.Helper()
	rec := fedHuman(t, f, http.MethodPatch, "/v1/groups/"+group+"/links/"+id, map[string]any{"messaging": on})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// TestFederation_LinkMessagingCanBeTurnedOff: a link's messaging is a
// node-local flag, on by default. Off, a send across the link is refused
// with a reason naming the link, why-can-i-message says the same, member
// visibility keeps its own flag, an explicit message.direct grant still
// works, and turning it back on restores the link's own authority. Off on
// the inbound edge, the peer's mail over it is refused.
func TestFederation_LinkMessagingCanBeTurnedOff(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	g := f.HaveGroup("counterslop")
	const member = "link-sender-000001"
	f.HaveConvWithTitle(member, "link-sender")
	f.HaveMember(g.Name, member)
	out, in := openTwoWayLink(t, fh, g.Name, nil)
	const to = "group:counterslop@bob"
	send := func() int {
		rec := postMessage(t, f, member, map[string]any{"to": to, "body": "hello over the link"})
		return rec.Code
	}
	canMessage := func() map[string]any {
		rec := fedHuman(t, f, http.MethodGet, "/v1/can-message?from="+member+"&to="+url.QueryEscape(to), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var why map[string]any
		testharness.DecodeJSON(t, rec, &why)
		return why
	}
	require.Equal(t, http.StatusOK, send(), "messaging is on by default")
	require.Equal(t, true, canMessage()["allowed"])

	setLinkMessaging(t, f, g.Name, out.ID, false)
	rec := postMessage(t, f, member, map[string]any{"to": to, "body": "refused"})
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "link_messaging_off")
	require.Contains(t, rec.Body.String(), out.ID)
	why := canMessage()
	require.Equal(t, false, why["allowed"])
	require.Contains(t, why["message"], "messaging turned off")
	require.Contains(t, why["message"], out.ID)
	require.Equal(t, "on", groupXLinkFlags(t, f, g.Name, out.ID).members, "member visibility follows its own flag")
	require.Equal(t, "off", groupXLinkFlags(t, f, g.Name, out.ID).messaging)

	// An explicit grant is its own authority, where the peer exports mail
	// for the group; the refusal still names the link until one is held.
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: linkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept, proto.CapMail}}}})
	rec = postMessage(t, f, member, map[string]any{"to": to, "body": "still refused"})
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	grant := postPermissionScope(t, f, "grant", map[string]any{"target": member, "slug": agentd.PermMessageDirect, "scope": map[string]any{"peer": []string{p.id.ID() + "/counterslop"}}})
	require.Equal(t, http.StatusOK, grant.Code, grant.Body)
	fedEventually(t, "message.direct works with link messaging off, once the mail-capable catalog lands", func() bool { return send() == http.StatusOK })
	revoke := postPermissionScope(t, f, "revoke", map[string]any{"target": member, "slug": agentd.PermMessageDirect})
	require.Equal(t, http.StatusOK, revoke.Code, revoke.Body)
	require.Equal(t, http.StatusForbidden, send())

	setLinkMessaging(t, f, g.Name, out.ID, true)
	require.Equal(t, http.StatusOK, send(), "turning messaging back on restores the link's authority")
	require.Equal(t, true, canMessage()["allowed"])

	// The inbound edge: this node refuses the peer's mail over it.
	setLinkMessaging(t, f, g.Name, in.ID, false)
	link, err := db.GetFederationGroupLink(in.ID)
	require.NoError(t, err)
	gid, err := db.FederationGroupIdentity(g.ID)
	require.NoError(t, err)
	inbound := func(body string) string {
		env := p.envelope(proto.KindGroupMail, proto.Endpoint{}, proto.GroupMailPayload{Group: g.Name, Link: &proto.GroupLinkMailAuthority{ProposalID: link.ProposalID, ItemID: link.ItemID, SourceGroupID: linkRemoteGroup, GroupID: gid}, Body: body})
		p.send(env)
		return fedAckOf(t, p, env.ID).Status
	}
	require.NotEqual(t, proto.AckAccepted, inbound("refused inbound"))
	setLinkMessaging(t, f, g.Name, in.ID, true)
	require.Equal(t, proto.AckAccepted, inbound("accepted inbound"))
	// With our half off, an explicit export of the group with mail still
	// admits the peer's mail, link authority attached or not.
	setLinkMessaging(t, f, g.Name, in.ID, false)
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermMessageDirect, Scope: db.FederationGroupScope(g.ID)}))
	require.Equal(t, proto.AckAccepted, inbound("accepted under the export grant"))
}

type xlinkFlags struct{ members, messaging string }

func groupXLinkFlags(t *testing.T, f *testharness.Flow, group, id string) xlinkFlags {
	t.Helper()
	rec := fedHuman(t, f, http.MethodGet, "/v1/groups/"+group+"/links", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rows []struct {
		ID               any   `json:"id"`
		MemberVisibility *bool `json:"member_visibility"`
		Messaging        *bool `json:"messaging"`
	}
	testharness.DecodeJSON(t, rec, &rows)
	onOff := func(v *bool) string {
		require.NotNil(t, v)
		if *v {
			return "on"
		}
		return "off"
	}
	for _, r := range rows {
		if r.ID == id {
			return xlinkFlags{onOff(r.MemberVisibility), onOff(r.Messaging)}
		}
	}
	t.Fatalf("link %s not listed", id)
	return xlinkFlags{}
}
