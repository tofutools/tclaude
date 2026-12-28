package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Optional observation at the receiver's production dispatch boundary. Tests
// install this before starting traffic; normal daemon operation has no observer.
var peerViewObserver atomic.Pointer[func() func()]

// PeerViewHandler is the receiving-node UI boundary. Its caller must authenticate
// the transport and supply the pinned instance ID, never a request header or
// browser-selected identity. No route falls through to the local dashboard.
// Trust and grants are rechecked on every request, including existing handlers.
func PeerViewHandler(instanceID string) http.Handler {
	return peerViewHandlerFor(instanceID, nil)
}

// peerViewHandlerFor is PeerViewHandler for a view principal: nil for the
// peer's operator, or one of the peer's agents (peer_view_agents.go), which
// reaches only agentPeerViewRoutes and never a local-operator path.
func peerViewHandlerFor(instanceID string, principal *proto.PeerViewAgent) http.Handler {
	actor := "operator@" + instanceID
	if principal != nil {
		actor = "agent:" + principal.Name + "/" + principal.ID + "@" + instanceID
	}
	mux := http.NewServeMux()
	for pattern, rule := range peerViewRules() {
		if strings.HasPrefix(pattern, "feature:") {
			continue
		}
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if observer := peerViewObserver.Load(); observer != nil {
				defer (*observer)()()
			}
			p, err := db.GetFederationPeer(instanceID)
			if err != nil || p == nil {
				writeError(w, 403, "peer_view", "trusted peer required")
				return
			}
			out := &peerViewResponse{header: make(http.Header)}
			view := &peerView{peer: p, agent: principal}
			r = withPeerNode(r, instanceID, view.unrestricted())
			if principal != nil {
				if status, code, msg := agentPeerViewRefusal(instanceID, pattern, r, principal); status != 0 {
					writeError(w, status, code, msg)
					recordFederationAudit("federation.peer_view", actor, "", "", r.Method+" "+pattern+" (agent refused: "+code+")", status)
					return
				}
			}
			if principal == nil && rule.write != nil && peerViewJobRoute(pattern, r) && view.allows(rule, 0) {
				// Its work outlasts one exchange: it runs as a job, audited
				// when it is done (peer_view_jobs.go).
				id, ok := startPeerViewJob(instanceID, r, func(job *peerViewResponse, req *http.Request) {
					jobView := &peerView{peer: p}
					rule.write(job, req, jobView, rule)
					label := r.Method + " " + pattern
					if jobView.auditDetail != "" {
						label += " " + jobView.auditDetail
					}
					recordFederationAudit("federation.peer_view", actor, jobView.targetConv, jobView.groupName, label, job.statusCode())
				})
				if !ok {
					writeError(w, http.StatusServiceUnavailable, "peer_busy", "this peer already runs its maximum of long operations here")
					return
				}
				// Audited when it starts too: work a restart cuts short
				// still leaves its trail.
				recordFederationAudit("federation.peer_view", actor, "", "", r.Method+" "+pattern+" (started)", http.StatusAccepted)
				writeJSON(w, http.StatusAccepted, map[string]string{"peer_job": id})
				return
			}
			if rule.serve == nil && rule.write == nil {
				writeError(out, 403, "peer_view_local_only", "endpoint is local-only")
			} else if r.Method != http.MethodGet && r.Method != http.MethodHead && rule.write == nil {
				writeError(out, 403, "peer_view_local_only", "method is local-only")
			} else if rule.write != nil {
				rule.write(out, r, view, rule)
			} else {
				rule.serve(out, r, view, rule)
			}
			// An agent's reads are audited too: the receiving operator sees
			// which remote agent looked at what.
			if principal != nil || r.Method != http.MethodGet && r.Method != http.MethodHead {
				// Do not audit untrusted input (body, target selector, query) as a label.
				label := r.Method + " " + pattern
				if view.auditDetail != "" {
					label += " " + view.auditDetail
				}
				recordFederationAudit("federation.peer_view", actor, view.targetConv, view.groupName, label, out.statusCode())
			}
			if out.statusCode() >= 200 && out.statusCode() < 300 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				out.addMetadata(view.metadata())
			}
			if rule.summary && out.statusCode() == 200 {
				peerSummaryETag(out, r)
			} else if pattern == "GET /api/snapshot" && out.statusCode() == 200 {
				peerSnapshotETag(out, r)
			}
			if out.Header().Get("Cache-Control") == "" {
				out.Header().Set("Cache-Control", "no-store")
			}
			for k, vals := range out.Header() {
				w.Header()[k] = vals
			}
			w.WriteHeader(out.statusCode())
			if r.Method != http.MethodHead {
				_, _ = w.Write(out.body.Bytes())
			}
		})
	}
	return mux
}

