package agentd

import (
	"fmt"
	"log/slog"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Who makes or accepts a link to a group on another machine is told there that it opens chat
// channels too. The one message about older links (openChatMachines) doesn't know of it.

// linkChannelsNote says what l opens in the chat once it is active, for the page, and as note with
// the command to have it carry messages only. Both are "" when it opens nothing.
func linkChannelsNote(l *db.FederationGroupLink) (opens, note string) {
	if l.MessagingOff || l.ChannelsOff || !chatMachinesOn() {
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
	opens = fmt.Sprintf("Once the link is active, %s of “%s”, and you, can also read and post in the open chat channels of “%s” on %s, if that machine opens them.", who, g.Name, there, machine)
	if l.Direction == "in" {
		opens = fmt.Sprintf("Once the link is active, %s of “%s” on %s, and the operator there, can also read and post in the open chat channels of “%s”.", who, there, machine, g.Name)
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
	if l.LocalState == "pending" && l.Direction == "in" {
		l.ChannelsOff = false
	}
	return linkChannelsNote(l)
}

// tellOfAcceptedLinks puts into Messages which of the links that nobody here decided on open chat
// channels.
func tellOfAcceptedLinks(peer string, changes []db.ProposalLocalChange) {
	var lines []string
	for _, c := range changes {
		if c.Link == nil {
			continue
		}
		l, err := db.GetFederationGroupLink(c.Link.ID)
		if err != nil || l == nil {
			continue
		}
		if _, note := linkChannelsNote(l); note != "" {
			lines = append(lines, "- "+note)
		}
	}
	if len(lines) == 0 {
		return
	}
	machine := peer
	if p, err := db.GetFederationPeer(peer); err == nil && p != nil {
		machine = peerDisplay(p)
	}
	const from = "Federation"
	group, subject := db.FederationHumanGroup(peer), "A new link with "+machine+" opens chat channels"
	body := "A proposal of " + machine + " was accepted without you, as that machine is trusted without limits:\n\n" + strings.Join(noticeLines(lines), "\n")
	if _, err := db.InsertHumanMessage(&db.HumanMessage{FromTitle: from, GroupName: group, Subject: subject, Body: body}); err != nil {
		slog.Warn("links between machines: can't tell the operator of a new one", "peer", peer, "error", err)
		return
	}
	dispatchHumanMessageNotification("", from, group, subject, body)
}
