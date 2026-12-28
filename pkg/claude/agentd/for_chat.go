package agentd

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// theChat is what agentd has from the chat. Outside of the chat's own files nothing else of it is used.
var theChat chatseam.Chat

// SetChat hands it in. Call it before anything is served.
func SetChat(c chatseam.Chat) { theChat = c }

func checkChat() error {
	missing := chatseam.Missing(theChat)
	if theChat.Missing != nil {
		for _, name := range theChat.Missing() {
			missing = append(missing, "for the chat: "+name)
		}
	}
	if len(missing) > 0 {
		return missingFiles("the chat", errors.New("nothing was handed in for "+strings.Join(missing, ", ")))
	}
	return nil
}

// ForChat is what the chat has from agentd. An entry is agentd's own function, or a few lines that
// only change the form of what goes in and out. None of them decides anything.
func ForChat() chatseam.Agentd {
	return chatseam.Agentd{
		Who: chatseam.Who{
			CallerOf: chatCallerOf, IsOperator: callerIsHuman, AgentConv: confirmedAgentConv,
			Process:      func(r *http.Request) string { return classify(peerFromContext(r.Context())).String() },
			FromPeerNode: requestFromPeerNode, FromPeerGrant: func(r *http.Request) bool { return peerGrantFromRequest(r) != nil },
			AskAs: httpRequestAsAgent, StartAs: chatStartRequest,
			OperatorsName: isOperatorsName, DashboardLogin: checkDashboardAuth, LoginOver: remoteLoginOver,
		},
		Rights: chatseam.Rights{
			Require: func(w http.ResponseWriter, r *http.Request, slug string, about chatseam.About) (string, bool) {
				return requirePermission(w, r, slug, actionOf(about))
			},
			RequireGroup: func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup, about chatseam.About) (string, bool) {
				return requireGroupPermission(w, r, slug, g, actionOf(about))
			},
			RequireHuman: requireHuman,
			RequireOver: func(w http.ResponseWriter, r *http.Request, slug, targetConv string) (string, bool) {
				return requireCrossAgentPermission(w, r, slug, targetConv)
			},
			GroupActive: requireGroupActive,
			Allows: func(r *http.Request, conv, slug string, about chatseam.About) bool {
				return silentAgentAllows(r, conv, slug, actionOf(about))
			},
			Denied: func(r *http.Request, by chatCaller, slug string, about chatseam.About) bool {
				return chatDenied(r, by, slug, actionOf(about))
			},
			GrantNames: chatGrantNames, OwnLimit: chatOwnLimit,
			Verdict: func(r *http.Request, conv, slug string) core.PermResolution {
				return resolvePermissionVerdictForRequest(r, conv, slug).Resolution
			},
			Unscoped: func(r *http.Request, conv, slug string) core.PermResolution {
				return contextFreeResolution(resolvePermissionVerdictForRequest(r, conv, slug))
			},
			Forget: clearAuthorizedPermission,
		},
		Mail: chatseam.Mail{
			Route: resolveMessageRouting, IsRecipient: callerIsRecipient,
			Queue: queueRegularAgentMessage, QueueFiles: queueRegularAgentMessageWithAttachments,
			Deliver: enqueueDeliveryForConv, Nudge: enqueueAgentNudge,
			Still: noNoticeNow, NoticeWaits: noticeWaits, WakeLater: wakeQueueLater, RunsTclaude: convRunsTclaude,
			TellOperator: dispatchHumanMessageNotification,
			DashboardURL: func() string { return popupBaseURL },
		},
		Boards: chatseam.Boards{
			Reads: func(r *http.Request, conv string, g *db.AgentGroup) bool {
				return theTaskboard.Access.Reads(r, conv, g)
			},
			MachineSees: peerTaskboardReads,
			Tasks: func(r *http.Request, group string, tasks []*db.GroupTask) ([]core.TaskboardTaskView, error) {
				return theTaskboard.Tasks.Views(r, group, tasks)
			},
			ReadsFleet: readsWholeFleet, PeerGroups: peerGroups, Now: agentsNow,
		},
		Files: chatseam.Files{
			Receive: receiveMultipartNotifyHumanAttachments, StoreInline: storeMessageAttachments, View: dashboardHumanMessageAttachmentView,
			CheckRoom: checkStoredFiles,
			Mine: func(sent []db.SentFile, add []string) (used, more int64) {
				is, new := roomOf(sent, add)
				return is.mine, new.mine
			},
			Consume: consumeOperatorAttachmentBatch, Staged: daemonStagedAttachmentIdentity, OpenStaged: openDaemonStagedAttachment,
			RemoveStaged: removeDaemonStagedAttachmentBatch, SortStaged: sortStagedAttachments,
			OfferLinks: offerFileLinks, LinksHere: fileLinksHere, ServeLink: serveFileLink,
		},
		PRs: chatseam.PRs{
			Key: prStateKey, Same: samePRURL, Number: deriveForgePRNumber, OnForge: isForgePresentedPRURL,
			Valid: validateAgentPRURL, Proxied: gitProxyActivated,
			// These two are variables, which tests change.
			MayLink: func(ctx context.Context, conv, dir, url string) (string, error) {
				return presentedPRAccessValidator(ctx, conv, dir, url)
			},
			Policy: func(url string) error { return presentedPRRemotePolicyCheck(url) },
			Known: func(urls []string) (state, title map[string]string) {
				known, title := cachedPresentedPRMetadata(urls)
				state = map[string]string{}
				for key, is := range known {
					state[key] = is.state
				}
				return state, title
			},
			Checks: prChecksIndexFor, Reviews: prReviewsIndexFor, CacheKey: presentedPRCacheKey,
			Fresh: presentedPRCacheFresh, Refresh: schedulePresentedPRRefresh,
		},
		Machines: chatseam.Machines{
			Kick: func() {
				if rt := currentFederation(); rt != nil {
					rt.kickOutbox()
				}
			},
			Take: func(peer string, n int) bool {
				rt := currentFederation()
				return rt == nil || rt.allowInboundN(peer, n)
			},
			Queue: queueFederatedEnvelope, Announce: broadcastFederationCatalogs,
			OwnID: func() (string, error) {
				id, err := federationIdentity()
				if err != nil {
					return "", err
				}
				return id.ID(), nil
			},
			Ask: func(ctx context.Context, peer *db.FederationPeer, req core.FedPeerViewRequest) (core.FedPeerViewReply, error) {
				rt := currentFederation()
				if rt == nil {
					return core.FedPeerViewReply{}, core.ErrPeerViewOffline
				}
				return exchangePeerView(ctx, rt, peer, req)
			},
			As: withPeerViewPrincipal,
			// A variable, which tests change.
			Admit:     func(agentID string) (func(), string, bool) { return agentPeerViewLimits.admit(agentID) },
			SeesGroup: fedPeerGroupVisible, HoldsUnscoped: fedPeerHoldsUnscoped, HoldsSomewhere: fedPeerHoldsSomewhere, HumanChat: peerHumanChatHolds,
			Carries: chatLinkCarries, LinkTo: chatLinkToMachine, MailLink: outboundGroupLink, Opened: machineLinksNotice,
		},
		Audit: chatseam.Audit{Label: setAuditTargetLabel, Group: setAuditGroup, Detail: setAuditDetail},
	}
}