type peerViewRule struct {
	feature       string
	requires      string
	group         bool
	visible       bool
	summary       bool
	accessRequest bool
	publicRead    bool
	// unrestrictedOnly rules are held only through unrestricted trust: they
	// cannot be granted or requested (the human inbox across own nodes).
	unrestrictedOnly bool
	// byLink rules are held only through a group link, which the route asks for itself: no
	// grant and no trust holds them, and a view's metadata leaves them out.
	byLink bool
	// humanChat rules are held by nobody while they are shut for the machine (peerHumanChatOpen).
	humanChat bool
	// invoke runs the route through this node's own dashboard handler under
	// the peer's grants (peer_grant_routes.go); serve or write is
	// servePeerInvoke.
	invoke *peerInvokeSpec
	// orGrants also open a group rule: a route whose fields each answer
	// their own grant (the group PATCH) opens to any of them, and the
	// handler's per-field gates decide what each may change.
	orGrants []string
	serve    func(http.ResponseWriter, *http.Request, *peerView, peerViewRule)
	write    func(http.ResponseWriter, *http.Request, *peerView, peerViewRule)
}

// This single mapping drives endpoint dispatch, refusals and omitted features.
// Local-only entries are also classified here; unknown paths match the denied
// root, even for unrestricted peers. Method-specific entries open a route only
// for that method, leaving the original dashboard pattern local-only.
func peerViewRules() map[string]peerViewRule {
	rules := map[string]peerViewRule{}
	for _, pattern := range peerViewLocalRoutes {
		if peerViewOwnNodeRoute(pattern) {
			rules[pattern] = peerViewRule{feature: "own_node", requires: "local_only"}
			continue
		}
		rules[pattern] = peerViewRule{feature: "local_dashboard", requires: "local_only", unrestrictedOnly: true, serve: servePeerAsLocal, write: servePeerAsLocal}
	}
	for _, pattern := range peerViewOwnNodeRoutes {
		rules[pattern] = peerViewRule{feature: "own_node", requires: "local_only"}
	}
	for _, pattern := range []string{"POST /api/peer-access-requests", "GET /api/peer-access-requests/{id}"} {
		rule := peerViewRule{feature: "permissions.requests", requires: "peer_access", accessRequest: true}
		if strings.HasPrefix(pattern, "GET ") {
			rule.serve = servePeerAccessRequest
		} else {
			rule.write = servePeerAccessRequest
		}
		rules[pattern] = rule
	}
	// Restricted peers list what their terminal and shell grants open.
	rules["/api/background-terminals"] = peerViewRule{feature: "background_terminals", requires: PermSessionsShell, group: true, serve: servePeerBackgroundTerminals}
	rules["GET /api/snapshot"] = peerViewRule{feature: "agents.status", requires: PermAgentsStatusRead, group: true, serve: servePeerSnapshot}
	rules["GET /api/groups"] = peerViewRule{feature: "groups", requires: PermGroupsRosterRead, group: true, visible: true, serve: servePeerGroups}
	rules["GET /api/groups/{name}"] = peerViewRule{feature: "groups", requires: PermGroupsRosterRead, group: true, visible: true, serve: servePeerGroup}
	// groups show (groups_show_peer.go): the summary of any visible group,
	// its sections under the peer's groups.settings grant.
	rules["GET /v1/groups/{name}"] = peerViewRule{feature: "groups", requires: PermGroupsRosterRead, group: true, visible: true, serve: servePeerGroupShow}
	rules["GET /api/agents/{id}"] = peerViewRule{feature: "agents.status", requires: PermAgentsStatusRead, group: true, serve: servePeerAgent}
	rules["GET /api/harnesses/operations"] = peerViewRule{feature: "node.harnesses.install", requires: PermNodeHarnessesInstall, serve: servePeerHarnessOperations}
	rules["GET /api/harnesses/operations/jobs/{id}"] = peerViewRule{feature: "node.harnesses.install", requires: PermNodeHarnessesInstall, serve: servePeerHarnessOperations}
	rules["POST /api/harnesses/operations"] = peerViewRule{feature: "node.harnesses.install", requires: PermNodeHarnessesInstall, write: servePeerHarnessOperations}
	for _, path := range []string{"GET /api/harnesses/credentials/backups", "POST /api/harnesses/credentials/push", "POST /api/harnesses/credentials/backup", "POST /api/harnesses/credentials/restore"} {
		rule := peerViewRule{feature: "node.credentials.receive", requires: PermNodeCredentialsReceive}
		if strings.HasPrefix(path, "GET ") {
			rule.serve = servePeerHarnessCredentials
		} else {
			rule.write = servePeerHarnessCredentials
		}
		rules[path] = rule
	}
	rules["POST /api/harnesses/credentials"] = peerViewRule{feature: "node.credentials.receive", requires: PermNodeCredentialsReceive, write: servePeerHarnessOperations}
	for _, pattern := range []string{"GET /api/node/run", "POST /api/node/run", "GET /api/node/run/jobs/{id}", "GET /api/node/run/jobs/{id}/logs"} {
		rule := peerViewRule{feature: "node.exec", requires: PermNodeExec}
		if strings.HasPrefix(pattern, "GET ") {
			rule.serve = servePeerNodeRun
		} else {
			rule.write = servePeerNodeRun
		}
		rules[pattern] = rule
	}
	rules["GET /api/node/update"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, serve: servePeerNodeUpdate}
	rules["GET /api/node/update/jobs/{id}"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, serve: servePeerNodeUpdate}
	rules["POST /api/node/update"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, write: servePeerNodeUpdate}
	rules["GET /api/node/update/preflight"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, serve: servePeerNodeUpdatePreflight}
	rules["GET /api/node/update/settings"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, serve: servePeerNodeUpdateSettings}
	rules["PUT /api/node/update/settings"] = peerViewRule{feature: "node.update.settings", requires: PermNodeUpdateSettings, write: servePeerNodeUpdateSettings}
	rules["GET /api/node/update-scripts"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, serve: servePeerNodeUpdateScripts}
	rules["GET /api/node/update-scripts/jobs/{id}"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, serve: servePeerNodeUpdateScripts}
	rules["POST /api/node/update-scripts"] = peerViewRule{feature: "node.update", requires: PermNodeUpdate, write: servePeerNodeUpdateScripts}
	rules["GET /api/node/service"] = peerViewRule{feature: "node.service", requires: PermNodeRead, serve: servePeerNodeService}
	rules["POST /api/node/service/restart"] = peerViewRule{feature: "node.service.manage", requires: PermNodeUpdateSettings, write: servePeerNodeService}
	rules["POST /api/node/service/autostart"] = peerViewRule{feature: "node.service.manage", requires: PermNodeUpdateSettings, write: servePeerNodeService}
	rules["GET /api/node/service/launch"] = peerViewRule{feature: "node.service", requires: PermNodeRead, serve: servePeerNodeService}
	rules["PUT /api/node/service/launch"] = peerViewRule{feature: "node.service.manage", requires: PermNodeUpdateSettings, write: servePeerNodeService}
	rules["GET /api/node/launcher"] = peerViewRule{feature: "node.service", requires: PermNodeRead, serve: servePeerNodeService}
	rules["POST /api/node/launcher/install"] = peerViewRule{feature: "node.service.manage", requires: PermNodeUpdateSettings, write: servePeerNodeService}
	rules["POST /api/node/launcher/uninstall"] = peerViewRule{feature: "node.service.manage", requires: PermNodeUpdateSettings, write: servePeerNodeService}
	// The Config tab (config_remote.go): read under node.config.read, and
	// each changed key under its class's grant, checked in the handler.
	rules["GET /api/config"] = peerViewRule{feature: "node.config", requires: PermNodeConfigRead, serve: servePeerConfig}
	rules["POST /api/config"] = peerViewRule{feature: "node.config", requires: PermNodeConfigRead, write: servePeerConfig}
	rules["PATCH /api/config"] = peerViewRule{feature: "node.config", requires: PermNodeConfigRead, write: servePeerConfig}
	rules["GET /api/harnesses/availability"] = peerViewRule{feature: "node.harnesses", requires: PermNodeHarnessesRead, serve: servePeerHarnessAvailability}
	rules["GET /api/node-summary"] = peerViewRule{feature: "node.summary", publicRead: true, summary: true, serve: servePeerSummary}
	// Usage sharing: any trusted peer may ask which gateways it may use here;
	// the answer covers only its own grants (an empty list without any).
	rules["GET /api/model-shares"] = peerViewRule{feature: "models.shares", publicRead: true, serve: servePeerModelShares}
	// A teleport dialog asks which model access the receiving group accepts
	// from the asking peer; groups it may not send agents to answer 404.
	rules["GET /api/teleport-credentials"] = peerViewRule{feature: "agents.teleport.credentials", publicRead: true, serve: servePeerTeleportCredentials}
	// The sender of a teleport onto its own Claude subscription sends the
	// token for that offer; only the offer's own sender's token is held.
	rules["POST /api/teleport-subscription"] = peerViewRule{feature: "agents.teleport.credentials", publicRead: true, write: servePeerTeleportSubscription}
	// The fleet brief, under an instance grant (fleet.go).
	rules["GET /api/fleet"] = peerViewRule{feature: "fleet", requires: PermFleetRead, serve: servePeerFleet}
	// Process runs (process_peer_runs.go): reads under the instance grant,
	// redacted; a start under its group or member grant, owned by the peer.
	rules["GET /v1/process/runs"] = peerViewRule{feature: "process.runs", requires: PermProcessRunsRead, serve: servePeerProcessRuns}
	rules["POST /v1/process/runs"] = peerViewRule{feature: "process.runs.start", requires: PermProcessRunsStart, group: true, write: servePeerProcessRuns}
	rules["GET /v1/process/runs/{id}"] = peerViewRule{feature: "process.runs", requires: PermProcessRunsRead, serve: servePeerProcessRunRead}
	rules["GET /v1/process/runs/{id}/events"] = peerViewRule{feature: "process.runs", requires: PermProcessRunsRead, serve: servePeerProcessRunRead}
	// Run manage verbs (process_peer_manage.go): on program-free runs only,
	// pause excepted, with the peer recorded as the actor.
	for _, pattern := range []string{
		"POST /v1/process/runs/{id}/pause",
		"POST /v1/process/runs/{id}/resume",
		"POST /v1/process/runs/{id}/decide",
		"POST /v1/process/runs/{id}/resolve-blocked",
		"POST /v1/process/runs/{id}/skip-wait",
		"POST /v1/process/runs/{id}/check-now",
		"POST /v1/process/runs/{id}/nodes/{node}/assign",
	} {
		rules[pattern] = peerViewRule{feature: "process.runs.manage", requires: PermProcessRunsManage, write: servePeerProcessRunManage}
	}
	// Cron jobs and trigger rules (peer_schedule.go): read, and a job
	// disabled, in the peer's reach; never authored or fired.
	rules["GET /v1/cron"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, serve: servePeerCronList}
	rules["GET /v1/cron/{id}/logs"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, serve: servePeerCronLogs}
	rules["POST /v1/cron/{id}/disable"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, write: servePeerCronDisable}
	// The peer's own jobs (peer_cron_jobs.go): messages only, rechecked at
	// every fire.
	rules["POST /v1/cron"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, write: servePeerCronCreate}
	rules["PATCH /v1/cron/{id}"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, write: servePeerCronPatch}
	rules["DELETE /v1/cron/{id}"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, write: servePeerCronDelete}
	rules["POST /v1/cron/{id}/enable"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, write: servePeerCronEnable}
	rules["POST /v1/cron/{id}/run-now"] = peerViewRule{feature: "groups.messages.schedule", requires: PermGroupsMessagesSchedule, group: true, write: servePeerCronRunNow}
	rules["GET /v1/triggers"] = peerViewRule{feature: "groups.triggers", requires: PermGroupsTriggersRead, group: true, serve: servePeerTriggers}
	rules["GET /v1/triggers/{id}"] = peerViewRule{feature: "groups.triggers", requires: PermGroupsTriggersRead, group: true, serve: servePeerTrigger}
	// A group's advisory process: read by any peer that sees the group,
	// advanced under process.advance there.
	rules["GET /api/groups/{name}/process"] = withPeerInvoke("GET /api/groups/{name}/process", peerViewRule{feature: "groups.process", requires: PermGroupsVisibilityRead, group: true, visible: true, invoke: &peerInvokeSpec{param: "name"}})
	rules["POST /api/groups/{name}/process/advance"] = withPeerInvoke("POST /api/groups/{name}/process/advance", peerViewRule{feature: "groups.process.advance", requires: PermProcessAdvance, group: true, invoke: &peerInvokeSpec{param: "name"}})
	rules["GET /api/instance"] = peerViewRule{feature: "health", requires: PermNodeRead, serve: servePeerNode}
	rules["GET /api/costs"] = peerViewRule{feature: "costs", requires: PermCostsRead, serve: servePeerGlobalRead(handleDashboardCosts)}
	// The Usage tab's Quota view reads the node's own subscription quota
	// history; it sits under the same costs grant as the Costs view. Excluding
	// a point (POST /api/usage-history/point) or ignoring a reset
	// (POST /api/usage-history/reset) stays local-only.
	rules["GET /api/usage-history"] = peerViewRule{feature: "costs", requires: PermCostsRead, serve: servePeerGrantedRead(handleDashboardUsageHistory)}
	rules["GET /api/audit"] = peerViewRule{feature: "audit", requires: PermFederationAuditRead, serve: servePeerGlobalRead(handleDashboardAudit)}
	// Any visible group takes a spawn request (spawn.request): without a spawn
	// grant it waits for this node's operator. "spawn" says the grant that
	// launches it automatically, and stays requestable.
	rules["POST /api/groups/{name}/spawn"] = peerViewRule{feature: "spawn.request", requires: PermGroupsVisibilityRead, group: true, visible: true, write: servePeerSpawn}
	rules["GET /api/spawn-requests/{id}"] = peerViewRule{feature: "spawn.request", requires: PermGroupsVisibilityRead, group: true, visible: true, serve: servePeerSpawnStatus}
	rules["GET /api/spawn-options/{name}"] = peerViewRule{feature: "spawn.request", requires: PermGroupsVisibilityRead, group: true, visible: true, serve: servePeerSpawnOptions}
	rules["feature:spawn"] = peerViewRule{feature: "spawn", requires: PermGroupsMembersSpawn, group: true, serve: servePeerSpawnOptions}
	rules["POST /api/operator-message"] = peerViewRule{feature: "messaging", requires: PermMessageDirect, group: true, write: servePeerMessage}
	// Concepts consumed by the UI, whose transports remain outside this contract.
	rules["feature:session-files"] = peerViewRule{feature: "sessions.files.read", requires: PermSessionsFilesRead, group: true}
	rules["/api/term/"] = peerViewRule{feature: "terminals", requires: PermSessionsAttach, group: true}
	rules["/api/spawn"] = peerViewRule{feature: "spawn.inline", requires: PermGroupsMembersSpawn, group: true}
	for _, action := range []struct{ tail, permission string }{{"stop", PermGroupsMembersStop}, {"resume", PermGroupsMembersResume}, {"restart", PermGroupsMembersResume}, {"sandbox-restart", PermGroupsMembersResume}, {"retire", PermGroupsMembersRetire}, {"clone", PermGroupsMembersClone}, {"move", PermAgentMove}, {"teleport", PermAgentMove}} {
		rules["POST /api/agents/{id}/"+action.tail] = peerViewRule{feature: "lifecycle." + action.tail, requires: action.permission, group: true, write: servePeerAgentAction}
	}
	// The owner of an agent's Claude subscription sends the token again after
	// this node forgot it; the owner or an unrestricted peer may instead
	// switch the agent to this node's own login.
	for _, method := range []string{"POST", "DELETE"} {
		rules[method+" /api/agents/{id}/claude-subscription"] = peerViewRule{feature: "lifecycle.claude-subscription", requires: PermGroupsMembersResume, group: true, write: servePeerAgentClaudeSubscription}
	}
	// PR links only reach a peer inside the complete (unrestricted) snapshot,
	// so the hover cards behind them are held the same way.
	rules["GET /api/pr-checks"] = peerViewRule{feature: "agents.pr", requires: PermAgentsStatusRead, unrestrictedOnly: true, serve: servePeerUnrestrictedRead(handleDashboardPRChecks)}
	rules["GET /api/pr-details"] = peerViewRule{feature: "agents.pr", requires: PermAgentsStatusRead, unrestrictedOnly: true, serve: servePeerUnrestrictedRead(handleDashboardPRDetails)}
	// The operator's lock on a group resource, under the peer's grants
	// (peer_resource_locks.go); a peer's group card lists the resources under
	// its own grant (groups.resources.read).
	rules["POST /api/resource-locks"] = peerViewRule{feature: "groups.resources.lock", requires: PermGroupsResourcesLock, group: true, write: servePeerResourceLock}
	rules["GET /api/groups/{name}/resources"] = peerViewRule{feature: "groups.resources", requires: PermGroupsResourcesRead, group: true, serve: servePeerGroupResources}
	addPeerGroupSettingsRules(rules)
	addPeerMemberRules(rules)
	addPeerSpawnCatalogRules(rules)
	addPeerNodeManageRules(rules)
	addPeerSandboxProfileRules(rules)
	addPeerLibraryRules(rules)
	addPeerGroupLaunchRules(rules)
	addPeerTransferRules(rules)
	addPeerImportRules(rules)
	addPeerGroupStructureRules(rules)
	addPeerSpawnWorktreeRules(rules)
	addPeerHumanInboxRules(rules)
	addPeerHumanChatRules(rules)
	addPeerDrawingBoardRules(rules)
	addPeerTaskboardRules(rules)
	addPeerChatRules(rules)
	addPeerHostRules(rules)
	addPeerMailboxRules(rules)
	addPeerUsageRules(rules)
	rules["feature:roster"] = peerViewRule{feature: "groups.roster", requires: PermGroupsRosterRead, group: true, serve: servePeerGroups}
	rules["feature:presence"] = peerViewRule{feature: "groups.presence", requires: PermGroupsPresenceRead, group: true, serve: servePeerGroups}
	return rules
}

