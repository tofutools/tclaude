package agentd

import (
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// What a link between groups on two machines gives in the chat: the agents that may message over
// it, and the operator there, use the open channels of the group that it leads to. It is what a
// link on one machine gives (chatLinkVia), and is derived in the same way: asked at each request,
// never stored, and gone with the link. Each machine decides for its own half, by the link's
// MessagingOff and ChannelsOff.

// chatMachinesOn: the chat is on. A link opens channels once the operator was told of it as well
// (tellOfLinkChannels), and until then nothing.
func chatMachinesOn() bool { return chatEnabled() }

var tellingOfLinkChannels sync.Mutex

// tellOfLinkChannels puts into Messages which links with other machines open chat channels from
// now on, and with that they do: of each once, and first the message. Those that carry nothing now,
// such as one of an archived group, are told of when that changes. While the chat is off nobody is
// told, and nothing opens.
func tellOfLinkChannels() error {
	if !chatMachinesOn() {
		return nil
	}
	tellingOfLinkChannels.Lock()
	defer tellingOfLinkChannels.Unlock()
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return err
	}
	subject, body, opens, err := machineLinksNotice(links)
	if err != nil || len(opens) == 0 {
		return err
	}
	const from = "Federation"
	told, err := db.TellOfLinkChannels(opens, &db.HumanMessage{FromTitle: from, Subject: subject, Body: body})
	if err != nil || !told {
		return err // told is false when one was changed meanwhile: the next time
	}
	// The other machines are told that this one takes notices of the chat now.
	broadcastFederationCatalogs()
	dispatchHumanMessageNotification("", from, "", subject, body)
	return nil
}

// linkChannelsGather is over when the daemon has waited long enough after a change for others, so
// that several groups that are unarchived in a row are in one message.
var linkChannelsGather = func() <-chan time.Time { return time.After(5 * time.Second) }

var linkChannelsChanged = make(chan struct{}, 1)

// tellOfLinkChannelsSoon has the daemon look after something that may have a link open channels.
func tellOfLinkChannelsSoon() {
	select {
	case linkChannelsChanged <- struct{}{}:
	default: // it will look already
	}
}

// runLinkChannelsNotice looks after a change, and each minute: it may have failed, the chat can be
// switched on, and there are many ways for a link to begin to carry something.
func runLinkChannelsNotice(stop <-chan struct{}) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-linkChannelsChanged:
			select {
			case <-stop:
				return
			case <-linkChannelsGather():
			}
		case <-t.C:
		}
		tellOfLinkChannelsNow()
	}
}

// tellOfLinkChannelsNow is tellOfLinkChannels and tellOfPeerHumanChat, tried again within the minute if it fails.
func tellOfLinkChannelsNow() {
	if err := tellOfLinkChannels(); err != nil {
		slog.Warn("chat: links between machines stay closed, as the operator could not be told of them", "error", err)
	}
	if err := tellOfPeerHumanChat(); err != nil {
		slog.Warn("chat: what waits for the operator stays closed to other machines, as they could not be told of it", "error", err)
	}
}

// chatLinkFromMachine is the link by which somebody of another machine uses a channel here, nil
// for none. Which of its agents the link is for is for that machine to say, as with its mail.
func chatLinkFromMachine(by chatCaller, c *db.ChatChannel) (*db.FederationGroupLink, error) {
	if by.here() {
		return nil, nil
	}
	return chatLinkOfElsewhere(by.ID, c)
}

// chatLinkOfElsewhere is chatLinkFromMachine for a participant who is not calling.
func chatLinkOfElsewhere(id string, c *db.ChatChannel) (*db.FederationGroupLink, error) {
	from, ok := db.ParseChatElsewhere(id)
	if !ok || !chatMachinesOn() {
		return nil, nil
	}
	if c.ID == "" || c.Private || c.Kind == db.ChatDirect || c.GroupID == 0 || c.GroupArchived || c.GroupDeleted() {
		return nil, nil
	}
	return chatLinkIntoGroup(from, c.GroupID)
}

