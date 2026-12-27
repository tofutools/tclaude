package agentd

import (
	"fmt"
	"slices"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// linkReach is what a link needs beside its own settings to carry something.
type linkReach struct {
	trusted bool // the other machine is
	group   bool // the group here is there, and not archived
	shared  bool // that group is visible to the machine; only a link into it needs that
	chat    bool // the chat is used across machines
}

// linkCarriage is what this machine's half of a link carries, and if nothing, why: one of the
// words below.
type linkCarriage struct {
	Messages bool   `json:"messages"`
	Channels bool   `json:"channels"` // the open chat channels of the group that it leads to
	Why      string `json:"why,omitempty"`
}

const (
	linkNotActive   = "not_active"  // not decided here, or taken back
	linkUnconfirmed = "unconfirmed" // the other machine hasn't said that it is active there
	linkUntrusted   = "untrusted"
	linkNoGroup     = "no_group" // the group here is archived or gone
	linkUnshared    = "unshared" // the group here isn't shared with the machine
	linkOff         = "off"      // its messages are turned off here
)

// carriageOf decides what a link carries. Those who let mail and chat through ask it
// (groupLinkSenderAllowed, inboundGroupLink, chatLinkOpens, chatLinkToMachine), and so do all who
// tell the operator of a link.
func carriageOf(l *db.FederationGroupLink, r linkReach) linkCarriage {
	why := ""
	switch {
	case l.LocalState != "active":
		why = linkNotActive
	case l.RemoteState == "revoked":
		why = linkNotActive
	case !r.trusted:
		why = linkUntrusted
	case !r.group:
		why = linkNoGroup
	case l.Direction == "in" && !r.shared:
		why = linkUnshared
	case l.RemoteState != "active":
		why = linkUnconfirmed
	case l.MessagingOff:
		why = linkOff
	}
	if why != "" {
		return linkCarriage{Why: why}
	}
	return linkCarriage{Messages: true, Channels: r.chat && !l.ChannelsOff && l.ChannelsTold}
}

// linkCarries is what a link carries now.
func linkCarries(l *db.FederationGroupLink) (linkCarriage, error) {
	peer, err := db.GetFederationPeer(l.Peer)
	if err != nil {
		return linkCarriage{}, err
	}
	g, err := db.GetAgentGroupByID(l.LocalGroupID)
	if err != nil {
		return linkCarriage{}, err
	}
	return carriageOf(l, linkReach{trusted: peer != nil, group: g != nil && !g.IsArchived(), shared: fedPeerGroupVisible(l.Peer, l.LocalGroupID), chat: chatMachinesOn()}), nil
}

// linkOnceTold is the link as it is once the operator was told of it, which is what they are told.
func linkOnceTold(l *db.FederationGroupLink) *db.FederationGroupLink {
	once := *l
	once.ChannelsTold = true
	return &once
}

// linkRests is why a link that both sides agreed to carries nothing now, for a list that shows its
// states and settings anyway: "" when it carries something, or when those say it. grants is for
// one pass over a list.
func linkRests(l *db.FederationGroupLink, peer *db.FederationPeer, group string, grants *fedGrantResolver) string {
	machine := l.Peer
	if peer != nil {
		machine = peerDisplay(peer)
	}
	if group == "" {
		group = "the group here"
	}
	shared := grants.allows(l.Peer, l.LocalGroupID, "") // reads the group too
	g := grants.groups[l.LocalGroupID]
	switch carriageOf(l, linkReach{trusted: peer != nil, group: g != nil && !g.IsArchived(), shared: shared}).Why {
	case linkUntrusted:
		return machine + " isn't trusted"
	case linkNoGroup:
		return group + " is archived"
	case linkUnshared:
		return group + " isn't shared with " + machine
	}
	return ""
}

// linkStanding is a link with a machine whose trust is about to change, and what it will carry at
// either level. A link keeps its settings when the trust is lowered, and it outlasts the trust,
// so whoever changes the trust is told of it.
type linkStanding struct {
	ID           string       `json:"id"`
	Group        string       `json:"group"`
	RemoteGroup  string       `json:"remote_group"`
	Direction    string       `json:"direction"` // "in": from there into the group here
	Restricted   linkCarriage `json:"restricted"`
	Unrestricted linkCarriage `json:"unrestricted"`
}

// linksStanding lists the links with a machine, trusted or not, that are not taken back.
// plan is that of a profile that comes with the trust, or nil.
func linksStanding(peer string, plan *db.FederationNodeProfilePlan) ([]linkStanding, error) {
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return nil, err
	}
	grants, err := grantsAfter(peer, plan)
	if err != nil {
		return nil, err
	}
	chat := chatMachinesOn()
	out := []linkStanding{}
	for i := range links {
		l := linkOnceTold(&links[i])
		if l.Peer != peer {
			continue
		}
		g, err := db.GetAgentGroupByID(l.LocalGroupID)
		if err != nil {
			return nil, err
		}
		if g == nil || g.IsArchived() {
			continue
		}
		reach := linkReach{trusted: true, group: true, shared: true, chat: chat}
		unrestricted := carriageOf(l, reach)
		if unrestricted.Why == linkNotActive {
			continue
		}
		reach.shared = fedExplicitGroupGrant(grants, g.ID, "") != nil
		out = append(out, linkStanding{ID: l.ID, Group: g.Name, RemoteGroup: proto.SafeName(l.RemoteGroupName, false), Direction: l.Direction,
			Restricted: carriageOf(l, reach), Unrestricted: unrestricted})
	}
	return out, nil
}