type peerView struct {
	peer *db.FederationPeer
	// agent is the view's agent principal, nil for the peer's operator.
	agent      *proto.PeerViewAgent
	targetConv string
	groupName  string
	// auditDetail is a validated closed value (never request text) that
	// distinguishes otherwise identical audit labels, e.g. sandbox direction.
	auditDetail string
	// agentGrantsValue memoizes agentGrants for the request.
	agentGrantsValue map[string][]string
	agentGrantsDone  bool
}
type peerViewOmission struct {
	Requestable bool   `json:"requestable"`
	Feature     string `json:"feature"`
	Requires    string `json:"requires"`
	// Transport marks a feature the peer view never serves itself (the local
	// dashboard shell, terminals and their file links, inline spawn, access
	// requests): whether it works is decided on its own channel, so a UI
	// should not list it as "not shared".
	Transport bool `json:"transport"`
	// UnrestrictedOnly marks a feature no grant opens: only unrestricted
	// trust reaches it, so a UI names that rather than Requires.
	UnrestrictedOnly bool `json:"unrestricted_only,omitempty"`
}
type peerViewMetadata struct {
	Peer string `json:"peer"`
	// Level is the trust this node grants the reading peer ("restricted" or
	// "unrestricted"), so the peer's map can show that direction of the link
	// next to its own trust in this node.
	Level string `json:"level"`
	// Principal is "agent" for a view one of the peer's agents opened: it
	// lists only the features and grants agent peer views reach, and an
	// unrestricted Level means every grant on them, never local-operator
	// equivalence.
	Principal string             `json:"principal,omitempty"`
	Included  []string           `json:"included"`
	Omitted   []peerViewOmission `json:"omitted"`
	// Groups names, per visible group, the group-scoped grants behind the
	// controls a peer-granted route serves (peerGroupGrants).
	Groups map[string][]string `json:"groups,omitempty"`
	// Agents names, per visible agent, the grants behind its agent controls
	// held in every group it is in (peerAgentGrants).
	Agents map[string][]string `json:"agents,omitempty"`
}

