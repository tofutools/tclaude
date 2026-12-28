package agentd

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
)

// What the chat asks of agentd's rights: whose a request is, and what a grant, a deny or a link says
// of a channel. The chat's own rules (chat_access.go) stand on these.

// chatCallerOf finds out whose the request is.
func chatCallerOf(r *http.Request) (chatCaller, error) {
	if requestFromPeerNode(r) || taskboardMachineOf(r).Author != "" {
		if a := peerGrantFromRequest(r); a != nil {
			return chatseam.Elsewhere(a.principal), nil
		}
		return chatseam.Elsewhere(""), nil
	}
	if callerIsHuman(r) {
		return theOperator(), nil
	}
	return agentHereByConv(confirmedAgentConv(r))
}

func chatContext(c *db.ChatChannel) ActionContext {
	return ActionContext{Group: c.GroupName, structuralGroup: c.GroupName, Channel: c.ID}
}

// chatDenied reports whether an explicit deny of slug is in force for the
// action.
func chatDenied(r *http.Request, by chatCaller, slug string, actx ActionContext) bool {
	return !by.Here() || resolvePermissionVerdictForRequest(r, by.Conv, slug).denies(by.Conv, actx)
}

// chatGrantNames reports whether the agent holds slug through a grant whose
// channel= names the channel.
func chatGrantNames(r *http.Request, by chatCaller, slug string, c *db.ChatChannel) bool {
	return slices.ContainsFunc(resolvePermissionVerdictForRequest(r, by.Conv, slug).tiers(), func(tier permVerdict) bool {
		return tier.Resolution == permAllow && slices.ContainsFunc(tier.ScopeJSON, func(raw string) bool {
			scope, err := permissionScopeForEval(raw)
			return err == nil && len(scope[ScopeDimChannel]) > 0 && permissionScopeSatisfied(by.Conv, scope, chatContext(c))
		})
	})
}

// chatOwnLimit is how many active channels the agent may have made to make one in the
// group, nil for no limit. The highest number of the grants that fit the group counts, and
// one without a number sets none. Who has the right by membership or ownership has the
// config's number, or what the group's owner scopes say; so has one that does not hold the
// right at all, which held tells. Without a group it is about channels in none: a grant for
// those without a number has the config's.
func chatOwnLimit(r *http.Request, by chatCaller, g *db.AgentGroup, cfg *config.Config) (limit *int, held bool, err error) {
	if by.Operator() {
		return nil, true, nil
	}
	slug, here := PermChatChannelsCreateUngrouped, ActionContext{}
	if g != nil {
		slug, here = PermChatChannelsCreate, ActionContext{Group: g.Name, structuralGroup: g.Name}
	}
	// number is the scope's, 0 for none; fits is whether it covers the group.
	number := func(scope PermissionScope) (n int, fits bool) {
		if numbers := scope[ScopeDimMax]; len(numbers) > 0 {
			n = permissionScopeCount(numbers[0])
		}
		scope = clonePermissionScope(scope)
		delete(scope, ScopeDimMax)
		return n, permissionScopeSatisfied(by.Conv, scope, here)
	}
	most, fitted := 0, false
	for _, tier := range resolvePermissionVerdictForRequest(r, by.Conv, slug).tiers() {
		if tier.Resolution != permAllow {
			continue
		}
		if len(tier.ScopeJSON) == 0 && g != nil {
			return nil, true, nil
		}
		mine, bare := 0, len(tier.ScopeJSON) == 0
		for _, raw := range tier.ScopeJSON {
			scope, err := permissionScopeForEval(raw)
			if err != nil {
				continue // it is no grant
			}
			n, fits := number(scope)
			switch {
			case fits && n == 0 && g != nil:
				return nil, true, nil
			case fits && n == 0:
				bare = true
			case fits:
				mine = max(mine, n)
			}
		}
		if bare && (mine == 0 || !tier.Adds) {
			mine = cfg.ChatMaxChannelsPerAgent()
		} else if bare {
			mine = max(mine, cfg.ChatMaxChannelsPerAgent())
		}
		most, fitted = max(most, mine), fitted || bare || mine > 0
	}
	if fitted {
		return &most, true, nil
	}
	if g == nil {
		return new(cfg.ChatMaxChannelsPerAgent()), false, nil
	}
	if m, err := db.FindMemberInGroup(g.ID, by.Conv); err != nil {
		return nil, false, err
	} else if m != nil {
		held, most = true, cfg.ChatMaxChannelsPerAgent()
	}
	for _, scope := range ownerImpliedTierFor(by.Conv)[PermChatChannelsCreate].Scopes {
		if n, fits := number(scope); fits {
			held, most = true, max(most, cmp.Or(n, cfg.ChatMaxChannelsPerAgent()))
		}
	}
	if !held {
		most = cfg.ChatMaxChannelsPerAgent()
	}
	return &most, held, nil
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
