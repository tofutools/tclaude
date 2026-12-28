package agentd

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/daemon/taskboardseam"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// theTaskboard is what agentd has from the task board. Outside of its own files nothing else of it is used.
var theTaskboard taskboardseam.Taskboard

// SetTaskboard hands it in. Call it before anything is served.
func SetTaskboard(t taskboardseam.Taskboard) { theTaskboard = t }

func checkTaskboard() error {
	missing := taskboardseam.Missing(theTaskboard)
	if theTaskboard.Missing != nil {
		for _, name := range theTaskboard.Missing() {
			missing = append(missing, "for the task board: "+name)
		}
	}
	if len(missing) > 0 {
		return missingFiles("the task board", errors.New("nothing was handed in for "+strings.Join(missing, ", ")))
	}
	return nil
}

// ForTaskboard is what the task board has from agentd. An entry is agentd's own function, or a few
// lines that only change the form of what goes in and out. What the chat and the processes have for
// the board is passed on as it is.
func ForTaskboard() taskboardseam.Agentd {
	return taskboardseam.Agentd{
		Who: taskboardseam.Who{
			AgentConv: confirmedAgentConv, AgentID: callerAgentID, Operator: callerIsHuman, Machine: taskboardMachineOf,
			ForMachine:   func(r *http.Request) bool { return peerActionFromRequest(r) != nil || peerGrantFromRequest(r) != nil },
			AsksOperator: func(r *http.Request) bool { return parseAskHumanHeader(r) > 0 },
			Title:        notifyHumanCallerTitle,
		},
		Rights: taskboardseam.Rights{
			Require: func(w http.ResponseWriter, r *http.Request, slug string) bool {
				_, ok := requirePermission(w, r, slug)
				return ok
			},
			RequireGroup: func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup) bool {
				_, ok := requireGroupPermission(w, r, slug, g)
				return ok
			},
			RequireOver: func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup, agentID, conv string) bool {
				_, ok := requireGroupPermission(w, r, slug, g, ActionContext{Group: g.Name, TargetAgent: agentID, targetConv: conv})
				return ok
			},
			GroupActive: requireGroupActive,
			Uses: func(r *http.Request, conv, slug string, g *db.AgentGroup) bool {
				return silentAgentAllows(r, conv, slug, groupResourceContext(g.Name))
			},
			Holds: func(r *http.Request, conv, slug string, g *db.AgentGroup) (bool, error) {
				allowed, _, err := permissionAllowsAction(r, conv, slug, groupResourceContext(g.Name))
				return allowed, err
			},
			Denied: func(r *http.Request, conv, slug string, g *db.AgentGroup) bool {
				return resolvePermissionVerdictForRequest(r, conv, slug).denies(conv, groupResourceContext(g.Name))
			},
			PassesLock: func(r *http.Request, conv, slug string, g *db.AgentGroup) bool {
				v := resolvePermissionVerdictForRequest(r, conv, slug)
				return v.Resolution == permAllow && evalPermissionScope(v, conv, ActionContext{Group: g.Name}).Satisfied
			},
			PassesOptionsLock: grantPassesOptionsLock,
			Forget:            clearAuthorizedPermission,
			Note:              func(r *http.Request, slug string) { recordAuthorizedPermission(r, slug, 0) },
			Approved:          hasHumanApprovalContinuation,
			MachineHolds:      fedPeerAllows, MachineReadsOptions: peerReadsTaskboardOptions, MachineWritesOptions: peerWritesTaskboardOptions,
		},
		Mail: taskboardseam.Mail{
			Queue: queueAgentMessage,
			QueueWithFiles: func(m *db.AgentMessage, files []db.AgentMessageAttachment) (int64, error) {
				id, _, err := queueRegularAgentMessageWithAttachments(m, files)
				return id, err
			},
			Store: storeMessageAttachments,
			Room: func(m *db.AgentMessage) (func(paths []string) error, error) {
				by, err := agentHereByConv(m.FromConv)
				if err != nil {
					return nil, err
				}
				if m.OperatorAuthored {
					by = theOperator()
				}
				return func(paths []string) error { return theChat.Posts.CheckRoom(by, paths, 0, len(paths)) }, nil
			},
			ToMachine: func(o core.FedOutgoing) error {
				_, err := queueFederatedEnvelope(o)
				return err
			},
		},
		Inbox: taskboardseam.Inbox{
			Reply: func(ctx context.Context, body core.HumanMessageReply) *core.HumanReplyFailure {
				_, fail := replyHumanMessage(ctx, body)
				return fail
			},
			Dismiss: func(id int64, why string) (code, msg string, ok bool) {
				results, dismissed := dismissDecisions([]int64{id}, db.HumanDismissedByOperator, why, nil)
				if len(dismissed) == 0 {
					return results[0].Code, results[0].Error, false
				}
				nudgeDismissedDecisions(dismissed, why)
				return "", "", true
			},
			Previewable: humanMessageAttachmentPreviewable, Markdown: humanMessageAttachmentMarkdown,
		},
		Approvals: taskboardseam.Approvals{Pending: approvalIsPending, Answer: answerApprovalFromBoard},
		Trackers: taskboardseam.Trackers{
			Import: importFromTracker, Label: deriveTaskLabel,
			IssueID: func(raw string) (string, error) { return faultAsError(validateAWBIssueRef(raw)) },
			Server:  func(raw string) (string, error) { return faultAsError(validateAWBBaseURL(raw)) },
		},
		PRs: taskboardseam.PRs{Number: prNumberOf, Read: readPRsForTaskboard},
		Drawings: taskboardseam.Drawings{
			PNG: drawingBoardPNG, MachinePNG: peerDrawingBoardPNG,
		},
		Audit:  taskboardseam.Audit{Detail: setAuditDetail, Group: setAuditGroup, Target: setAuditTargetConv},
		Routes: taskboardseam.Routes{Group: v1GroupRoute, Dashboard: dashboardProcessRoute, DashboardURL: func() string { return popupBaseURL }},
		Chat: taskboardseam.Chat{
			StampTasks: func(r *http.Request, views []core.TaskboardTaskView) { theChat.Reads.StampTasks(r, views) },
			TaskThread: func(w http.ResponseWriter, r *http.Request, thread string) (string, *db.ChatPost, bool) {
				by, post, ok := theChat.Reads.TaskThread(w, r, thread)
				return by.ID, post, ok
			},
		},
		Runs: taskboardseam.Runs{
			Valid: func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, choice string) bool {
				return theProcesses.Tasks.Valid(w, r, g, choice)
			},
			Start: func(r *http.Request, g *db.AgentGroup, t *db.GroupTask, template string, asCaller bool) core.TaskProcessStart {
				return theProcesses.Tasks.Start(r, g, t, template, asCaller)
			},
			OnStart: func(r *http.Request, g *db.AgentGroup, t *db.GroupTask, asCaller ...bool) *core.TaskProcessStart {
				return theProcesses.Tasks.OnStart(r, g, t, asCaller...)
			},
		},
		Idle: func(rows []*db.SessionRow) bool {
			alive, _ := liveTmuxCache.get()
			if !core.IsConvOnlineInSessions(rows, alive) {
				return false
			}
			state := stateForConvInSessions(rows, alive)
			return state.Status == session.StatusIdle && state.SubagentCount == 0 && state.BgShellCount == 0 && state.MonitorCount == 0
		},
	}
}

