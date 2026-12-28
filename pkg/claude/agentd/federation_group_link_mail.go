package agentd

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

func groupLinkSenderAllowed(r *http.Request, conv string, l db.FederationGroupLink) bool {
	if l.Direction != "out" {
		return false
	}
	g, err := db.GetAgentGroupByID(l.LocalGroupID)
	// A link that carries no messages authorizes no send. Explicit grants are checked elsewhere,
	// and the trust in the machine by whoever sends.
	if err != nil || !carriageOf(&l, core.LinkReach{Trusted: true, Group: g != nil && !g.IsArchived()}).Messages {
		return false
	}
	if conv == "" {
		return true
	}
	// A direct deny suppresses structural link authority as for local links.
	actx := ActionContext{RemotePeer: l.Peer, RemoteGroup: l.RemoteGroupName}
	if resolvePermissionVerdictForAction(r, conv, PermMessageDirect, actx).denies(conv, actx) {
		return false
	}
	if l.Mode == db.LinkModeOwnersToMembers {
		owner, err := db.IsAgentGroupOwner(g.ID, conv)
		return err == nil && owner
	}
	member, err := db.FindMemberInGroup(g.ID, conv)
	return err == nil && member != nil
}
func outboundGroupLink(r *http.Request, conv, peer, remoteID string) *db.FederationGroupLink {
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return nil
	}
	for _, l := range links {
		if l.Peer == peer && l.RemoteGroupID == remoteID && groupLinkSenderAllowed(r, conv, l) {
			return &l
		}
	}
	return nil
}
func linkMailAuthority(l *db.FederationGroupLink) (*proto.GroupLinkMailAuthority, error) {
	source, err := db.FederationGroupIdentity(l.LocalGroupID)
	if err != nil {
		return nil, err
	}
	return &proto.GroupLinkMailAuthority{ProposalID: l.ProposalID, ItemID: l.ItemID, SourceGroupID: source, GroupID: l.RemoteGroupID}, nil
}
func inboundGroupLink(peer string, a *proto.GroupLinkMailAuthority) *db.AgentGroup {
	if a == nil {
		return nil
	}
	l, err := db.GetFederationGroupLink("xlink_" + a.ProposalID + "_" + a.ItemID)
	if err != nil || l == nil || l.Peer != peer || l.Direction != "in" || l.RemoteGroupID != a.SourceGroupID {
		return nil
	}
	g, err := db.FederationGroupByIdentity(a.GroupID)
	if err != nil || g == nil || g.ID != l.LocalGroupID {
		return nil
	}
	if carries, err := linkCarries(l); err != nil || !carries.Messages {
		return nil
	}
	return g
}
func groupLinkMailCurrent(row db.FederationOutboxRow) bool {
	// Unbound mail keeps the existing permission path unchanged.
	d, err := db.Open()
	if err != nil {
		return false
	}
	var id string
	err = d.QueryRow(`SELECT link_id FROM federation_link_mail WHERE envelope_id=?`, row.EnvelopeID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return true // Existing mail without a link binding keeps its authority.
	}
	if err != nil {
		return false
	}
	l, err := db.GetFederationGroupLink(id)
	return err == nil && l != nil && l.Peer == row.ToInstance && groupLinkSenderAllowed(nil, row.FromConv, *l)
}
func groupLinkByRemoteName(r *http.Request, conv string, peer *db.FederationPeer, name string) *db.FederationGroupLink {
	cat, _, err := fedCatalogFor(peer.InstanceID)
	if err != nil || cat == nil {
		return nil
	}
	for _, g := range cat.Groups {
		if strings.EqualFold(g.Name, name) {
			return outboundGroupLink(r, conv, peer.InstanceID, g.ID)
		}
	}
	return nil
}

