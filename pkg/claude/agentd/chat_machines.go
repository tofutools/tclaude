package agentd

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// What a link between groups on two machines gives in the chat: the agents that may message over
// it, and the operator there, use the open channels of the group that it leads to. It is what a
// link on one machine gives (chatLinkVia), and is derived in the same way: asked at each request,
// never stored, and gone with the link. Each machine decides for its own half, by the link's
// MessagingOff and ChannelsOff.

// chatMachinesOn: the chat is used across machines. Until that is complete it is behind a switch
// of its own, and without it no link opens anything.
func chatMachinesOn() bool {
	cfg, _ := config.Load()
	return cfg.ChatMachinesEnabled()
}

// chatLinkFromMachine is the link by which somebody of another machine uses a channel here, nil
// for none. Which of its agents the link is for is for that machine to say, as with its mail.
func chatLinkFromMachine(by chatCaller, c *db.ChatChannel) (*db.FederationGroupLink, error) {
	from, ok := db.ParseChatElsewhere(by.ID)
	if !ok || by.here() || !chatMachinesOn() {
		return nil, nil
	}
	if c.ID == "" || c.Private || c.Kind == db.ChatDirect || c.GroupID == 0 || c.GroupArchived || c.GroupDeleted() {
		return nil, nil
	}
	if peer, err := db.GetFederationPeer(from.Machine); err != nil || peer == nil || !fedPeerGroupVisible(from.Machine, c.GroupID) {
		return nil, err
	}
	if from.Agent != "" {
		if policy, err := db.GetFederationPeerAgentViews(from.Machine); err != nil || policy != db.FederationPeerAgentViewsAllow {
			return nil, err
		}
	}
	links, err := db.ListFederationGroupLinks(c.GroupID)
	if err != nil {
		return nil, err
	}
	for i, l := range links {
		if l.Peer == from.Machine && l.Direction == "in" && l.LocalState == "active" && l.RemoteState == "active" && !l.MessagingOff && !l.ChannelsOff {
			return &links[i], nil
		}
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
		if l.Peer != peer || l.RemoteGroupID != remoteGroupID || l.MessagingOff || l.ChannelsOff {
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
