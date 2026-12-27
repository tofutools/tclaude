package agentd

import (
	"fmt"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// linkStanding is one link between a group here and one on another machine that is in force, and
// what this machine's half of it carries. A link keeps its settings when the trust in the machine
// is lowered, and it outlasts the trust: taken back, the link carries nothing, and given again,
// what it did before. So whoever changes the trust is told of them.
type linkStanding struct {
	ID          string `json:"id"`
	Group       string `json:"group"`
	RemoteGroup string `json:"remote_group"`
	Direction   string `json:"direction"` // "in": from there into the group here
	Mode        string `json:"mode"`
	Messages    bool   `json:"messages"`
	// Channels: the link opens the open chat channels of the group that it leads to. nil while
	// the chat is not used across machines.
	Channels *bool `json:"channels,omitempty"`

	peer          string
	membersHidden bool
}

func (l linkStanding) opensChannels() bool { return l.Channels != nil && *l.Channels }

// linksStanding lists the links in force with a machine, trusted or not; peer "" is for all.
func linksStanding(peer string) ([]linkStanding, error) {
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return nil, err
	}
	out := []linkStanding{}
	for i := range links {
		l := &links[i]
		if peer != "" && l.Peer != peer || l.LocalState != "active" || l.RemoteState == "revoked" {
			continue
		}
		g, err := db.GetAgentGroupByID(l.LocalGroupID)
		if err != nil {
			return nil, err
		}
		if g == nil || g.IsArchived() {
			continue
		}
		s := linkStanding{ID: l.ID, Group: g.Name, RemoteGroup: proto.SafeName(l.RemoteGroupName, false), Direction: l.Direction,
			Mode: l.Mode, Messages: !l.MessagingOff, peer: l.Peer, membersHidden: l.MembersHidden}
		if on := remoteLinkChannelsShown(l); on != nil {
			// Without messaging a link opens no channel either (chatLinkOpens).
			opens := *on && s.Messages
			s.Channels = &opens
		}
		out = append(out, s)
	}
	return out, nil
}

// machineLinksNoticeMost is how many links a part of the notice names.
const machineLinksNoticeMost = 10

// machineLinksNotice is the text of the one message that tells the operator what the links with
// other machines open once the chat is used across machines, and which stay for messages and why.
// The body is "" for nobody to tell. Nothing sends it yet: it goes out when features.chat_machines
// is taken away. label names a machine.
//
// Before that message nobody was offered the setting, so a link into a group here is without
// channels for one of two reasons (migrateV387toV388, and groups.link.accept).
func machineLinksNotice(links []linkStanding, label func(peer string) string) (subject, body string) {
	var in, out, stay []string
	example := ""
	for _, l := range links {
		if !l.Messages {
			continue
		}
		machine := label(l.peer)
		who := "the agents"
		if l.Mode == db.LinkModeOwnersToMembers {
			who = "the owners"
		}
		if example == "" || l.Direction == "in" && l.opensChannels() && len(in) == 0 {
			example = fmt.Sprintf("tclaude agent groups link set %s %s --channels", clcommon.ShellQuoteArg(l.Group), l.ID)
		}
		switch {
		case l.Direction == "in" && l.opensChannels():
			in = append(in, fmt.Sprintf("- “%s”: %s of “%s” on %s, and the operator there", l.Group, who, l.RemoteGroup, machine))
		case l.opensChannels():
			out = append(out, fmt.Sprintf("- “%s” on %s: %s of “%s”, and you", l.RemoteGroup, machine, who, l.Group))
		case l.Direction == "in" && l.membersHidden:
			stay = append(stay, fmt.Sprintf("- “%s” on %s into “%s”: %s doesn't see who is in the group either", l.RemoteGroup, machine, l.Group, machine))
		case l.Direction == "in":
			stay = append(stay, fmt.Sprintf("- “%s” on %s into “%s”: it was accepted by a standing permission (groups.link.accept), not by you", l.RemoteGroup, machine, l.Group))
		default:
			stay = append(stay, fmt.Sprintf("- “%s” into “%s” on %s: it is set to messages only", l.Group, l.RemoteGroup, machine))
		}
	}
	if len(in)+len(out)+len(stay) == 0 {
		return "", ""
	}
	var b strings.Builder
	b.WriteString("The chat now works between linked machines. Until now, links between groups carried messages only. Since this version a link also opens the open chat channels of the group that it leads to, to read all of them and to post there. Private channels and direct messages stay closed.\n")
	part := func(title string, lines []string) {
		if more := len(lines) - machineLinksNoticeMost; more > 0 {
			lines = append(lines[:machineLinksNoticeMost:machineLinksNoticeMost], fmt.Sprintf("- and %d more, in Groups", more))
		}
		if len(lines) > 0 {
			b.WriteString("\n" + title + "\n" + strings.Join(lines, "\n") + "\n")
		}
	}
	part("Channels here, open to others:", in)
	part("Channels on other machines, open from here if that machine opens them too:", out)
	part("These links carry messages only, as before:", stay)
	b.WriteString("\nNothing has to be done. To change one, click \"chat channels\" or \"messages only\" at the link (Groups, then the links), or: `" + example + " off` (or `on`). Messages go on as before.")
	return "Links between machines now cover open channels too", b.String()
}
