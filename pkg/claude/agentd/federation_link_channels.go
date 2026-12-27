package agentd

import (
	"fmt"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Who makes or accepts a link to a group on another machine is told there that it opens chat
// channels too, and so gets no message of it (tellOfLinkChannels).

// linkChannelsLater ends what a link between machines opens with what it covers and doesn't do yet.
// Nobody is told of the link again when that comes.
const linkChannelsLater = "and from a later version on open and send files there, react, and mark as done the threads that they began or are asked in"

// linkChannelsNote says what l opens in the chat once it is active, for the page, and as note with
// the command to have it carry messages only. Both are "" when it opens nothing.
func linkChannelsNote(l *db.FederationGroupLink) (opens, note string) {
	over := l.LocalState != "" && l.LocalState != "pending" && l.LocalState != "active"
	if l.MessagingOff || l.ChannelsOff || over || !chatMachinesOn() {
		return "", ""
	}
	g, err := db.GetAgentGroupByID(l.LocalGroupID)
	if err != nil || g == nil {
		return "", ""
	}
	machine := l.Peer
	if peer, err := db.GetFederationPeer(l.Peer); err == nil && peer != nil {
		machine = peerDisplay(peer)
	}
	who := "the agents"
	if l.Mode == db.LinkModeOwnersToMembers {
		who = "the owners"
	}
	there := proto.SafeName(l.RemoteGroupName, false)
	opens = fmt.Sprintf("Once the link is active, %s of “%s”, and you, can also read all of the open chat channels of “%s” on %s and post there, %s, if that machine opens them.", who, g.Name, there, machine, linkChannelsLater)
	if l.Direction == "in" {
		whom, err := linkLetsIn(l, machine)
		if err != nil {
			return "", ""
		}
		opens = fmt.Sprintf("Once the link is active, %s, can also read all of the open chat channels of “%s” and post there, %s.", whom, g.Name, linkChannelsLater)
	}
	return opens, fmt.Sprintf("%s For messages only: tclaude agent groups link set %s %s --channels off", opens, clcommon.ShellQuoteArg(g.Name), l.ID)
}

// proposedLinkChannelsNote is linkChannelsNote for an item of a proposal. One into a group here
// that is still to be decided is as it will be when the operator accepts it (openChannelsOnAccept).
func proposedLinkChannelsNote(proposalID, itemID string) (opens, note string) {
	l, err := db.GetFederationGroupLink("xlink_" + proposalID + "_" + itemID)
	if err != nil || l == nil {
		return "", ""
	}
	if l.LocalState == "pending" && l.Direction == "in" && !l.ChannelsTold {
		l.ChannelsOff = false
	}
	return linkChannelsNote(l)
}

// shownLinkChannels are the links of a proposal of which its view says now that they open channels.
func shownLinkChannels(p proto.PeerProposalPayload) (ids []string) {
	for _, item := range p.Items {
		if _, note := proposedLinkChannelsNote(p.ID, item.ID); note != "" {
			ids = append(ids, "xlink_"+p.ID+"_"+item.ID)
		}
	}
	return ids
}

// linkChannelsRead stores that the operator read there what these links open. If that fails they
// get the message as well.
func linkChannelsRead(ids []string) {
	if len(ids) == 0 {
		return
	}
	if _, err := db.TellOfLinkChannels(ids, nil); err != nil {
		logLink("could not store that the operator knows what the links open", "links", ids, "error", err)
	}
}