// grantsAfter is what a machine is granted once the plan of a profile is applied to it; without a
// plan, what it is granted now. A plan also takes away what an earlier profile gave.
func grantsAfter(peer string, plan *db.FederationNodeProfilePlan) ([]db.FederationPeerGrant, error) {
	now, err := db.ListEffectiveFederationPeerGrants(peer)
	if err != nil || plan == nil {
		return now, err
	}
	changed := map[string]bool{}
	out := []db.FederationPeerGrant{}
	for _, c := range plan.Changes {
		changed[c.Item] = true
		if g, ok := c.After.(db.FederationPeerGrant); ok {
			out = append(out, g)
		}
		if in, _ := c.After.(bool); in {
			for _, pool := range plan.Pools {
				if c.Item == "pool/"+pool.ID {
					out = append(out, pool.Grants...)
				}
			}
		}
	}
	for _, g := range now {
		from := "grant/" + g.Slug + "\n" + g.Scope
		if g.PoolID != "" {
			from = "pool/" + g.PoolID
		}
		if !changed[from] {
			out = append(out, g)
		}
	}
	return out, nil
}

// machineLinksNoticeMost is how many links a part of the notice names.
const machineLinksNoticeMost = 10

func noticeLines(lines []string) []string {
	more := len(lines) - machineLinksNoticeMost
	if more <= 0 {
		return lines
	}
	return append(slices.Clone(lines[:machineLinksNoticeMost]), fmt.Sprintf("- and %d more, in Groups", more))
}

// linkLetsIn says who can come over a link into a group here, by machine's name.
func linkLetsIn(l *db.FederationGroupLink, machine string) (string, error) {
	there := proto.SafeName(l.RemoteGroupName, false)
	// Its agents can be shut out as a whole (chatLinkIntoGroup).
	if policy, err := db.GetFederationPeerAgentViews(l.Peer); err != nil {
		return "", err
	} else if policy != db.FederationPeerAgentViewsAllow {
		return fmt.Sprintf("the operator of %s, by the link from “%s”", machine, there), nil
	}
	who := "the agents"
	if l.Mode == db.LinkModeOwnersToMembers {
		who = "the owners"
	}
	return fmt.Sprintf("%s of “%s” on %s, and the operator there", who, there, machine), nil
}