func remoteLinkJSON(groupID int64, dir string, names map[int64]string) []linkJSON {
	out := []linkJSON{}
	links, err := db.ListFederationGroupLinks(groupID)
	if err != nil {
		return out
	}
	grants := newFedGrantResolver()
	for _, l := range links {
		if dir != "" && dir != "both" && dir != l.Direction {
			continue
		}
		peer, _ := db.GetFederationPeer(l.Peer)
		label := l.Peer
		if peer != nil {
			label = peerDisplay(peer)
		}
		from, to := names[l.LocalGroupID], l.RemoteGroupName+"@"+label
		if l.Direction == "in" {
			from, to = to, from
		}
		visible, messaging := !l.MembersHidden, !l.MessagingOff
		out = append(out, linkJSON{Messaging: &messaging, ID: l.ID, From: from, To: to, Mode: l.Mode, CreatedAt: l.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"), Peer: l.Peer, Direction: l.Direction, LocalState: l.LocalState, RemoteState: l.RemoteState, MemberVisibility: &visible, Channels: core.RemoteLinkChannelsShown(&l), Rests: linkRests(&l, peer, names[l.LocalGroupID], grants)})
	}
	return out
}

func handleCanMessageFederated(w http.ResponseWriter, r *http.Request, conv, to string) bool {
	if group, peer, ok := splitFederatedGroup(to); ok {
		if l := groupLinkByRemoteName(r, conv, peer, group); l != nil {
			g, _ := db.GetAgentGroupByID(l.LocalGroupID)
			via := ""
			if g != nil {
				via = g.Name
			}
			writeJSON(w, 200, canMessageResp{Allowed: true, Reason: "via-peer-link", ViaGroup: via, LinkID: l.ID, Message: "Exact directed link; peer rechecks live ingress at delivery"})
			return true
		}
		cat, _, err := fedCatalogFor(peer.InstanceID)
		if err == nil && cat != nil {
			for _, g := range cat.Groups {
				if strings.EqualFold(g.Name, group) && g.HasCap(proto.CapMail) {
					if allowed, _, _ := permissionAllowsAction(r, conv, PermMessageDirect, ActionContext{RemotePeer: peer.InstanceID, RemoteGroup: g.Name}); allowed {
						writeJSON(w, 200, canMessageResp{Allowed: true, Reason: "peer-grant", ViaGroup: g.Name})
						return true
					}
				}
			}
		}
		writeJSON(w, 200, canMessageResp{Allowed: false, Message: "No peer-scoped mail grant or active directed link reaches this peer group" + linkMessagingOffNote(conv, peer, group)})
		return true
	}
	if !isFederatedAddress(to) {
		return false
	}
	target, err := resolveFederatedTarget(conv, to)
	if err != nil {
		writeJSON(w, 200, canMessageResp{Allowed: false, Message: err.Error()})
		return true
	}
	for _, group := range target.remoteGroup {
		if l := groupLinkByRemoteName(r, conv, target.peer, group); l != nil {
			g, _ := db.GetAgentGroupByID(l.LocalGroupID)
			via := ""
			if g != nil {
				via = g.Name
			}
			writeJSON(w, 200, canMessageResp{Allowed: true, Reason: "via-peer-link", ViaGroup: via, LinkID: l.ID})
			return true
		}
		if allowed, _, _ := permissionAllowsAction(r, conv, PermMessageDirect, ActionContext{RemotePeer: target.peer.InstanceID, RemoteGroup: group}); allowed {
			writeJSON(w, 200, canMessageResp{Allowed: true, Reason: "peer-grant", ViaGroup: group})
			return true
		}
	}
	note := ""
	for _, group := range target.remoteGroup {
		if note = linkMessagingOffNote(conv, target.peer, group); note != "" {
			break
		}
	}
	writeJSON(w, 200, canMessageResp{Allowed: false, Message: "No peer-scoped mail grant or active directed link reaches this target" + note})
	return true
}

// messagingOffLink returns the active outbound link that would carry conv's
// mail to the peer's group but has messaging turned off on this node, or nil.
func messagingOffLink(conv string, peer *db.FederationPeer, group string) *db.FederationGroupLink {
	if peer == nil {
		return nil
	}
	cat, _, err := fedCatalogFor(peer.InstanceID)
	if err != nil || cat == nil {
		return nil
	}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return nil
	}
	for _, g := range cat.Groups {
		if !strings.EqualFold(g.Name, group) {
			continue
		}
		for i := range links {
			l := links[i]
			if l.Peer != peer.InstanceID || l.RemoteGroupID != g.ID || !l.MessagingOff {
				continue
			}
			l.MessagingOff = false
			if groupLinkSenderAllowed(nil, conv, l) {
				return &links[i]
			}
		}
	}
	return nil
}

// linkMessagingOffNote is the refusal's pointer at a link that would carry
// the message but has messaging turned off on this node, or "".
func linkMessagingOffNote(conv string, peer *db.FederationPeer, group string) string {
	l := messagingOffLink(conv, peer, group)
	if l == nil {
		return ""
	}
	local := ""
	if g, _ := db.GetAgentGroupByID(l.LocalGroupID); g != nil {
		local = g.Name
	}
	return fmt.Sprintf(". Link %s (%s -> %s@%s) has messaging turned off on this node; the operator can turn it on with: tclaude agent groups link set %s %s --messaging on",
		l.ID, local, l.RemoteGroupName, peerDisplay(peer), local, l.ID)
}