// chatLinkIntoGroup is the link that opens the channels of an active group here to somebody of
// another machine.
func chatLinkIntoGroup(from db.ChatElsewhere, groupID int64) (*db.FederationGroupLink, error) {
	if peer, err := db.GetFederationPeer(from.Machine); err != nil || peer == nil || !fedPeerGroupVisible(from.Machine, groupID) {
		return nil, err
	}
	if from.Agent != "" {
		if policy, err := db.GetFederationPeerAgentViews(from.Machine); err != nil || policy != db.FederationPeerAgentViewsAllow {
			return nil, err
		}
	}
	links, err := db.ListFederationGroupLinks(groupID)
	if err != nil {
		return nil, err
	}
	for i, l := range links {
		if chatLinkOpens(l, from.Machine) {
			return &links[i], nil
		}
	}
	return nil, nil
}

// linkReachChat is for whoever has asked for the rest of what a link needs itself.
var linkReachChat = linkReach{trusted: true, group: true, shared: true, chat: true}

// chatLinkOpens: the link's half here opens channels to the machine.
func chatLinkOpens(l db.FederationGroupLink, machine string) bool {
	return l.Peer == machine && l.Direction == "in" && carriageOf(&l, linkReachChat).Channels
}

// chatGroupForMachine finds a group by its identity (grp_…) among those whose channels are open to
// somebody of another machine, nil for none. The identity is what their machine checked a link for:
// a name can be another group's by now. It starts from the links, so that a group that is not there
// and one that is only not open take the same way, and nothing is stored for either.
func chatGroupForMachine(by chatCaller, identity string) (*db.AgentGroup, error) {
	from, ok := db.ParseChatElsewhere(by.ID)
	if !ok || by.here() || !chatMachinesOn() {
		return nil, nil
	}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		if !chatLinkOpens(l, from.Machine) {
			continue
		}
		g, err := db.GetAgentGroupByID(l.LocalGroupID)
		if err != nil {
			return nil, err
		}
		if g == nil || g.IsArchived() {
			continue
		}
		if is, err := db.FederationGroupIdentity(g.ID); err != nil {
			return nil, err
		} else if is != identity {
			continue
		}
		if link, err := chatLinkIntoGroup(from, g.ID); err != nil || link == nil {
			return nil, err
		}
		return g, nil
	}
	return nil, nil
}

// chatLinkToMachine is the link by which an agent here, or the operator with conv "", uses the
// open channels of a group on another machine, nil for none. slug is PermChatRead or PermChatPost.
// A deny of it holds, and one of reading for both. What the other machine lets in, it asks itself.
func chatLinkToMachine(r *http.Request, conv, slug, peer, remoteGroupID string) (*db.FederationGroupLink, error) {
	if !chatMachinesOn() {
		return nil, nil
	}
	if known, err := db.GetFederationPeer(peer); err != nil || known == nil {
		return nil, err
	}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return nil, err
	}
	for i, l := range links {
		if l.Peer != peer || l.RemoteGroupID != remoteGroupID || !carriageOf(&l, linkReachChat).Channels {
			continue
		}
		if conv == "" {
			if groupLinkSenderAllowed(r, "", l) {
				return &links[i], nil
			}
			continue
		}
		if !linkSenderMember(conv, l) {
			continue
		}
		actx := ActionContext{RemotePeer: l.Peer, RemoteGroup: l.RemoteGroupName}
		if resolvePermissionVerdictForAction(r, conv, PermChatRead, actx).denies(conv, actx) ||
			resolvePermissionVerdictForAction(r, conv, slug, actx).denies(conv, actx) {
			continue
		}
		return &links[i], nil
	}
	return nil, nil
}

// remoteLinkChannelsShown is a cross-node link's half of the chat channels for a list, nil while
// the chat is not used across machines, and until the link is decided.
func remoteLinkChannelsShown(l *db.FederationGroupLink) *bool {
	if !chatMachinesOn() || l.LocalState == "pending" {
		return nil
	}
	on := !l.ChannelsOff
	return &on
}