// unrestricted reports a view that acts as this node's operator: the
// operator of a peer this node trusts unrestricted, never one of its agents.
func (v *peerView) unrestricted() bool {
	return v != nil && v.agent == nil && db.FederationPeerUnrestricted(v.peer.InstanceID)
}

func (v *peerView) allows(rule peerViewRule, groupID int64) bool {
	if rule.unrestrictedOnly {
		return v.unrestricted()
	}
	if rule.byLink || rule.humanChat && (v == nil || !theChat.Routes.PeerHumanOpen(v.peer.InstanceID)) {
		return false
	}
	if v != nil && rule.accessRequest {
		return peerHasAccess(v.peer.InstanceID)
	}
	if v == nil || rule.publicRead {
		return true
	}
	if rule.requires == "local_only" {
		return false
	}
	if rule.visible {
		return fedPeerGroupVisible(v.peer.InstanceID, groupID)
	}
	if rule.group {
		return fedPeerAllows(v.peer.InstanceID, groupID, rule.requires) ||
			slices.ContainsFunc(rule.orGrants, func(slug string) bool { return fedPeerAllows(v.peer.InstanceID, groupID, slug) })
	}
	return fedPeerHoldsUnscoped(v.peer.InstanceID, rule.requires)
}
func (v *peerView) metadata() peerViewMetadata {
	out := peerViewMetadata{Peer: peerDisplay(v.peer), Level: db.FederationTrustRestricted, Included: []string{}, Omitted: []peerViewOmission{}}
	if db.FederationPeerUnrestricted(v.peer.InstanceID) {
		out.Level = db.FederationTrustUnrestricted
	}
	var agentFeatures, agentSlugs map[string]bool
	if v.agent != nil {
		out.Principal = "agent"
		agentFeatures, agentSlugs = agentPeerViewMetadataScope()
	}
	groups, _ := db.ListAgentGroups()
	hasAccess := peerHasAccess(v.peer.InstanceID)
	features := map[string]peerViewRule{}
	for _, rule := range peerViewRules() {
		if rule.byLink {
			continue
		}
		features[rule.feature] = rule
	}
	for _, rule := range features {
		if agentFeatures != nil && !agentFeatures[rule.feature] {
			continue
		}
		allowed := v.allows(rule, 0)
		if rule.group {
			for _, g := range groups {
				if !g.IsArchived() && v.allows(rule, g.ID) {
					allowed = true
					break
				}
			}
		}
		// A feature whose transport is local-only is always omitted, even if the
		// peer holds its related federation grant (e.g. terminal attach).
		if rule.serve == nil && rule.write == nil {
			allowed = false
		}
		if allowed {
			out.Included = append(out.Included, rule.feature)
		} else {
			_, requestable := requestablePeerPermission(rule.requires)
			requestable = requestable && !rule.unrestrictedOnly && !rule.accessRequest && !rule.visible && !rule.publicRead && (rule.serve != nil || rule.write != nil) && hasAccess
			out.Omitted = append(out.Omitted, peerViewOmission{Feature: rule.feature, Requires: rule.requires, Requestable: requestable, Transport: rule.serve == nil && rule.write == nil, UnrestrictedOnly: rule.unrestrictedOnly})
		}
	}
	out.Groups = peerGroupGrants(v.peer.InstanceID, groups)
	out.Agents = v.agentGrants(groups)
	if agentSlugs != nil {
		out.Groups, out.Agents = filterGrantLists(out.Groups, agentSlugs), filterGrantLists(out.Agents, agentSlugs)
		out.Groups, out.Agents = footprintGrantLists(v.agent, groups, out.Groups, out.Agents)
	}
	sort.Strings(out.Included)
	sort.Slice(out.Omitted, func(i, j int) bool { return out.Omitted[i].Feature < out.Omitted[j].Feature })
	return out
}

type peerViewResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (w *peerViewResponse) Header() http.Header { return w.header }
func (w *peerViewResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *peerViewResponse) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.body.Write(b)
}

// Flush lets a streaming handler run against the buffer (a peer view job);
// its reply goes out whole.
func (w *peerViewResponse) Flush() {}

func (w *peerViewResponse) statusCode() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *peerViewResponse) addMetadata(meta peerViewMetadata) {
	var obj map[string]any
	if json.Unmarshal(w.body.Bytes(), &obj) != nil || obj == nil {
		return
	}
	obj["peer_view"] = meta
	w.body.Reset()
	_ = json.NewEncoder(&w.body).Encode(obj)
	w.Header().Del("Content-Length")
}

// Instance grants authorize the entire concept; scoped group grants never
// imply costs or audit visibility. Only these read handlers use dashboard auth
// internally after the independent peer check. No mutation can take this path.
func servePeerGlobalRead(next http.HandlerFunc) func(http.ResponseWriter, *http.Request, *peerView, peerViewRule) {
	return func(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
		if !v.allows(rule, 0) {
			writeJSON(w, 200, map[string]any{"rows": []any{}})
			return
		}
		r = r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true))
		next(w, r)
	}
}

// servePeerGrantedRead runs a local dashboard read whose response has no
// empty "rows" shape to fall back to; a peer without the grant gets a 403.
func servePeerGrantedRead(next http.HandlerFunc) func(http.ResponseWriter, *http.Request, *peerView, peerViewRule) {
	return func(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
		if !v.allows(rule, 0) {
			writeError(w, 403, "permission", "requires "+rule.requires)
			return
		}
		next(w, r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)))
	}
}