// actionOf is what the chat's checks are about, in the terms of agentd's.
func actionOf(about chatseam.About) ActionContext {
	switch {
	case about.Channel != nil:
		return chatContext(about.Channel)
	case about.Making:
		return ActionContext{Count: 1}
	}
	return ActionContext{}
}

// remoteLoginOver reports whether the login of a remote dashboard has ended.
func remoteLoginOver(r *http.Request) bool {
	login, remote := r.Context().Value(remoteAuthedCtxKey{}).(remoteAuthSession)
	return remote && !login.ExpiresAt.IsZero() && !time.Now().Before(login.ExpiresAt)
}

func agentsNow(w http.ResponseWriter, r *http.Request) (func(conv string) chatseam.AgentNow, bool) {
	shared, ok := requestStatusSnapshot(w, r, nil)
	if !ok {
		return nil, false
	}
	return func(conv string) chatseam.AgentNow {
		state, _ := shared.stateFor(conv)
		return chatseam.AgentNow{Status: state.Status, SubagentCount: state.SubagentCount}
	}, true
}

// linkReachChat is for whoever has asked for the rest of what a link needs itself.
var linkReachChat = core.LinkReach{Trusted: true, Group: true, Shared: true, Chat: true}

func chatLinkCarries(l *db.FederationGroupLink) bool { return carriageOf(l, linkReachChat).Channels }
