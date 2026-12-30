package agentd

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
)

// theProcesses is what agentd has from the processes. Outside of their own files nothing else of them is used.
var theProcesses processseam.Processes

// SetProcesses hands it in. Call it before anything is served.
func SetProcesses(p processseam.Processes) { theProcesses = p }

func checkProcesses() error {
	missing := processseam.Missing(theProcesses)
	if theProcesses.Missing != nil {
		for _, name := range theProcesses.Missing() {
			missing = append(missing, "for the processes: "+name)
		}
	}
	if len(missing) > 0 {
		return missingFiles("the processes", errors.New("nothing was handed in for "+strings.Join(missing, ", ")))
	}
	return nil
}

// spawnedWorkerRetirer is who the retire of a run's own worker is recorded as.
const spawnedWorkerRetirer = "system:process-runtime"

// ForProcesses is what the processes have from agentd. An entry is agentd's own function, or a few
// lines that only change the form of what goes in and out. None of them decides anything.
func ForProcesses() processseam.Agentd {
	return processseam.Agentd{
		Who: processseam.Who{
			Of: processCallerOf, AgentConv: confirmedAgentConv, Authed: authedCaller,
			ForMachine: func(r *http.Request) bool { return peerActionFromRequest(r) != nil },
			GrantedGroup: func(r *http.Request) (int64, bool) {
				a := peerGrantFromRequest(r)
				if a == nil || a.group == nil {
					return 0, a != nil
				}
				return a.group.ID, true
			},
			AsksOperator:   func(r *http.Request) bool { return parseAskHumanHeader(r) > 0 },
			DashboardLogin: checkDashboardAuth, ChangeBy: changeByOf,
		},
		Rights: processseam.Rights{
			Require: func(w http.ResponseWriter, r *http.Request, slug string, about processseam.About) (string, bool) {
				return requirePermission(w, r, slug, processActionOf(about))
			},
			RequireGroup: func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup, about processseam.About) (string, bool) {
				return requireGroupPermission(w, r, slug, g, processActionOf(about))
			},
			RequireOver: func(w http.ResponseWriter, r *http.Request, slug, targetConv string, about processseam.About) (string, bool) {
				return requireCrossAgentPermission(w, r, slug, targetConv, processActionOf(about))
			},
			RequireAgent: requireAgent, RequireNotify: requireNotifyHumanPermission, RequireBoard: func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, write bool) bool {
				return theTaskboard.Access.Require(w, r, g, write)
			},
			RequireRunRead: requireProcessRunRead, RequireTemplate: requireProcessTemplateAccess,
			RequireGroupRuns: func(w http.ResponseWriter, r *http.Request, group string) (string, bool) {
				return requireGroupResourceAccess(w, r, PermProcessRunsRead, group, "", false)
			},
			RefuseLocked: refuseLockedForAgent,
			Allows: func(r *http.Request, conv, slug string) bool {
				allowed, _, err := permissionAllowsAction(r, conv, slug, ActionContext{})
				return err == nil && allowed
			},
			Holds:    func(conv, slug string) bool { return resolvePermission(conv, slug) == permAllow },
			Stands:   func(conv, slug string) bool { return standingPermissionAllows(conv, slug, ActionContext{}) },
			PassedBy: func(r *http.Request) string { return authorizedPermissionForRequest(r, "") },
			Listed: func(r *http.Request) (func(id string) bool, bool) {
				may, limited := memberReadableProcessTemplates(r)
				if !may.any() {
					return nil, limited
				}
				return may.reads, limited
			},
			MayAmend: mayAmendSpawns, SayWorkers: sayProposedWorkers,
			Facts: func(r *http.Request, facts func(body []byte) string) *http.Request {
				return withApprovalFacts(r, facts)
			},
			Review: approvalReviewText, TrustEnded: writePeerTrustError,
		},
		Workers: processseam.Workers{
			Plan: planProcessWorker,
			Unstartable: func(g *db.AgentGroup, profile, ownerConv string) (*core.Unstartable, *core.SpawnFailure) {
				return spawnUnstartable(g, profile, nil, ownerConv)
			},
			SavesAnyway: savesUnstartable,
			AskToSave: func(w http.ResponseWriter, r *http.Request, u *core.Unstartable, what string) bool {
				_, ok := asksToSaveUnstartable(w, r, u, what)
				return ok
			},
			Refused: func(source core.ManagedRefusalSource, kind, detail string) {
				announceManagedRefusal(source, kind, detail)
			},
			NotLaunched: func(source core.ManagedRefusalSource, fail *core.SpawnFailure) {
				announceManagedLaunchFailure(source, fail)
			},
			Rearm: rearmManagedRefusal,
			Retire: func(conv, reason string, guard func() error) error {
				_, _, err := retireAgentConvCascading(conv, spawnedWorkerRetirer, reason, false, guard, false)
				return err
			},
			Finish: func(conv string) {
				finishRetiredConv(conv, true /* shutdown */, false /* keep the worktree */, agentWorktreeView{}, "")
			},
			Launched: func(conv string) (processseam.Launched, error) {
				l, err := recordedSeanceLaunchForConv(conv)
				return processseam.Launched{Dir: l.cwd, Harness: l.harness, Sandbox: l.sandbox, Row: l.row}, err
			},
		},
		Mail: processseam.Mail{
			Queue: queueAgentMessage,
			Tell: func(m *db.HumanMessage) {
				dispatchHumanMessageSaying(m.PushSubject, "", m.FromTitle, m.GroupName, m.Subject, m.Body)
			},
			Ask: func(m *db.HumanMessage) {
				dispatchHumanQuestionNotification("", "", m.FromTitle, m.GroupName, m.Subject, m.Body)
			},
			Offer: func(m *db.HumanMessage, group string) {
				from := notify.Sender{Title: m.FromTitle, PushSubject: m.PushSubject}
				if len(m.Options) == 0 {
					dispatchHumanNote(humanMsgNotify, from, group, m.Subject, m.Body)
					return
				}
				dispatchHumanNote(func(from notify.Sender, group, subject, body string) {
					humanQuestionNotify("", from, group, subject, body)
				}, from, group, m.Subject, m.Body)
			},
			Mirror:   func(id int64) { theTaskboard.Questions.Message(id) },
			Answered: func(m *db.HumanMessage, choice int, text string) { theTaskboard.Questions.Answered(m, choice, text) },
			Ended:    func(ids []int64, why, actor string) { theTaskboard.Questions.Ended(ids, why, actor) },
		},
		Board: processseam.Board{
			WaitersBefore: func(t *db.GroupTask) []string { return theTaskboard.Tasks.WaitersBefore(t) },
			TellWaiters: func(g *db.AgentGroup, t *db.GroupTask, status, note string, waiters []string, wasOperator bool) {
				theTaskboard.Tasks.TellWaiters(nil, g, t, status, note, waiters, wasOperator)
			},
		},
		Audit:      processseam.Audit{Detail: setAuditDetail, NothingDone: auditNothingDone},
		GroupPages: groupResources, Bundle: collectAgentBundle,
	}
}