// machineLinksNotice is the text that tells the operator which of the links with other machines
// open chat channels that they don't know of, opens their ids. The first one also says which don't
// and why. It is made while they are still closed (tellOfLinkChannels).
func machineLinksNotice(links []db.FederationGroupLink) (subject, body string, opens []string, err error) {
	first := !slices.ContainsFunc(links, func(l db.FederationGroupLink) bool { return l.ChannelsTold })
	var in, out, rest, stay []string
	example, best := "", 0
	for i := range links {
		if links[i].ChannelsTold {
			continue
		}
		l := linkOnceTold(&links[i])
		peer, err := db.GetFederationPeer(l.Peer)
		if err != nil {
			return "", "", nil, err
		}
		g, err := db.GetAgentGroupByID(l.LocalGroupID)
		if err != nil {
			return "", "", nil, err
		}
		if peer == nil || g == nil || g.IsArchived() {
			continue
		}
		carries, err := linkCarries(l)
		if err != nil {
			return "", "", nil, err
		}
		machine, there := peerDisplay(peer), proto.SafeName(l.RemoteGroupName, false)
		who := "the agents"
		if l.Mode == db.LinkModeOwnersToMembers {
			who = "the owners"
		}
		way := fmt.Sprintf("“%s” into “%s” on %s", g.Name, there, machine)
		if l.Direction == "in" {
			way = fmt.Sprintf("“%s” on %s into “%s”", there, machine, g.Name)
		}
		if carries.Channels {
			opens = append(opens, l.ID)
		} else if !first {
			continue
		}
		switch {
		case carries.Channels && l.Direction == "in":
			whom, err := linkLetsIn(l, machine)
			if err != nil {
				return "", "", nil, err
			}
			in = append(in, fmt.Sprintf("- “%s”: %s", g.Name, whom))
		case carries.Channels:
			out = append(out, fmt.Sprintf("- “%s” on %s: %s of “%s”, and you", there, machine, who, g.Name))
		case carries.Why == linkUnshared && !l.MessagingOff && !l.ChannelsOff:
			why := fmt.Sprintf("“%s” isn't shared with %s", g.Name, machine)
			if l.RemoteState != "active" {
				why += ", which hasn't confirmed the link yet either"
			}
			rest = append(rest, fmt.Sprintf("- %s: %s", way, why))
		case carries.Why == linkUnconfirmed && !l.MessagingOff && !l.ChannelsOff:
			rest = append(rest, fmt.Sprintf("- %s: %s hasn't confirmed the link yet", way, machine))
		case carries.Messages && l.Direction == "in" && l.MembersHidden:
			stay = append(stay, fmt.Sprintf("- %s: %s doesn't see who is in the group either", way, machine))
		case carries.Messages && l.Direction == "in":
			stay = append(stay, fmt.Sprintf("- %s: it was accepted by a standing permission (groups.link.accept), or it is set so here", way))
		case carries.Messages:
			stay = append(stay, fmt.Sprintf("- %s: it is set so here", way))
		default:
			continue
		}
		// The example is a link that is open now, best one into a group here.
		fits := 1
		if carries.Channels && l.Direction == "in" {
			fits = 3
		} else if carries.Channels {
			fits = 2
		}
		if fits > best {
			best = fits
			example = fmt.Sprintf("tclaude agent groups link set %s %s --channels", clcommon.ShellQuoteArg(g.Name), l.ID)
		}
	}
	if example == "" {
		return "", "", nil, nil
	}
	var b strings.Builder
	const title = "Links between machines now cover open channels too"
	if first {
		b.WriteString("The chat now works between linked machines. Until now, links between groups carried messages only. Since this version a link also opens the open chat channels of the group that it leads to, to read all of them and to post there. Private channels and direct messages stay closed.\n")
	} else {
		b.WriteString("These links between groups now open the open chat channels of the group that they lead to as well, to read all of them and to post there. Private channels and direct messages stay closed.\n")
	}
	part := func(title string, lines []string) {
		if len(lines) > 0 {
			b.WriteString("\n" + title + "\n" + strings.Join(noticeLines(lines), "\n") + "\n")
		}
	}
	part("Channels here, open to others:", in)
	part("Channels on other machines, open from here if that machine opens them too:", out)
	part("These links carry nothing now. When that changes, they carry messages and open channels too:", rest)
	part("These links carry messages only, as before:", stay)
	b.WriteString("\nNothing has to be done. To change one, click \"chat channels\" or \"messages only\" at the link (Groups, then the links), or: `" + example + " off` (or `on`). Messages go on as before.")
	return title, b.String(), opens, nil
}
