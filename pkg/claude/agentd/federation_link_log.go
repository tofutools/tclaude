package agentd

import (
	"log/slog"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Cross-node group link lifecycle logging. Every line carries stable keys so
// one link can be followed through both nodes' logs: a link's id
// (xlink_<proposal>_<item>) is the same on both nodes, and so is the
// proposal id. Lines never carry message bodies, notes or keys.

func logLink(msg string, args ...any) {
	slog.Info("federation link: "+msg, append(args, "module", "agentd")...)
}

// linkLogArgs are the stable keys of one link row.
func linkLogArgs(l *db.FederationGroupLink) []any {
	return []any{"link", l.ID, "proposal", l.ProposalID, "item", l.ItemID, "peer", l.Peer, "group_id", l.LocalGroupID, "remote_group", l.RemoteGroupName, "direction", l.Direction, "mode", l.Mode}
}

// proposalLinkItems summarizes a proposal's items for a log line: the link
// ids (shared by both nodes) and the kinds, without names or notes.
func proposalLogArgs(p proto.PeerProposalPayload, peer string) []any {
	links, shares := []string{}, 0
	for _, item := range p.Items {
		if item.Kind == proto.ProposalGroupLink {
			links = append(links, "xlink_"+p.ID+"_"+item.ID)
		} else {
			shares++
		}
	}
	return []any{"proposal", p.ID, "revision", p.Revision, "peer", peer, "links", links, "shares", shares}
}

// proposalLinkStates snapshots the local state of a proposal's link rows, to
// log what a decision changed.
func proposalLinkStates(p proto.PeerProposalPayload) map[string]string {
	out := map[string]string{}
	for _, item := range p.Items {
		if item.Kind != proto.ProposalGroupLink {
			continue
		}
		id := "xlink_" + p.ID + "_" + item.ID
		if l, err := db.GetFederationGroupLink(id); err == nil && l != nil {
			out[id] = l.LocalState + "/" + l.RemoteState
		}
	}
	return out
}

// logProposalLinkChanges logs every link of p whose local or remote state
// differs from before.
func logProposalLinkChanges(p proto.PeerProposalPayload, before map[string]string, reason string) {
	for _, item := range p.Items {
		if item.Kind != proto.ProposalGroupLink {
			continue
		}
		id := "xlink_" + p.ID + "_" + item.ID
		l, err := db.GetFederationGroupLink(id)
		if err != nil || l == nil {
			continue
		}
		now := l.LocalState + "/" + l.RemoteState
		if now == before[id] {
			continue
		}
		logLink("state change", append(linkLogArgs(l), "from", before[id], "to", now, "reason", reason)...)
	}
}
