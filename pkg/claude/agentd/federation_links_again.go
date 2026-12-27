package agentd

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// linkAgain is a link between a group here and one on another machine that carried nothing, as the
// machine wasn't trusted or the group wasn't shared with it, and carries something again.
type linkAgain struct {
	ID          string `json:"id"`
	Machine     string `json:"machine"`
	Group       string `json:"group"`
	RemoteGroup string `json:"remote_group"`
	Direction   string `json:"direction"` // "in": from there into the group here
	Messages    bool   `json:"messages"`
	Channels    bool   `json:"channels"`
}

// restingLinks are the ids of the links that only wait for trust in their machine or for the
// sharing of their group. Take it before a change that may bring either back, and ask it for
// again() after the change, so that whoever made the change is told.
type restingLinks map[string]bool

func linksRestingNow() restingLinks {
	resting := restingLinks{}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		slog.Warn("links between machines: can't tell which come back", "error", err)
		return resting
	}
	for i := range links {
		carries, err := linkCarries(&links[i])
		if err == nil && (carries.Why == linkUntrusted || carries.Why == linkUnshared) {
			resting[links[i].ID] = true
		}
	}
	return resting
}

// again lists those of the links that carry something now.
func (resting restingLinks) again() []linkAgain {
	if len(resting) == 0 {
		return nil
	}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		slog.Warn("links between machines: can't tell which came back", "error", err)
		return nil
	}
	var out []linkAgain
	for i := range links {
		l := &links[i]
		if !resting[l.ID] {
			continue
		}
		carries, err := linkCarries(linkOnceTold(l))
		if err != nil || !carries.Messages {
			continue
		}
		peer, _ := db.GetFederationPeer(l.Peer)
		g, _ := db.GetAgentGroupByID(l.LocalGroupID)
		if peer == nil || g == nil {
			continue
		}
		out = append(out, linkAgain{ID: l.ID, Machine: peerDisplay(peer), Group: g.Name, RemoteGroup: proto.SafeName(l.RemoteGroupName, false),
			Direction: l.Direction, Messages: carries.Messages, Channels: carries.Channels})
	}
	return out
}

// tell puts the links that came back into Messages, for a change that nobody sees the answer of.
// what says what happened, given the machine's name.
func (resting restingLinks) tell(peer string, what func(machine string) string) {
	links := resting.again()
	if len(links) == 0 {
		return
	}
	lines := make([]string, 0, len(links))
	for _, l := range links {
		way := fmt.Sprintf("“%s” into “%s” on %s", l.Group, l.RemoteGroup, l.Machine)
		open := "that group's open chat channels"
		if l.Direction == "in" {
			way = fmt.Sprintf("“%s” on %s into “%s”", l.RemoteGroup, l.Machine, l.Group)
			open = fmt.Sprintf("the open chat channels of “%s”", l.Group)
		}
		carries := "messages only"
		if l.Channels {
			carries = "messages, and " + open
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", way, carries))
	}
	machine := links[0].Machine
	subject := "Old links with " + machine + " work again"
	body := fmt.Sprintf("%s, and these links between groups carry something again:\n\n%s\n\nTo change or remove one: Groups, the group's Links.",
		what(machine), strings.Join(noticeLines(lines), "\n"))
	const from = "Federation"
	group := db.FederationHumanGroup(peer)
	if _, err := db.InsertHumanMessage(&db.HumanMessage{FromTitle: from, GroupName: group, Subject: subject, Body: body}); err != nil {
		slog.Warn("links between machines: can't tell the operator what came back", "peer", peer, "error", err)
		return
	}
	dispatchHumanMessageNotification("", from, group, subject, body)
}