func processCallerOf(r *http.Request) processseam.Caller {
	p := peerFromContext(r.Context())
	by := processseam.Caller{Conv: p.ConvID}
	switch classify(p) {
	case classHuman:
		by.Kind = processseam.Operator
	case classAgent:
		by.Kind = processseam.Agent
	}
	return by
}

// processActionOf is what the processes' checks are about, in the terms of agentd's.
func processActionOf(about processseam.About) ActionContext {
	return ActionContext{Group: about.Group, ProcessTemplate: about.Template, TargetAgent: about.Agent}
}

// plannedWorker is a planned worker in the hands of the processes, who get nothing else of the plan.
type plannedWorker struct {
	plan      *managedSpawn
	run, node string
	launched  atomic.Bool
}

func planProcessWorker(p processseam.Plan) (processseam.Worker, string, string) {
	plan, status, detail := planManagedSpawn(p.Group, p.Profile, nil, p.Owner, "process:"+p.Run, p.Name, p.Brief, nil)
	if plan == nil {
		return nil, status, detail // a plain nil, not one of a type
	}
	return &plannedWorker{plan: plan, run: p.Run, node: p.Node}, "", ""
}

func (w *plannedWorker) SetBrief(body string) *core.SpawnFailure {
	return w.plan.setInitialMessage(body)
}

func (w *plannedWorker) Launch(run, node, agentID string) (*core.SpawnOutcome, *core.SpawnFailure) {
	if run != w.run || node != w.node {
		return nil, &core.SpawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: "the worker was planned for another step"}
	}
	if w.launched.Swap(true) {
		return nil, &core.SpawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: "the planned worker was launched already"}
	}
	w.plan.params.AgentID = agentID
	return w.plan.launch()
}