// servePeerUnrestrictedRead runs a local dashboard read for a peer whose
// rule only unrestricted trust holds; anyone else gets the 403 naming it.
func servePeerUnrestrictedRead(next http.HandlerFunc) func(http.ResponseWriter, *http.Request, *peerView, peerViewRule) {
	return func(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
		if !v.allows(rule, 0) {
			writeError(w, 403, "permission", "requires unrestricted trust ("+rule.requires+")")
			return
		}
		next(w, r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)))
	}
}
func servePeerNode(w http.ResponseWriter, _ *http.Request, v *peerView, rule peerViewRule) {
	out := map[string]any{}
	if v.allows(rule, 0) {
		out["node"] = localNodeMetadata()
	}
	writeJSON(w, 200, out)
}

// servePeerAsLocal runs a dashboard route with no peer grant of its own for a
// peer this node trusts unrestricted, through this node's own handler as the
// local operator's request would; any other peer is refused.
func servePeerAsLocal(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
	if !v.allows(rule, 0) {
		writeError(w, 403, "peer_view_local_only", "endpoint is local-only")
		return
	}
	peerDashboardMux().ServeHTTP(w, r.Clone(context.WithValue(withImportForwarded(r.Context()), remoteAuthedCtxKey{}, true)))
}

func servePeerSnapshot(w http.ResponseWriter, r *http.Request, v *peerView, _ peerViewRule) {
	if v.unrestricted() {
		// Unrestricted trust grants complete collection visibility, while route
		// classification still limits the available actions.
		ctx := context.WithValue(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true), peerSnapshotCtxKey{}, true)
		handleDashboardSnapshot(w, r.Clone(ctx))
		return
	}
	out, err := v.snapshot()
	if err != nil {
		writeError(w, 503, "snapshot_unavailable", "shared status unavailable")
		return
	}
	writeJSON(w, 200, out)
}
func servePeerGroups(w http.ResponseWriter, _ *http.Request, v *peerView, _ peerViewRule) {
	groups, _, err := v.groups()
	if err != nil {
		writeError(w, 503, "snapshot_unavailable", "shared status unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"groups": groups})
}
func servePeerGroup(w http.ResponseWriter, r *http.Request, v *peerView, _ peerViewRule) {
	groups, _, err := v.groups()
	if err != nil {
		writeError(w, 503, "snapshot_unavailable", "shared status unavailable")
		return
	}
	for _, g := range groups {
		if g.Name == r.PathValue("name") {
			writeJSON(w, 200, map[string]any{"group": g})
			return
		}
	}
	writeError(w, 404, "not_found", "object not found")
}
func servePeerAgent(w http.ResponseWriter, r *http.Request, v *peerView, _ peerViewRule) {
	_, agents, err := v.groups()
	if err != nil {
		writeError(w, 503, "snapshot_unavailable", "shared status unavailable")
		return
	}
	for _, a := range agents {
		if a.AgentID == r.PathValue("id") {
			writeJSON(w, 200, map[string]any{"agent": a})
			return
		}
	}
	writeError(w, 404, "not_found", "object not found")
}
func servePeerMessage(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
	var in struct {
		To      string `json:"to"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, operatorMessageMaxBody+4096)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, 400, "invalid_arg", "expected to, subject and nonempty body within message limits")
		return
	}
	// An announcement to every live agent (the palette's Announce) has no
	// peer grant: only an unrestricted peer sends it, as this node's operator
	// does. Every other message stays a remote operator's, under its grant.
	var announce struct {
		AllLive bool `json:"all_live"`
	}
	if json.Unmarshal(raw, &announce) == nil && announce.AllLive && v.unrestricted() {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		servePeerAsLocal(w, r, v, peerViewRule{feature: "local_dashboard", requires: "local_only", unrestrictedOnly: true})
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > operatorMessageMaxBody || len([]rune(in.Subject)) > operatorMessageMaxSubject {
		writeError(w, 400, "invalid_arg", "expected to, subject and nonempty body within message limits")
		return
	}
	// Resolve only the filtered roster: an invisible target yields no candidates
	// and no names, regardless of aliases or ambiguous local selectors.
	_, agents, err := v.groups()
	if err != nil {
		writeError(w, 503, "snapshot_unavailable", "shared status unavailable")
		return
	}
	var target *db.Agent
	for _, a := range agents {
		if a.AgentID == in.To {
			target, _ = db.GetAgent(a.AgentID)
			break
		}
	}
	if target == nil {
		writeError(w, 404, "not_found", "object not found")
		return
	}
	groups, _ := db.ListGroupsForConv(target.CurrentConvID)
	var gid int64
	var visible string
	for _, g := range groups {
		if fedPeerGroupVisible(v.peer.InstanceID, g.ID) && visible == "" {
			visible = g.Name
		}
		if v.allows(rule, g.ID) {
			gid = g.ID
			break
		}
	}
	v.targetConv = target.CurrentConvID
	v.groupName = visible
	if gid == 0 {
		writeError(w, 403, "permission", fmt.Sprintf("requires %s for group:%s", rule.requires, visible))
		return
	}
	if g, _ := db.GetAgentGroupByID(gid); g != nil {
		v.groupName = g.Name
	}
	name := "operator"
	id, err := db.InsertFederationInboundMessage(&db.AgentMessage{GroupID: gid, ToConv: target.CurrentConvID, Subject: in.Subject, Body: fedRemoteBanner("operator", peerDisplay(v.peer), v.peer.InstanceID) + in.Body, ToRecipients: []string{target.CurrentConvID}}, db.FederationInbound{EnvelopeID: uuid.NewString(), FromInstance: v.peer.InstanceID, FromName: name}, time.Now().Add(24*time.Hour), core.RegularAgentMessageQueueLimit, nil)
	if err != nil {
		if full, ok := agentMessageQueueFull(err); ok {
			core.WriteQueueFull(w, target.CurrentConvID, full)
			return
		}
		writeError(w, 500, "io", "could not queue message")
		return
	}
	enqueueDeliveryForConv(target.CurrentConvID)
	writeJSON(w, 202, map[string]any{"id": id, "queued": true, "to": target.AgentID})
}