func faultAsError(value string, fault *proxyFault) (string, error) {
	if fault != nil {
		return "", errors.New(fault.Msg)
	}
	return value, nil
}

// grantPassesOptionsLock is what of a grant lets an agent past the writer lock for a board's
// options: it comes from the agent's own grants, a group grant or a sudo, not the defaults list, and
// its scope names the group.
func grantPassesOptionsLock(r *http.Request, conv, slug string, g *db.AgentGroup) bool {
	for _, tier := range resolvePermissionVerdictForRequest(r, conv, slug).tiers() {
		if tier.Resolution != permAllow {
			continue
		}
		switch tier.Source {
		case permSourceOverride, permSourceGroup, permSourceSudo:
		default:
			continue
		}
		if eval := evalPermissionTier(tier, conv, ActionContext{Group: g.Name}); eval.Satisfied && !eval.Unscoped {
			return true
		}
	}
	return false
}

// prNumberOf is the number of a GitHub pull request or GitLab merge
// request URL; ok is false for any other link.
func prNumberOf(rawURL string) (int, bool) {
	if ref, ok := githubPRRefFromURL(rawURL); ok {
		return ref.number, true
	}
	if ref, ok := gitlabMRRefFromURL(rawURL); ok {
		return ref.number, true
	}
	return 0, false
}

// readPRsForTaskboard reads the caches that the agent rows read, in one batch each.
func readPRsForTaskboard(links []string) map[string]taskboardseam.PR {
	states, titles := cachedPresentedPRMetadata(links)
	checks, reviews := prChecksIndexFor(links), prReviewsIndexFor(links)
	out := make(map[string]taskboardseam.PR, len(links))
	for _, link := range links {
		key := prStateKey(link)
		out[link] = taskboardseam.PR{State: states[key].state, Title: titles[key], Checks: checks[key], Reviews: reviews[key]}
	}
	return out
}
