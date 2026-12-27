package agentd

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// A cross-node group link lets its members see the linked group's members:
// seeing who is on the other side is how an agent finds the one to message,
// since names collide across nodes and roles may be unset. The visibility is
// derived from the link, never stored as a grant, so it covers agents spawned
// later, follows the link's direction and mode, and is gone the moment the
// link is deleted or one direction of it is. Each node holds its own half,
// and a link's MembersHidden turns that half off:
//
//   - On the node the link sends from (an "out" link), each member who may
//     send over it holds agents.status.read scoped peer=<peer>/<group> for
//     the linked group: linkDerivedStatusRead. An explicit deny of the slug
//     still wins.
//   - On the node the link sends into (an "in" link), the linking peer holds
//     agents.status.read for the group the link delivers into, while that
//     group is shared with it: linkDerivedPeerStatusShare.
//
// It is exactly what a manual agents.status.read grant scoped to the group
// gives: read-only member visibility (names, roles, agent ids, runtime status
// with task links and numeric context, and the group's process view), and
// nothing more: no transcripts, terminals or control.

// linkDerivedStatusRead returns the active outbound link that gives conv
// read-only visibility of the remote group the action names, or nil.
func linkDerivedStatusRead(convID, perm string, actx ActionContext) *db.FederationGroupLink {
	if perm != PermAgentsStatusRead || actx.RemotePeer == "" || actx.RemoteGroup == "" {
		return nil
	}
	// The action names the group as the peer's catalog does; the link holds
	// its opaque ID, which survives a rename and is never reused, so match
	// on that (as link mail does).
	cat, _, err := fedCatalogFor(actx.RemotePeer)
	if err != nil || cat == nil {
		return nil
	}
	remoteID := ""
	for _, g := range cat.Groups {
		if g.Name == actx.RemoteGroup {
			remoteID = g.ID
		}
	}
	if remoteID == "" {
		return nil
	}
	for _, l := range linkDerivedStatusReads(convID) {
		if l.Peer == actx.RemotePeer && l.RemoteGroupID == remoteID {
			return l
		}
	}
	return nil
}

// linkDerivedStatusReads lists every active outbound link that gives conv
// member visibility of its remote group.
func linkDerivedStatusReads(convID string) []*db.FederationGroupLink {
	if convID == "" {
		return nil
	}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return nil
	}
	var out []*db.FederationGroupLink
	for i := range links {
		if !links[i].MembersHidden && linkSenderMember(convID, links[i]) {
			out = append(out, &links[i])
		}
	}
	return out
}

// linkProvenance is the permissions listing's provenance for a slug held
// through links: "link:<link>; <link> [peer=<inst>/<group>, ...]".
func linkProvenance(links []*db.FederationGroupLink) string {
	names := make([]string, 0, len(links))
	scope := PermissionScope{}
	for _, l := range links {
		names = append(names, linkDerivedSource(l))
		scope[ScopeDimPeer] = append(scope[ScopeDimPeer], l.Peer+"/"+l.RemoteGroupName)
	}
	return "link:" + strings.Join(names, "; ") + " [" + permissionScopeDisplay(scope) + "]"
}

// linkSenderMember is groupLinkSenderAllowed without its messaging deny: the
// link is live and outbound, and conv may send over it under its mode.
func linkSenderMember(conv string, l db.FederationGroupLink) bool {
	if l.LocalState != "active" || l.RemoteState != "active" || l.Direction != "out" {
		return false
	}
	g, err := db.GetAgentGroupByID(l.LocalGroupID)
	if err != nil || g == nil || g.IsArchived() {
		return false
	}
	if l.Mode == db.LinkModeOwnersToMembers {
		owner, err := db.IsAgentGroupOwner(g.ID, conv)
		return err == nil && owner
	}
	member, err := db.FindMemberInGroup(g.ID, conv)
	return err == nil && member != nil
}

// linkDerivedPeerStatusShare reports whether an active inbound link from
// peer into groupID shares the group's member status with that peer. The
// caller asks whether the group is shared with it.
func linkDerivedPeerStatusShare(peer string, groupID int64) bool {
	links, err := db.ListFederationGroupLinks(groupID)
	if err != nil {
		return false
	}
	for _, l := range links {
		if l.Peer == peer && l.Direction == "in" && l.LocalState == "active" && l.RemoteState == "active" && !l.MembersHidden {
			return true
		}
	}
	return false
}

// linkDerivedSource names a derived grant's link for permission listings and
// refusals: "link <id>: <local> -> <remote>@<peer>".
func linkDerivedSource(l *db.FederationGroupLink) string {
	local := ""
	if g, _ := db.GetAgentGroupByID(l.LocalGroupID); g != nil {
		local = g.Name
	}
	peer := l.Peer
	if p, _ := db.GetFederationPeer(l.Peer); p != nil {
		peer = peerDisplay(p)
	}
	return "link " + l.ID + ": " + local + " -> " + l.RemoteGroupName + "@" + peer
}
