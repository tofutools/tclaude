package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/conv"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/claude/startupctx"
)

// Mutating endpoints for the dashboard. These live on the loopback
// HTTP server (alongside /api/snapshot) and are gated by the same
// dashboard cookie + Origin/Referer pinning that protects reads.
//
// Why not just call /v1/groups/...? Those endpoints are mounted on
// the daemon's Unix socket and authenticate via SO_PEERCRED — the
// browser can't speak that. So the dashboard server gets parallel
// endpoints that internally call the same db.* helpers.
//
// Same threat model as the rest of the loopback HTTP surface: the
// per-process random session token guards against drive-by browser
// tabs, but a same-user process with /proc access can scrape the
// cookie. Documented and accepted in dashboard.go.
//
// All mutations record `<human-dashboard>` as the granter on
// audit-trail columns (agent_group_owners.granted_by) — the
// dashboard is human-only by definition; agents talk to /v1/.

const dashboardGranter = "<human-dashboard>"

// dashboardSudoGranter is the audit label for proactive sudo grants
// minted via POST /api/sudo. Distinct from dashboardGranter so a
// forensic query can tell "human typed permissions grant in the
// dashboard" apart from "human proactively elevated alice for 5m"
// — different operations with different blast radius.
const dashboardSudoGranter = "<human-dashboard>:proactive"

// registerDashboardEditRoutes wires the mutation endpoints onto the
// loopback mux. Called from registerDashboardRoutes.
func registerDashboardEditRoutes(mux *http.ServeMux) {
	registerDashboardGroupRoutes(mux)
	mux.HandleFunc("/api/agents/", handleDashboardAgentsAPI)
	mux.HandleFunc("/api/agent-generations/", handleDashboardAgentGenerationDelete)
	mux.HandleFunc("/api/worktrees", handleDashboardWorktreesAPI)
	mux.HandleFunc("/api/git-repositories", handleDashboardGit)
	mux.HandleFunc("/api/git-repositories/batch", handleDashboardGitBatch)
	mux.HandleFunc("/api/worktrees/progress", dashboardWorktreeProgressAPI)
	mux.HandleFunc("/api/worktrees/cleanup", handleDashboardWorktreeCleanup)
	mux.HandleFunc("/api/jump/", handleDashboardJumpAPI)
	mux.HandleFunc("/api/hide/", handleDashboardHideAPI)
	mux.HandleFunc("/api/term/", handleDashboardTermAPI)
	mux.HandleFunc("/api/open-window/", handleDashboardOpenWindowAPI)
	mux.HandleFunc("/api/scribe", handleDashboardScribeAPI)
	mux.HandleFunc("GET /api/companion/{agent}/peek", handleDashboardCompanionPeek)
	mux.HandleFunc("GET /api/companion/{agent}/speech", handleDashboardCompanionSpeech)
	mux.HandleFunc("GET /api/steward/alternatives", asDashboardHuman(handleStewardAlternatives))
	mux.HandleFunc("POST /api/steward/alternatives", asDashboardHuman(handleStewardAlternatives))
	mux.HandleFunc("PATCH /api/steward/alternatives/{id}", asDashboardHuman(handleStewardAlternatives))
	mux.HandleFunc("DELETE /api/steward/alternatives/{id}", asDashboardHuman(handleStewardAlternatives))
	mux.HandleFunc("POST /api/steward/directory", asDashboardHuman(handleStewardLifecycle))
	mux.HandleFunc("POST /api/steward/stop", asDashboardHuman(handleStewardLifecycle))
	mux.HandleFunc("POST /api/steward/remove", asDashboardHuman(handleStewardRemove))
	mux.HandleFunc("POST /api/steward/start", asDashboardHuman(handleStewardStart))
	mux.HandleFunc("POST /api/steward/check", asDashboardHuman(handleStewardCheck))
	mux.HandleFunc("GET /api/steward/handover", asDashboardHuman(handleStewardHandoverPreview))
	mux.HandleFunc("POST /api/steward/switch", asDashboardHuman(handleStewardSwitch))
	mux.HandleFunc("POST /api/steward/switch/cleanup", asDashboardHuman(handleStewardCleanup))
	mux.HandleFunc("POST /api/steward/handover", asDashboardHuman(handleStewardHandover))
	mux.HandleFunc("POST /api/steward/step-down", asDashboardHuman(handleStewardStepDown))
	mux.HandleFunc("POST /api/steward/roster/remove", asDashboardHuman(handleStewardRosterRemove))
	mux.HandleFunc("GET /api/steward/default-permissions", asDashboardHuman(handleStewardDefaultPermissionsGet))
	mux.HandleFunc("PUT /api/steward/default-permissions", asDashboardHuman(handleStewardDefaultPermissionsPut))
	mux.HandleFunc("POST /api/companion/view", handleDashboardCompanionView)
	mux.HandleFunc("POST /api/companion/presence", handleDashboardCompanionPresence)
	mux.HandleFunc("GET /api/knowledge/source", handleDashboardKnowledgeSourceGet)
	mux.HandleFunc("POST /api/knowledge/source", handleDashboardKnowledgeSourcePost)
	mux.HandleFunc("POST /api/companion/capture/{id}", handleDashboardCompanionCapture)
	mux.HandleFunc("POST /api/companion/marks/dismiss", handleDashboardMarksDismissAll)
	mux.HandleFunc("POST /api/companion/marks/{id}/dismiss", handleDashboardMarkEnd(db.MarkStateDismissed))
	mux.HandleFunc("POST /api/companion/marks/{id}/acknowledge", handleDashboardMarkEnd(db.MarkStateAcknowledged))
	mux.HandleFunc("POST /api/companion/marks/{id}/reply", handleDashboardMarkReply)
	mux.HandleFunc("/api/term-ws/", handleDashboardTermWS)
	mux.HandleFunc("/api/group-term-ws/", handleDashboardGroupTermWS)
	mux.HandleFunc("/api/open-window-ws/", handleDashboardOpenWindowWS)
	mux.HandleFunc("/api/spawn-focus-ws/", handleDashboardSpawnFocusWS)
	mux.HandleFunc("/api/pick-directory", handleDashboardPickDirAPI)
	mux.HandleFunc("/api/browse-directories", handleDashboardBrowseDirsAPI)
	mux.HandleFunc("/api/create-directory", handleDashboardCreateDirAPI)
	mux.HandleFunc("/api/rename-directory", handleDashboardRenameDirAPI)
	mux.HandleFunc("/api/delete-directory", handleDashboardDeleteDirAPI)
	mux.HandleFunc("/api/pending/focus/", handleDashboardPendingFocusAPI)
	mux.HandleFunc("/api/pending/delete/", handleDashboardPendingDeleteAPI)
	mux.HandleFunc("/api/sudo", handleDashboardSudoAPI)
	mux.HandleFunc("/api/sudo/", handleDashboardSudoAPI)
	mux.HandleFunc("/api/permissions", handleDashboardPermissionsAPI)
	mux.HandleFunc("GET /api/permissions/scope-values", handleDashboardPermissionScopeValues)
	mux.HandleFunc("GET /api/permissions/limit", handleDashboardPermissionLimit)
	mux.HandleFunc("POST /api/permissions/sources", handleDashboardPermissionSources)
	mux.HandleFunc("GET /api/permissions/held-back", handleDashboardPermissionsHeldBack)
	mux.HandleFunc("/api/config", handleDashboardConfigAPI)
	mux.HandleFunc("/api/cost-factor", handleDashboardCostFactorAPI)
	mux.HandleFunc("/api/notifications", handleDashboardNotificationsAPI)
	mux.HandleFunc("/api/browser-notifications", handleDashboardBrowserNotifications)
	registerPushRoutes(mux)
	mux.HandleFunc("/api/claude-settings/default-model", handleDashboardClaudeDefaultModel)
	mux.HandleFunc("/api/spawn/effective-sandbox", handleDashboardSpawnEffectiveSandbox)
	mux.HandleFunc("/api/slop/volumes", handleDashboardSlopVolumesAPI)
	mux.HandleFunc("/api/slop/channel", handleDashboardSlopChannelAPI)
	mux.HandleFunc("/api/slop/nowplaying", handleDashboardSlopNowPlayingAPI)
	mux.HandleFunc("/api/dashboard/prefs", handleDashboardPrefsAPI)
	theProcesses.Routes.RegisterSnippets(mux)
	mux.HandleFunc("/api/cleanup/", handleDashboardCleanup)
	mux.HandleFunc("/api/shutdown", handleShutdown)
	mux.HandleFunc("/api/power-on", handlePowerOn)
	mux.HandleFunc("POST /api/groups/{name}/shutdown", groupRoute(handleGroupShutdown))
	mux.HandleFunc("POST /api/groups/{name}/power-on", groupRoute(handleGroupPowerOn))
	mux.HandleFunc("/api/agent-windows", handleAgentWindows)
	mux.HandleFunc("/api/background-terminals", handleDashboardBackgroundTerminals)
	mux.HandleFunc("/api/terminal-diag", handleTerminalDiag)
	mux.HandleFunc("/api/background-terminals/kill", handleDashboardBackgroundTerminalKill)
	mux.HandleFunc("/api/shells/kill", handleDashboardShellKill)
	mux.HandleFunc("/api/export-jobs/", handleDashboardExportJobsAPI)
	mux.HandleFunc("/api/human-messages/read", handleDashboardHumanMessagesRead)
	mux.HandleFunc("/api/human-messages/clear", handleDashboardHumanMessagesClear)
	mux.HandleFunc("/api/human-messages/delete", handleDashboardHumanMessagesDelete)
	mux.HandleFunc("/api/human-messages/reply", handleDashboardHumanMessagesReply)
	mux.HandleFunc("/api/human-messages/dismiss", handleDashboardHumanMessagesDismiss)
	mux.HandleFunc("/api/human-messages/action", handleDashboardHumanMessageAction)
	mux.HandleFunc("/api/human-messages/", handleDashboardHumanMessageAttachment)
	mux.HandleFunc("GET /api/chat-posts/{post}/file-links/{n}", theChat.Routes.FileLink)
	mux.HandleFunc("/api/pr-checks", handleDashboardPRChecks)
	mux.HandleFunc("/api/pr-details", handleDashboardPRDetails)
	mux.HandleFunc("/api/open-prs/tracked-authors", handleDashboardTrackedPRAuthors)
	registerDashboardCronRoutes(mux)
	registerDashboardExternalStewardRoutes(mux)
	registerDashboardGitProgramRoutes(mux)
	registerDashboardStandingOrderRoutes(mux)
	registerDashboardTriggerRoutes(mux)
	registerDashboardMessageRoutes(mux)
	registerDashboardOperatorMessageRoutes(mux)
	registerDashboardDrawingBoardRoutes(mux)
	registerDashboardMailboxRoutes(mux)
	registerDashboardAccessRequestRoutes(mux)
	mux.HandleFunc("POST /api/broker-refusals/dismiss", handleDashboardBrokerRefusalsDismiss)
	registerDashboardLists(mux)
	registerDashboardTemplateRoutes(mux)
	registerDashboardSpawnProfileRoutes(mux)
	registerDashboardSandboxProfileRoutes(mux)
	mux.HandleFunc("/api/relaunch-policy", dashboardHumanRoute(serveRelaunchPolicy))
	registerDashboardUsageRuleRoutes(mux)
	registerDashboardRoleRoutes(mux)
	mux.HandleFunc("/api/saved-prompts", dashboardHumanRoute(handleSavedPrompts))
	mux.HandleFunc("/api/saved-prompts/{name}", dashboardHumanRoute(handleSavedPromptByName))
	// The right panel's library: rename any kind, and move items between
	// nodes as config bundles.
	mux.HandleFunc("POST /api/library/rename", dashboardHumanRoute(handleLibraryRename))
	mux.HandleFunc("GET /api/config-bundle/export", dashboardHumanRoute(handleConfigBundleExport))
	mux.HandleFunc("POST /api/config-bundle/import", dashboardHumanRoute(handleConfigBundleImport))
	registerDashboardSpawnAttachmentRoutes(mux)
	registerDashboardQueuedSpawnRoutes(mux)
	registerDashboardSpawnQueueRoutes(mux)
	registerDashboardPluginRoutes(mux)
	registerRemoteAccessAdminRoutes(mux)
}

// handleDashboardGroupsCreate is the cookie-auth twin of POST /v1/groups.
// Delegates to handleGroups after stamping a synthetic human peer — the
// cookie+Origin pin is the human-consent layer; requirePermission then
// sees a classHuman caller (asDashboardHumanPeer sets DashboardHuman).
// Registered as `POST /api/groups`, so the mux rejects other methods.
func handleDashboardGroupsCreate(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	handleGroups(w, asDashboardHumanPeer(r))
}

// handleDashboardGroupImport is the cookie-auth twin of POST
// /v1/groups/import — the dashboard's "⤒ import" button. It delegates to
// the SHARED, permission-checked handleGroupImport after stamping a
// synthetic human peer with asDashboardHumanPeer, exactly as the export
// route does (commit 6a1ade5): the cookie + Origin pin is the
// human-consent layer, and routing through the shared handler keeps the
// groups.import slug structurally enforced on every path. handleGroupImport
// reads the multipart upload (an "archive" file part + into / as fields)
// the browser posts. Registered as `POST /api/groups/import`.
func handleDashboardGroupImport(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	handleGroupImport(w, asDashboardHumanPeer(r))
}

// handleDashboardGroupImportInspect is the cookie-auth twin of POST
// /v1/groups/import/inspect — the dashboard import preview. It delegates
// to the shared, permission-checked handleGroupImportInspect after
// stamping a synthetic human peer; the dashboard calls it the moment a
// .zip is picked to render the manifest summary + collision report.
// Writes nothing. Registered as `POST /api/groups/import/inspect`.
func handleDashboardGroupImportInspect(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	handleGroupImportInspect(w, asDashboardHumanPeer(r))
}

// handleDashboardJumpAPI dispatches:
//
//	POST /api/jump/{conv}    → focus the agent's tmux-attached terminal
//
// Resolves the conv to its alive tmux session row daemon-side and
// calls session.TryFocusAttachedSession (per-platform: AppleScript /
// wmctrl / PowerShell). Best-effort — the helper logs but doesn't
// return errors; we 204 on dispatch and 404 only when the conv has
// no live session at all.
func handleDashboardJumpAPI(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/jump/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		http.Error(w, "expected /api/jump/{conv}", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if len(parts) > 1 && parts[1] != "" {
		http.Error(w, "unknown subpath /api/jump/{conv}/"+parts[1], http.StatusNotFound)
		return
	}
	convSelector := parts[0]
	if u, err := url.PathUnescape(convSelector); err == nil {
		convSelector = u
	}
	res, _, err := agentwire.ResolveSelector(convSelector)
	if err != nil {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
		return
	}
	sess := pickAliveSession(res.ConvID)
	if sess == nil {
		http.Error(w, "no live tmux session for "+short8(res.ConvID), http.StatusNotFound)
		return
	}
	// Pass the session ID explicitly so the WSL focus path can match
	// "tclaude:<id>" titles. Plain TryFocusAttachedSession reads the
	// id from $TCLAUDE_SESSION_ID, which the daemon doesn't set.
	session.TryFocusAttachedSessionWithID(sess.TmuxSession, sess.ID)
	w.WriteHeader(http.StatusNoContent)
}

// hideAgentResp is the wire shape returned by POST /api/hide/{conv}.
// Detached is the number of tmux clients dismissed — 0 when the agent
// had no window open, the idempotent no-op the dashboard toasts as
// "already hidden".
type hideAgentResp struct {
	ConvID   string `json:"conv_id"`
	Detached int    `json:"detached"`
}

// handleDashboardHideAPI dispatches:
//
//	POST /api/hide/{conv}    → detach the agent's tmux-attached terminal
//
// The per-agent twin of POST /api/jump/{conv}: where jump RAISES the
// agent's terminal window, hide DISMISSES it. It runs the exact
// per-agent op the bulk "windows" button performs for direction
// "unfocus" — detachAgentWindows (see window_focus.go) — scoped to one
// agent: `tmux detach-client` for every client attached to the
// session.
//
// Window-only: the agent PROCESS is never touched. It keeps running,
// and the window can be brought back at any time with focus.
//
// Idempotent by construction: an agent whose session already has no
// client attached detaches zero clients and reports detached:0 — a
// clean no-op, never an error. 404 only when the conv has no live
// session at all (the same boundary handleDashboardJumpAPI draws).
func handleDashboardHideAPI(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/hide/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		http.Error(w, "expected /api/hide/{conv}", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if len(parts) > 1 && parts[1] != "" {
		http.Error(w, "unknown subpath /api/hide/{conv}/"+parts[1], http.StatusNotFound)
		return
	}
	convSelector := parts[0]
	if u, err := url.PathUnescape(convSelector); err == nil {
		convSelector = u
	}
	res, _, err := agentwire.ResolveSelector(convSelector)
	if err != nil {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
		return
	}
	sess := pickAliveSession(res.ConvID)
	if sess == nil {
		http.Error(w, "no live tmux session for "+short8(res.ConvID), http.StatusNotFound)
		return
	}
	n, err := detachAgentWindows(sess)
	if err != nil {
		http.Error(w, "detach windows: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, hideAgentResp{ConvID: res.ConvID, Detached: n})
}

// dashboardAgentVerb is one /api/agents/{conv}/{verb} action. methods, when
// set, is checked before serve and answers anything else with 405 and
// "<METHOD> only" ("GET or POST only" for two); an empty list leaves the
// method to the handler.
type dashboardAgentVerb struct {
	methods []string
	serve   func(w http.ResponseWriter, r *http.Request, convSelector, verb string)
}

// dashboardAgentTwin adapts a handler of a resolved agent: it resolves the
// selector, answering 404 "resolve agent: ..." when that fails.
func dashboardAgentTwin(h func(w http.ResponseWriter, r *http.Request, convID string)) func(http.ResponseWriter, *http.Request, string, string) {
	return func(w http.ResponseWriter, r *http.Request, convSelector, _ string) {
		res, _, err := agentwire.ResolveSelector(convSelector)
		if err != nil {
			http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
			return
		}
		h(w, r, res.ConvID)
	}
}

// bySelector adapts a handler that resolves the selector itself.
func bySelector(h func(w http.ResponseWriter, r *http.Request, convSelector string)) func(http.ResponseWriter, *http.Request, string, string) {
	return func(w http.ResponseWriter, r *http.Request, convSelector, _ string) { h(w, r, convSelector) }
}

var (
	getOnly  = []string{http.MethodGet}
	postOnly = []string{http.MethodPost}
)

// dashboardAgentVerbs are the dashboard's per-agent actions. Most are the
// cookie-auth twins of a /v1/agent/{conv}/... route.
var dashboardAgentVerbs = map[string]dashboardAgentVerb{
	"status": {getOnly, func(w http.ResponseWriter, _ *http.Request, sel, _ string) {
		writeDashboardTerminalAgentStatus(w, sel)
	}},
	"debug-export": {getOnly, dashboardAgentTwin(func(w http.ResponseWriter, _ *http.Request, convID string) {
		writeAgentDebugExport(w, convID, true)
	})},
	"stop":            {postOnly, bySelector(dashboardStopAgent)},
	"resume":          {postOnly, dashboardAgentTwin(dashboardResumeAgent)},
	"restart":         {postOnly, bySelector(dashboardRestartAgent)},
	"sandbox-restart": {postOnly, bySelector(dashboardSandboxRestartAgent)},
	"fast-mode/enable": {postOnly, func(w http.ResponseWriter, r *http.Request, sel, _ string) {
		dashboardSetCodexFastModeAgent(w, r, sel, true)
	}},
	"fast-mode/disable": {postOnly, func(w http.ResponseWriter, r *http.Request, sel, _ string) {
		dashboardSetCodexFastModeAgent(w, r, sel, false)
	}},
	"sandbox": {[]string{http.MethodGet, http.MethodPost}, bySelector(dashboardSandboxImplementationAgent)},
	// Deprecated spelling of "sandbox"; an older dashboard reaching this
	// node over federation still calls it.
	"sandbox-impl": {[]string{http.MethodGet, http.MethodPost}, bySelector(dashboardSandboxImplementationAgent)},
	"clone":        {postOnly, dashboardAgentTwin(dashboardCloneAgent)},
	// The operator's morph: the same handler and body as
	// POST /v1/agent/{sel}/morph, with the dashboard human as actor.
	"morph": {nil, func(w http.ResponseWriter, r *http.Request, sel, _ string) {
		res, _, err := agentwire.ResolveSelector(sel)
		if err != nil {
			writeError(w, http.StatusNotFound, "not_found", "resolve agent: "+err.Error())
			return
		}
		handleAgentMorph(w, asDashboardHumanPeer(r), res.ConvID)
	}},
	"claude-subscription": {nil, bySelector(dashboardAgentClaudeSubscription)},
	"reincarnate":         {postOnly, dashboardAgentTwin(dashboardReincarnateAgent)},
	"compact":             {postOnly, dashboardAgentTwin(dashboardCompactAgent)},
	"interrupt":           {postOnly, dashboardAgentTwin(dashboardInterruptAgent)},
	"context-info":        {getOnly, dashboardAgentTwin(dashboardAgentContextInfo)},
	"prs":                 {[]string{http.MethodGet, http.MethodPost}, dashboardAgentTwin(dashboardAgentPRs)},
	"rename":              {postOnly, dashboardAgentTwin(dashboardRenameAgent)},
	"worktree":            {getOnly, bySelector(dashboardAgentWorktree)},
	"dependents":          {getOnly, bySelector(dashboardAgentDependents)},
	"promote":             {nil, dashboardEnrollmentVerb},
	"retire":              {nil, dashboardEnrollmentVerb},
	"reinstate":           {nil, dashboardEnrollmentVerb},
	"notify":              {postOnly, dashboardAgentTwin(dashboardSetAgentNotify)},
	"tags":                {postOnly, dashboardAgentTwin(dashboardSetAgentTags)},
	"task":                {postOnly, dashboardAgentTwin(dashboardSetAgentTask)},
	"remote-control":      {postOnly, dashboardAgentTwin(dashboardRemoteControlAgent)},
	"export":              {postOnly, bySelector(dashboardCreateExport)},
	"exports": {[]string{http.MethodGet, http.MethodDelete}, func(w http.ResponseWriter, r *http.Request, sel, _ string) {
		if r.Method == http.MethodGet {
			dashboardListExports(w, sel)
			return
		}
		dashboardClearExports(w, sel)
	}},
}

// handleDashboardAgentsAPI dispatches:
//
//	DELETE /api/agents/{conv}              → wipe the conversation + orphan-clean
//	POST   /api/agents/{conv}/stop         → soft exit / force kill
//	POST   /api/agents/{conv}/resume       → wake (resume tmux pane)
//	POST   /api/agents/{conv}/restart      → stop + resume the same conversation
//	POST   /api/agents/{conv}/clone        → fork a sibling (cookie-auth twin)
//	POST   /api/agents/{conv}/reincarnate  → spawn successor + soft-exit original
//	POST   /api/agents/{conv}/compact      → the harness's compact, as POST /v1/agent/{conv}/compact
//	POST   /api/agents/{conv}/task         → set/clear task-reference link
//	GET    /api/agents/{conv}/status       → compact standalone-terminal status
//	GET    /api/agents/{conv}/debug-export → download recorded launch configuration
//
// Behaviour:
//   - Runs conv.DeleteAgentAllGenerations (unlinks .jsonl, drops conv_index
//     row, strips sessions-index.json, writes sync tombstone) — and when the
//     conv is an agent's head generation, sweeps its predecessor generations
//     too (JOH-26 PR3d), so a multi-generation actor leaves nothing orphaned.
//   - Always: drops every agent_group_members / agent_group_owners /
//     agent_permissions row referencing this conv-id, so the dashboard
//     listing actually drops the row instead of leaving a "(unknown)"
//     ghost. Without this, a re-delete attempt would 404 in the
//     resolver (no conv-index row to match) and the entry would be
//     un-removable.
//
// Accepts either the resolver-friendly selector (if the agent still
// exists) or a raw UUID-shaped conv-id (for cleaning up orphans whose
// conv-index row is already gone).
func handleDashboardAgentsAPI(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/agents/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		http.Error(w, "expected /api/agents/{conv}", http.StatusNotFound)
		return
	}
	convSelector := parts[0]
	if u, err := url.PathUnescape(convSelector); err == nil {
		convSelector = u
	}
	if len(parts) > 1 && parts[1] != "" {
		v, ok := dashboardAgentVerbs[parts[1]]
		if !ok {
			http.Error(w, "unknown subpath /api/agents/{conv}/"+parts[1], http.StatusNotFound)
			return
		}
		if len(v.methods) > 0 && !slices.Contains(v.methods, r.Method) {
			http.Error(w, strings.Join(v.methods, " or ")+" only", http.StatusMethodNotAllowed)
			return
		}
		v.serve(w, r, convSelector, parts[1])
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "DELETE only", http.StatusMethodNotAllowed)
		return
	}

	// Try to resolve normally; if it works we get a canonical
	// conv-id. If the resolver fails (no conv-index row, no
	// membership row pointing to this conv), accept the raw input as
	// long as it's UUID-shaped — needed for cleaning up orphans whose
	// conv-index row is already gone. The raw path is gated on shape
	// so we don't blindly run DELETE WHERE conv_id = '<arbitrary>'.
	//
	// NOTE: this path resolves a predecessor selector FORWARD to the actor's
	// live head — deleting a specific past generation goes through the
	// dedicated DELETE /api/agent-generations/{conv} endpoint instead, which
	// never resolves forward and refuses the live head.
	var convID string
	if res, _, err := agentwire.ResolveSelector(convSelector); err == nil {
		convID = res.ConvID
	} else if clcommon.IsValidUUID(convSelector) {
		convID = convSelector
	} else {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
		return
	}

	// Optional ?delete_worktree=1 (the delete-agent modal's checkbox)
	// also removes the git worktree this agent worked in. Resolve it
	// BEFORE the purge — DeleteConvByID wipes the session rows the
	// resolution reads from. The repo's main worktree and any worktree
	// a surviving agent still uses are left alone (worktree_cleanup.go).
	query := r.URL.Query()
	delWorktree := query.Get("delete_worktree") == "1" ||
		query.Get("delete_worktree") == "true"
	_, hasExpectedWorktree := query["expected_worktree"]
	if hasExpectedWorktree && !delWorktree {
		http.Error(w, "expected_worktree requires delete_worktree=1", http.StatusBadRequest)
		return
	}
	var expectedWorktreePath string
	if hasExpectedWorktree {
		expectedWorktreePath = query.Get("expected_worktree")
		if expectedWorktreePath == "" {
			http.Error(w, "expected_worktree must not be empty", http.StatusBadRequest)
			return
		}
	}
	var wt agentWorktreeView
	otherIDs := query["other_worktree"]
	if delWorktree || len(otherIDs) > 0 {
		// DeleteAgentAllGenerations sweeps EVERY generation of this actor, not
		// just convID. Exclude them all from the shared-check — otherwise a
		// predecessor generation that shares this worktree would flag it
		// "shared" (and leave it behind) even though it is about to be swept
		// too. Resolve the generation set the same way the sweep does.
		excluding := map[string]bool{convID: true}
		if agentID, err := db.AgentIDForConv(convID); err == nil && agentID != "" {
			if gens, gErr := db.ConvsForAgent(agentID); gErr == nil {
				for _, g := range gens {
					if g != "" {
						excluding[g] = true
					}
				}
			}
		}
		claims := captureAgentWorktreeClaims()
		wt = claims.resolve(convID, excluding)
		// A Preact opt-in freezes the exact removable path returned by its
		// earlier probe. Re-check that precondition at DELETE time, before
		// stopping the pane or purging any state. Older callers that omit the
		// precondition retain the established delete_worktree contract.
		if hasExpectedWorktree &&
			(wt.Path != expectedWorktreePath || !wt.Removable()) {
			http.Error(w,
				"worktree changed since confirmation; refresh and retry",
				http.StatusConflict)
			return
		}
		if !delWorktree {
			wt = agentWorktreeView{Kind: "none"}
		}
		var changed bool
		var ask *unsavedError
		if wt, changed, ask = wt.askedUnsaved(convID, query); changed {
			http.Error(w, otherWorktreeChanged, http.StatusConflict)
			return
		} else if ask != nil {
			writeUnsaved(w, ask)
			return
		}
		if others, ok := chosenOthers(convID, excluding, claims, otherIDs); !ok {
			http.Error(w, otherWorktreeChanged, http.StatusConflict)
			return
		} else if len(others) > 0 {
			wt.Others, wt.NotMade, delWorktree = others, "", true
		}
	}

	// Stop any alive tmux session for this conv, and WAIT for the process to
	// be gone. Without a stop the conv resurrects in handlePeers via the
	// still-alive sessions row; without the wait, everything below — the
	// agent-directory removal, the .jsonl unlink, the row purge — runs
	// against a process that may still be writing. The stop goes soft-first
	// through the shared ladder ("delete forever" is unambiguous human
	// intent, but a harness still gets its exit command and the double-tap
	// re-injections before kill-pane / SIGTERM / SIGKILL), which for the
	// usual case — deleting an already-offline conv — returns immediately.
	if _, stopErr := stopBeforePurge(convID, auditRequestEventID(r)); stopErr != nil {
		http.Error(w, stopErr.Error(), http.StatusConflict)
		return
	}
	dependents, err := cascadeAgentDelete(convID, "human", agentDependentsKeep(r))
	if err != nil {
		http.Error(w, "retire before delete: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Single source of truth for the comprehensive cleanup: filesystem
	// + DB union purge across every conv-id-referencing table +
	// session-env + sync tombstone. Actor-aware (JOH-26 PR3d): deleting an
	// agent's head generation also sweeps its predecessor generations'
	// rows + .jsonl, so a multi-generation actor leaves nothing orphaned.
	// Pages close, and saved ones go, while the agent ID still resolves
	// (before the purge).
	deletePagesForConv(convID)
	if _, err := removeAgentDirectoriesForConv(convID); err != nil {
		http.Error(w, "delete agent-owned directories: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if _, _, err := conv.DeleteAgentAllGenerations(convID); err != nil {
		http.Error(w, "delete conv: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// Without ?delete_worktree the original 204 contract holds (orphan
	// cleanup, drag-move, the bare delete button). With it, return 200
	// + JSON so the modal can surface what happened to the worktree.
	if !delWorktree {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	resp := map[string]any{
		"conv_id":  convID,
		"worktree": applyWorktreeCleanup(wt, true),
	}
	if dependents != nil {
		resp["dependents"] = dependents
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleDashboardAgentGenerationDelete deletes ONE replaced (predecessor)
// conversation generation by its EXACT conv-id — the per-row delete behind the
// dashboard's "Replaced generations" virtual group.
//
//	DELETE /api/agent-generations/{convID}
//
// Why a dedicated endpoint rather than /api/agents/{selector}: that resource
// resolves a selector FORWARD to the actor's live head (agentwire.ResolveSelector →
// ResolveLatestConv), so deleting a predecessor through it would delete the
// LIVE actor. This endpoint deliberately does NOT resolve forward and REFUSES
// the live head (409) — so "never delete the live generation here" is a tested
// backend invariant, not a UI convention that a future refactor could break.
//
// Behaviour:
//   - 400 if the conv-id isn't UUID-shaped (no blind DELETE on arbitrary input).
//   - 404 if the conv-id isn't a linked generation of any actor (use the
//     ordinary agent delete for plain conversations / orphans).
//   - 409 if the conv-id IS the actor's current/live generation — the caller
//     must use the agent delete (which tears the whole actor down).
//   - otherwise: force-kill any (unexpected) live pane, then conv.DeleteConvByID
//     removes exactly that generation's DB rows + .jsonl. Because it is a
//     predecessor, db.DeleteAgentByConvID unlinks just this conv and leaves the
//     live actor, its identity, and its other generations intact (JOH-26).
func handleDashboardAgentGenerationDelete(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "DELETE only", http.StatusMethodNotAllowed)
		return
	}
	convID := strings.TrimPrefix(r.URL.Path, "/api/agent-generations/")
	if u, err := url.PathUnescape(convID); err == nil {
		convID = u
	}
	// Defence in depth behind the auth check: only a conversation id's shape ever
	// reaches the DELETE below.
	if !clcommon.IsValidUUID(convID) {
		http.Error(w, "expected /api/agent-generations/{conv-id}", http.StatusBadRequest)
		return
	}

	actor, err := db.GetAgentByConv(convID)
	if err != nil {
		http.Error(w, "resolve generation: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if actor == nil {
		http.Error(w, "not a linked generation; use the agent delete for plain conversations",
			http.StatusNotFound)
		return
	}
	if actor.CurrentConvID == convID {
		http.Error(w, "that is the actor's live generation; delete the agent instead",
			http.StatusConflict)
		return
	}

	// A predecessor is offline by construction (a /clear shares the head's
	// process; a reincarnate soft-exits the original), but stop and wait out
	// any lingering pane before teardown — same discipline as the agent
	// delete, so the row + .jsonl purge below cannot race a live process.
	if _, stopErr := stopBeforePurge(convID, auditRequestEventID(r)); stopErr != nil {
		http.Error(w, stopErr.Error(), http.StatusConflict)
		return
	}

	// Exact, single-generation teardown: rows + .jsonl for THIS conv only.
	// db.DeleteAgentByConvID takes the predecessor-unlink branch (this is not
	// the actor's current_conv_id), so the live actor survives untouched.
	counts, err := conv.DeleteConvByID(convID)
	if err != nil {
		http.Error(w, "delete generation: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"conv_id":   convID,
		"action":    "deleted",
		"db_counts": counts,
	})
}

// registerDashboardGroupRoutes wires the cookie-authed /api/groups
// endpoints onto the loopback mux as Go 1.22 method+pattern routes:
//
//	POST   /api/groups                          → create a group
//	POST   /api/groups/import                   → import a group from an uploaded .zip
//	POST   /api/groups/import/inspect           → dry-run analyse an uploaded .zip (preview)
//	DELETE /api/groups/{name}                   → delete group
//	PATCH  /api/groups/{name}                   → update settings (body: {default_cwd})
//	POST   /api/groups/{name}/clone             → clone the group (body: {new_name?, no_clone_members?, copy_owners?})
//	POST   /api/groups/{name}/rename            → rename (body: {new_name})
//	GET    /api/groups/{name}/worktrees         → discover the group's repo worktrees for cleanup
//	GET    /api/groups/{name}/export            → download the group as a .zip archive
//	POST   /api/groups/{name}/spawn             → spawn a new tclaude session and auto-join this group
//	POST   /api/groups/{name}/members           → add member (body: {conv, role?, descr?})
//	DELETE /api/groups/{name}/members/{conv}    → remove from group
//	PATCH  /api/groups/{name}/members/{conv}    → update role/descr
//	POST   /api/groups/{name}/members/{conv}/move → move to another group (body: {to, keep_sandbox?, keep_environment?})
//	POST   /api/groups/{name}/owners            → grant owner (body: {conv})
//	DELETE /api/groups/{name}/owners/{conv}     → revoke owner
//	POST   /api/groups/{name}/links             → add link (body: {to, mode?, bidir?})
//	PATCH  /api/groups/{name}/links/{id}        → update link mode
//	DELETE /api/groups/{name}/links/{id}        → remove link
//	GET/POST /api/groups/{name}/attachment      → persistent group reference
//
// The {name} / {conv} / {id} wildcards are matched and percent-decoded
// by the mux itself (read via r.PathValue), which replaces the old
// hand-rolled TrimPrefix + SplitN dispatch. That manual parse split on
// r.URL.Path — already percent-decoded — so a group name containing a
// slash (e.g. sent as "team%2Fsub" by the browser) was re-split into
// bogus path segments and the route was lost. A {name} wildcard matches
// one segment of the *escaped* path, so the embedded slash survives.
func registerDashboardGroupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/groups", handleDashboardGroupsCreate)
	mux.HandleFunc("/api/spawn-harness-policy", handleDashboardGlobalSpawnHarnessPolicy)

	// Import is NOT group-scoped (it creates a group), so it carries no
	// {name} wildcard. The literal `import` segment is more specific than
	// the {name} wildcard, so these coexist with the /{name}/... routes
	// below without ambiguity — the mux always picks the literal match.
	mux.HandleFunc("POST /api/groups/import", handleDashboardGroupImport)
	mux.HandleFunc("POST /api/groups/import/inspect", handleDashboardGroupImportInspect)

	mux.HandleFunc("GET /api/groups/{name}/export", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		// asDashboardHumanPeer so the shared, permission-checked
		// handleGroupExport sees the cookie-authed dashboard caller as a
		// human — same wiring as PATCH /api/groups/{name}.
		handleGroupExport(w, asDashboardHumanPeer(r), g)
	}))

	mux.HandleFunc("DELETE /api/groups/{name}", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		dashboardDeleteGroup(w, g)
	}))
	mux.HandleFunc("PATCH /api/groups/{name}", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupUpdate(w, asDashboardHumanPeer(r), g)
	}))
	mux.HandleFunc("/api/groups/{name}/attachment", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupAttachment(w, asDashboardHumanPeer(r), g)
	}))
	mux.HandleFunc("POST /api/groups/{name}/clone", groupRoute(handleDashboardGroupClone))
	mux.HandleFunc("POST /api/groups/{name}/rename", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		dashboardRenameGroup(w, asDashboardHumanPeer(r), g)
	}))
	// Nest a group under another / clear its parent (JOH-392). asDashboardHumanPeer
	// so the shared, permission-checked handleGroupParent sees the cookie-authed
	// dashboard caller as the human (groups.nest-gated on the /v1 path). Body: {parent}.
	mux.HandleFunc("PUT /api/groups/{name}/parent", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupParent(w, asDashboardHumanPeer(r), g)
	}))
	mux.HandleFunc("POST /api/groups/{name}/retire", groupRoute(dashboardGroupRetire))
	// Archive and unarchive: the shared, permission-checked /v1 handlers,
	// with the dashboard caller as this node's human.
	mux.HandleFunc("POST /api/groups/{name}/archive", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupArchive(w, asDashboardHumanPeer(r), g)
	}))
	mux.HandleFunc("POST /api/groups/{name}/unarchive", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupUnarchive(w, asDashboardHumanPeer(r), g)
	}))
	mux.HandleFunc("GET /api/groups/{name}/worktrees", groupRoute(dashboardGroupWorktrees))
	mux.HandleFunc("POST /api/groups/{name}/spawn", groupRoute(dashboardSpawnInGroup))
	mux.HandleFunc("POST /api/groups/{name}/spawn-preview", groupRoute(dashboardSpawnPreview))
	mux.HandleFunc("/api/groups/{name}/spawn-harness-policy", groupRoute(handleDashboardGroupSpawnHarnessPolicy))
	mux.HandleFunc("POST /api/groups/{name}/members", groupRoute(dashboardAddMember))
	mux.HandleFunc("DELETE /api/groups/{name}/members/{conv}", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		dashboardRemoveMember(w, g, r.PathValue("conv"))
	}))
	mux.HandleFunc("PATCH /api/groups/{name}/members/{conv}", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		dashboardUpdateMember(w, r, g, r.PathValue("conv"))
	}))
	mux.HandleFunc("POST /api/groups/{name}/members/{conv}/move", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupMembersMove(w, asDashboardHumanPeer(r), g, r.PathValue("conv"))
	}))
	mux.HandleFunc("POST /api/groups/{name}/owners", groupRoute(dashboardAddOwner))
	mux.HandleFunc("DELETE /api/groups/{name}/owners/{conv}", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		dashboardRemoveOwner(w, g, r.PathValue("conv"))
	}))
	mux.HandleFunc("GET /api/groups/{name}/standing-orders",
		groupRoute(dashboardListGroupStandingOrders))
	mux.HandleFunc("POST /api/groups/{name}/standing-orders/{id}",
		groupRoute(dashboardSetGroupStandingOrder))
	mux.HandleFunc("DELETE /api/groups/{name}/standing-orders/{id}",
		groupRoute(dashboardSetGroupStandingOrder))
	// Advisory process runtime (JOH-242): read the current phase, advance to
	// the next / a named phase. asDashboardHumanPeer so the shared,
	// permission-checked handler sees the cookie-authed dashboard caller as the
	// human (advance is process.advance-gated on the /v1 path).
	mux.HandleFunc("GET /api/groups/{name}/process", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupProcessGet(w, asDashboardHumanPeer(r), g)
	}))
	mux.HandleFunc("POST /api/groups/{name}/process/advance", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupProcessAdvance(w, asDashboardHumanPeer(r), g)
	}))
	// Re-brief a deployed force (JOH-247): re-deliver the source template's work
	// pattern to the live roster. asDashboardHumanPeer so the shared,
	// permission-checked handler sees the cookie-authed dashboard caller as the
	// human (re-brief is templates.instantiate-gated on the /v1 path).
	mux.HandleFunc("POST /api/groups/{name}/rebrief", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupRebrief(w, asDashboardHumanPeer(r), g)
	}))
	// Stand down a task force (JOH-345): retire the roster + sweep the
	// deploy-seeded rhythms and pending waves, keeping the group row.
	// asDashboardHumanPeer so the shared, permission-checked handler sees the
	// cookie-authed dashboard caller as the human (stand-down is
	// groups.members.retire-gated on the /v1 path).
	mux.HandleFunc("POST /api/groups/{name}/stand-down", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		handleGroupStandDown(w, asDashboardHumanPeer(r), g)
	}))
	mux.HandleFunc("POST /api/groups/{name}/links", groupRoute(dashboardAddLink))
	mux.HandleFunc("PATCH /api/groups/{name}/links/{id}", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		dashboardUpdateLink(w, r, g, r.PathValue("id"))
	}))
	mux.HandleFunc("DELETE /api/groups/{name}/links/{id}", groupRoute(func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
		if strings.HasPrefix(r.PathValue("id"), "xlink_") {
			handleRemoteGroupLinkRemove(w, asDashboardHumanPeer(r), g, r.PathValue("id"))
			return
		}
		dashboardRemoveLink(w, g, r.PathValue("id"))
	}))
}

// groupRoute adapts a group-scoped dashboard handler into an
// http.HandlerFunc: it runs the dashboard cookie/Origin auth, resolves
// the {name} path wildcard to a group row, replies 404 when no such
// group exists, and otherwise hands the resolved group to fn. Hoisting
// auth + lookup here keeps each route registration a single line.
// handleDashboardGroupClone stamps asDashboardHumanPeer so the shared,
// permission-checked handleGroupClone sees the cookie-authed dashboard caller
// as a human — same wiring as the export/rename routes. Body:
// {new_name?, no_clone_members?, copy_owners?}.
func handleDashboardGroupClone(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	handleGroupClone(w, asDashboardHumanPeer(r), g)
}

func groupRoute(fn func(http.ResponseWriter, *http.Request, *db.AgentGroup)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !checkDashboardAuth(w, r) {
			return
		}
		name := r.PathValue("name")
		g, err := db.GetAgentGroupByName(name)
		if err != nil {
			http.Error(w, "group lookup: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if g == nil {
			http.Error(w, "no such group "+name, http.StatusNotFound)
			return
		}
		fn(w, r, g)
	}
}

// dashboardAddLink is the cookie-auth twin of handleGroupLinksAdd: it
// trusts the cookie-auth caller (the dashboard is human-only), resolves
// `to` by group name, and runs the same addGroupLink policy, answering
// failures as plain text for links-actions.js. Body: {to, mode?, bidir?}.
func dashboardAddLink(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	var body linkAddBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.ToPeer != "" {
		handleRemoteGroupLinkAdd(w, asDashboardHumanPeer(r), g, body)
		return
	}
	body.To = strings.TrimSpace(body.To)
	if body.To == "" {
		http.Error(w, "missing to (target group name)", http.StatusBadRequest)
		return
	}
	to, err := db.GetAgentGroupByName(body.To)
	if err != nil {
		http.Error(w, "lookup target: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if to == nil {
		http.Error(w, "no such target group "+body.To, http.StatusNotFound)
		return
	}
	// The operator may link either way. So may a peer, which holds the right for
	// both groups (peerLinkAddFailure).
	out, fail := addGroupLink(g, to, body, dashboardGranter, peerGrantFromRequest(r) == nil, true)
	if fail != nil {
		http.Error(w, fail.Msg, fail.Status)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// dashboardUpdateLink: PATCH /api/groups/{name}/links/{id} body {mode} or {channels}.
// The cookie-auth twin of handleGroupLinksUpdate; same core, plain-text
// errors.
func dashboardUpdateLink(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, idStr string) {
	if strings.HasPrefix(idStr, "xlink_") {
		handleRemoteGroupLinkUpdate(w, asDashboardHumanPeer(r), g, idStr)
		return
	}
	link, fail := loadScopedGroupLink(g, idStr)
	if fail == nil {
		var out map[string]any
		var body linkChange
		if body, fail = readLinkChange(r); fail != nil {
			http.Error(w, fail.Msg, fail.Status)
			return
		}
		// The operator, or a peer that holds the right for both groups and may
		// change the mode only (peerLinkUpdateFailure).
		if body.Channels != nil {
			out, fail = setGroupLinkChannels(link, *body.Channels)
		} else {
			out, fail = updateGroupLinkMode(link, body.Mode, true)
		}
		if fail == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	http.Error(w, fail.Msg, fail.Status)
}

// dashboardRemoveLink: DELETE /api/groups/{name}/links/{id}. The
// cookie-auth twin of handleGroupLinksRemove; same core, plain-text errors.
func dashboardRemoveLink(w http.ResponseWriter, g *db.AgentGroup, idStr string) {
	link, fail := loadScopedGroupLink(g, idStr)
	if fail == nil {
		if fail = removeGroupLink(link); fail == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	http.Error(w, fail.Msg, fail.Status)
}

func dashboardDeleteGroup(w http.ResponseWriter, group *db.AgentGroup) {
	hookHarnesses := standingOrderHookHarnessesForGroupBestEffort(group.ID)
	if err := db.DeleteAgentGroup(group.Name); err != nil {
		http.Error(w, "delete group: "+err.Error(), http.StatusInternalServerError)
		return
	}
	closeGroupPages(group.ID)
	if warning := reconcileStandingOrderHookHarnesses(hookHarnesses); warning != "" {
		w.Header().Set("X-Tclaude-Hook-Warning", warning)
		slog.Warn("dashboard group delete: standing-order hook reconciliation failed",
			"group", group.Name, "warning", warning)
	}
	w.WriteHeader(http.StatusNoContent)
}

// dashboardRenameGroup is the dashboard-cookie-auth twin of
// /v1/groups/{name}/rename — same db.RenameAgentGroup call, same
// validateGroupName check, same 400/404/409 surface. The dashboard
// caller is the human (cookie auth ≈ requirePermission's bypass), so
// no slug check is needed here.
func dashboardRenameGroup(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	// The operator always passes; a peer's operator needs its grant.
	if _, ok := requireGroupPermission(w, r, PermGroupsRename, g); !ok {
		return
	}
	var body struct {
		NewName string `json:"new_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "rename: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateGroupName(body.NewName); err != nil {
		http.Error(w, "rename: "+err.Error(), http.StatusBadRequest)
		return
	}
	if peerGrantFromRequest(r) != nil {
		if err := peerRenameRebindsFailure(g.Name, body.NewName); err != nil {
			writeError(w, http.StatusForbidden, "permission", err.Error())
			return
		}
	}
	renamed, err := db.RenameAgentGroup(g.Name, body.NewName, "")
	if errors.Is(err, db.ErrGroupNameTaken) {
		http.Error(w, "rename: a group named \""+body.NewName+"\" already exists", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "rename: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if renamed == nil {
		http.Error(w, "rename: group \""+g.Name+"\" no longer exists", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"group":    renamed.Name,
		"old_name": g.Name,
	})
}

// dashboardGroupRetire is the cookie-auth twin of
// /v1/groups/{name}/retire (handleGroupRetire) — the human-driven bulk
// retire behind the command palette's "Retire idle/offline agents in
// <group>". It trusts the cookie-authed caller (the dashboard is
// human-only, so caller=""), hence no groups.members.retire slug check, and
// shares the same parallel core.
//
// Two cohort-selection modes, chosen by the request body:
//   - EXPLICIT (the preview path): an optional JSON body {convs:[…],
//     shutdown?, reason?}. When convs is non-empty the retire is scoped to
//     exactly those conv-ids — the list the human ticked in the retire
//     preview modal — and the BE retires precisely that set, never a
//     re-derived cohort. This is what keeps "the list the human saw" and
//     "the list the BE acts on" identical even if an agent flips status
//     between preview and submit.
//   - STATUS FILTER (the legacy path): no body (or an empty convs list)
//     falls back to the same query knobs as the /v1 endpoint —
//     ?shutdown= (default on), ?status= (idle/offline/…; absent = every
//     member) and ?reason=.
//
// shutdown/reason/delete_worktree may be supplied in the body (explicit
// path) or the query (filter path); a body field, when present, wins.
// delete_worktree opts the whole batch into removing each retired
// member's git worktree+branch (the preview modal's checkbox); it
// defaults OFF, and the per-member safety rules of the single-agent
// retire still apply (main repo / shared worktrees kept, removal deferred
// until each pane exits).
func dashboardGroupRetire(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	var body struct {
		// Convs is a POINTER so an absent key (nil → legacy status-filter
		// path) is distinguishable from an explicit empty list ({"convs":[]}
		// → explicit path with nothing selected, which is a 400, NOT a
		// silent fallback that would retire the whole group).
		Convs    *[]string `json:"convs"`
		Shutdown *bool     `json:"shutdown"`
		Reason   *string   `json:"reason"`
		// DeleteWorktree opts the whole batch into worktree+branch cleanup
		// (the preview modal's checkbox). A POINTER so an absent key keeps
		// the query fallback / the OFF failsafe; present wins.
		DeleteWorktree *bool `json:"delete_worktree"`
		// DiscardChanges are the ids of the unsaved changes that were shown and may
		// go; see dashboardUnsavedWorktrees. A worktree with any others stays.
		DiscardChanges []string `json:"discard_changes"`
		// KeepDependents keeps what refers to each retired member (its cron
		// jobs, standing orders, trigger rules, runs and pinned template
		// steps) instead of removing or repairing it, the default.
		KeepDependents *bool `json:"keep_dependents"`
	}
	// The body is optional — the legacy status-filter callers send none.
	// A present-but-malformed body is a 400, not a silent fallthrough, so
	// a client bug surfaces instead of retiring the wrong cohort. The 64
	// KiB cap bounds an abusive payload; a realistic convs list is tiny.
	if r.ContentLength != 0 {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, "retire: read body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				http.Error(w, "retire: decode body: "+err.Error(), http.StatusBadRequest)
				return
			}
		}
	}

	// shutdown/reason/delete_worktree resolve from the body when present,
	// else the query (delete_worktree defaults OFF — the failsafe, so a
	// caller that omits it never nukes a worktree by accident).
	shutdown := retireShouldShutdown(r)
	if body.Shutdown != nil {
		shutdown = *body.Shutdown
	}
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	if body.Reason != nil {
		reason = strings.TrimSpace(*body.Reason)
	}
	deleteWorktree := retireShouldDeleteWorktree(r)
	if body.DeleteWorktree != nil {
		deleteWorktree = *body.DeleteWorktree
	}

	// An explicit `convs` key (even empty) selects the explicit path and
	// wins over the status filter; its absence keeps the legacy filter
	// path. Dedupe into a set so a duplicated conv-id costs one retire, not
	// two. A present-but-empty (or all-blank) list is a 400, never a
	// fallthrough — that guards against {"convs":[]} silently meaning
	// "retire everyone".
	var selected map[string]struct{}
	var filter retireStatusFilter
	if body.Convs != nil {
		selected = make(map[string]struct{}, len(*body.Convs))
		for _, c := range *body.Convs {
			if c = strings.TrimSpace(c); c != "" {
				selected[c] = struct{}{}
			}
		}
		if len(selected) == 0 {
			http.Error(w, "retire: convs was provided but held no valid conv-ids", http.StatusBadRequest)
			return
		}
	} else {
		var ferr error
		filter, ferr = parseRetireStatusFilter(r.URL.Query().Get("status"))
		if ferr != nil {
			http.Error(w, "retire: "+ferr.Error(), http.StatusBadRequest)
			return
		}
	}

	keep := agentDependentsKeep(r)
	if body.KeepDependents != nil {
		keep = *body.KeepDependents
	}
	out, err := bulkRetireGroupMembers(g, "", reason, shutdown, deleteWorktree, keep, filter, selected, auditRequestEventID(r),
		unsavedChoice{discard: asShown(body.DiscardChanges)})
	if err != nil {
		http.Error(w, "retire: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// If this retire left the group with no live members, disable its
	// template-seeded rhythms so they stop firing to nobody (JOH-345).
	out.RhythmsDisabled = disableGroupRhythmsIfEmptied(g)
	writeJSON(w, http.StatusOK, out)
}

// dashboardUpdateMember is the dashboard-cookie-auth twin of
// /v1/groups/{name}/members/{conv} PATCH. Only fields explicitly
// present (non-nil) in the request body are touched, matching the
// /v1 contract — pass `null` (or omit) to leave a field unchanged.
func dashboardUpdateMember(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, convSelector string) {
	fail := groupActiveFailure(g)
	if fail == nil {
		var convID string
		if convID, fail = updateGroupMember(r, g, convSelector); fail == nil {
			writeJSON(w, http.StatusOK, map[string]string{"conv_id": convID})
			return
		}
	}
	http.Error(w, fail.Msg, fail.Status)
}

// dashboardStopAgent is the cookie-auth twin of POST
// /v1/agent/{conv}/stop. Body is optional `{"force": true}`. Calls
// the same `stopOneConv` helper the bulk groups.members.stop path uses, so
// "soft exit" / "force kill" semantics match exactly.
func dashboardStopAgent(w http.ResponseWriter, r *http.Request, convSelector string) {
	res, _, err := agentwire.ResolveSelector(convSelector)
	if err != nil {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
		return
	}
	var body struct {
		Force bool `json:"force"`
		// Wait holds the response until the pane process is actually gone (or
		// the kill ladder is exhausted). The shutdown dialog sets it so its
		// spinner spans the real stop instead of just the exit dispatch —
		// OpenCode's control-API dispatch returns in milliseconds while the
		// TUI, pane and managed server are still very much alive.
		Wait bool `json:"wait"`
	}
	if r.ContentLength > 0 {
		_ = json.NewDecoder(r.Body).Decode(&body) // optional; default false
	}
	action := db.AgentExitActionStop
	if body.Force {
		action = db.AgentExitActionForceStop
	}
	var out memberOpResult
	if body.Wait {
		var outcome softExitOutcome
		out, outcome = stopOneConvAndWait(res.ConvID, body.Force, action, auditRequestEventID(r), 0)
		if out.Action != "error" && (outcome == softExitStuck || outcome == softExitUnattempted) {
			// The waiting contract's answer is the process being gone. A stop
			// that ran the whole ladder and left the agent alive is a failure
			// the dialog must show (with its retry / force-kill affordances),
			// not a success toast over a still-green row.
			out.Action = "error"
			out.Detail = joinDetail(out.Detail, errAgentStillRunning.Error())
		}
	} else {
		out = stopOneConvWithIntent(res.ConvID, body.Force, action, auditRequestEventID(r))
	}
	// Mirror the v1 route's failure semantics (it advertises matching
	// soft/force behavior above): a failed stop is a non-2xx response with
	// the standard error envelope riding along, and the command-audit row
	// records the failure status plus the bounded detail instead of a
	// success-shaped 200.
	resp := struct {
		memberOpResult
		Error string `json:"error,omitempty"`
		Code  string `json:"code,omitempty"`
	}{memberOpResult: out}
	status := http.StatusOK
	if out.Action == "error" {
		status = http.StatusInternalServerError
		setAuditDetail(r, out.Detail)
		resp.Error = "stop failed: " + out.Detail
		resp.Code = "stop_failed"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// dashboardCloneAgent is the cookie-auth twin of POST
// /v1/agent/{conv}/clone. Forks a sibling that inherits the source's
// identity (groups / perms / ownership). Body matches the v1 endpoint:
// optional `follow_up` (typed-into-new-pane handoff) + `no_copy_conv`
// (skip the .jsonl copy, fresh CC instead). Cookie auth ≈ human, so
// no slug check; the audit trail records `<human-dashboard>` as the
// caller via the existing `runCloneOrchestration` granter compose
// path.
//
// The dashboard's Ctrl-drag handler uses this to clone a member into
// a target group, naming the drop group as `group` so the clone and its
// new membership land in one request.
func dashboardCloneAgent(w http.ResponseWriter, r *http.Request, convID string) {
	body, ok := decodeCloneBody(w, r)
	if !ok {
		return
	}
	runCloneOrchestration(w, r, convID, dashboardGranter, "", nil, body)
}

// reincarnateMode* are the modes the dashboard reincarnate button
// offers, selected by the POST body's `mode` field.
//
//   - "self" is the DEFAULT. The daemon does NOT reincarnate the
//     agent; it delivers an inbox message asking the agent to
//     reincarnate ITSELF. The agent writes its own handoff at a clean
//     point, so the successor inherits a context-aware summary the
//     agent chose — something a daemon-forced reincarnation cannot
//     produce, since it knows nothing of the agent's working state.
//   - "force" is the unchanged direct path: the daemon spawns the
//     successor and soft-exits the original immediately. For an agent
//     that is stuck / unresponsive and cannot self-reincarnate.
const (
	reincarnateModeSelf  = "self"
	reincarnateModeForce = "force"
	// reincarnateModeClear is Clear context: a force reincarnate whose handoff
	// the daemon writes, because there is nothing to hand over on purpose.
	reincarnateModeClear = "clear"
)

// dashboardReincarnateAgent handles POST /api/agents/{conv}/reincarnate.
// It dispatches on the body's `mode` field (default "self"):
//
//   - "self": delegate to dashboardAskSelfReincarnate — deliver an
//     inbox message asking the agent to reincarnate itself, with an
//     optional `focus_hint` folded in as guidance. The target's tmux
//     session is left running; nothing is force-killed.
//   - "force": the cookie-auth twin of POST /v1/agent/{conv}/reincarnate.
//     Spawns a fresh CC instance that inherits the target's identity
//     (groups / perms / ownerships migrate onto the new conv-id),
//     keeps its name, archives the original as `<prev>-x`, and
//     soft-exits the original pane.
//     Body: `{follow_up}` — REQUIRED.
//
// Cookie auth ≈ human (checkDashboardAuth is the consent layer), so the
// force path's requireCrossAgentPermission sees a classHuman caller
// (asDashboardHumanPeer sets DashboardHuman) and the audit trail records
// the dashboard granter.
func dashboardReincarnateAgent(w http.ResponseWriter, r *http.Request, convID string) {
	// Peek at `mode` without consuming the body for the force path:
	// handleAgentReincarnate re-decodes r.Body itself, so we buffer the
	// raw bytes and hand them back verbatim. force-mode stays the
	// unchanged direct path — its decoder simply ignores the extra
	// `mode` / `focus_hint` fields. The 64 KiB MaxBytesReader bounds the
	// raw JSON request so an abusive payload can't be slurped whole; the
	// real per-field caps (follow_up / focus_hint length + charset) live
	// downstream in decodeReincarnateBody / isValidInitialMessage.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "read body: "+err.Error())
		return
	}
	var body struct {
		Mode        string `json:"mode"`
		FocusHint   string `json:"focus_hint"`
		StartFolder string `json:"start_folder"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
	}
	mode := strings.TrimSpace(body.Mode)
	if mode == "" {
		mode = reincarnateModeSelf
	}
	if a := peerActionFromRequest(r); a != nil {
		// A peer only asks the agent to reincarnate itself, in this node's
		// own words: no peer text reaches the agent, and nothing is forced.
		if mode != reincarnateModeSelf || strings.TrimSpace(body.FocusHint) != "" {
			writeError(w, http.StatusBadRequest, "invalid_arg",
				"a peer may only ask the agent to reincarnate itself (mode self, no focus hint)")
			return
		}
		if _, ok := peerActionGate(w, r, a, PermAgentReincarnate, convID, ActionContext{}); !ok {
			return
		}
		dashboardAskSelfReincarnate(w, convID, "", core.PeerRequesterLabel(a.peer))
		return
	}
	switch mode {
	case reincarnateModeSelf:
		dashboardAskSelfReincarnate(w, convID, body.FocusHint, "")
	case reincarnateModeForce:
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		handleAgentReincarnate(w, asDashboardHumanPeer(r), convID)
	case reincarnateModeClear:
		brief, warning := clearContextBrief(convID)
		r = r.WithContext(context.WithValue(r.Context(), ownFollowUpKey{}, warning))
		followUp, err := json.Marshal(map[string]string{"follow_up": brief, "start_folder": body.StartFolder})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(followUp))
		r.ContentLength = int64(len(followUp))
		handleAgentReincarnate(w, asDashboardHumanPeer(r), convID)
	default:
		writeError(w, http.StatusBadRequest, "invalid_arg",
			fmt.Sprintf("unknown reincarnate mode %q (want %q, %q or %q)",
				mode, reincarnateModeSelf, reincarnateModeForce, reincarnateModeClear))
	}
}

// clearContextBrief is what an agent comes back to after Clear context. A
// reincarnate carries no brief of its own, so a Steward gets its role again and
// any other agent its durable startup context. Reincarnation needs a follow-up,
// and whatever cannot be composed or would not fit falls back to a plain note.
func clearContextBrief(conv string) (brief, warning string) {
	const note = "The operator cleared your context, so this is a new conversation. Your identity, groups and permissions are unchanged. " +
		"Use `tclaude agent` commands to get your bearings, then wait for instructions."
	if slices.Contains(stewardConvs(), conv) {
		cfg, err := config.LoadShared()
		if err != nil {
			slog.Warn("clear context: read config failed", "error", err)
			return note, ""
		}
		const lead = "The operator cleared your context, so this is a new conversation. You are still their Steward. Wait for them.\n\n"
		if brief := stewardBrief(stewardIdentity(conv)+lead+stewardRoleBrief(), cfg); isValidInitialMessage(brief) {
			return brief, ""
		}
		return note, ""
	}
	agentID, err := db.AgentIDForConv(conv)
	if err != nil {
		slog.Warn("clear context: resolve agent failed", "conv", short8(conv), "error", err)
		return note, ""
	}
	reinjection, err := startupctx.ComposeReinjection(agentID, startupctx.BoundaryReset)
	if err != nil {
		slog.Warn("clear context: compose startup context failed", "conv", short8(conv), "error", err)
		return note, ""
	}
	limit := agentwire.MaxInitialMessageBytes
	if !convReadsInbox(conv) {
		whole, err := startupctx.ComposeReinjectionWithBrief(agentID, startupctx.BoundaryReset)
		if err == nil && validFollowUp(whole.Body, ownFollowUpMaxBytes) {
			reinjection, limit = whole, ownFollowUpMaxBytes
		} else {
			slog.Warn("clear context: the agent cannot read its inbox, and its briefing does not fit", "conv", short8(conv), "error", err)
			warning = "The agent has not got its startup briefing again: it is too long, and the agent cannot read its inbox. Give it the task in its terminal."
		}
	}
	if reinjection.Body == "" || !validFollowUp(reinjection.Body, limit) {
		return note, warning
	}
	return reinjection.Body, warning
}

// dashboardAskSelfReincarnate is the "self" reincarnate mode — the
// dashboard default. Rather than the daemon reincarnating the agent, it
// delivers an inbox message asking the agent to reincarnate itself:
// write a handoff for its successor capturing the context that matters,
// then run `tclaude agent reincarnate` with that handoff as the
// follow-up. The agent acts on it at its next clean point — and because
// it does the work itself, the successor inherits a context-aware
// summary the agent chose, not a daemon-forced reincarnation blind to
// the agent's working state.
//
// focusHint is OPTIONAL free text — a hint from the human about what to
// concentrate on while gathering context for the handoff. When
// non-empty it is folded into the message as guidance (NOT a command).
// When blank, the agent just writes a general handoff.
//
// The request rides the universal inbox and async delivery dispatcher — the
// same transport reincarnate's own handoff uses. The target must be live when
// requested: reincarnation is a live-agent handoff, not a deferred instruction
// to discover after some later resume. The target's tmux session is left
// running — nothing is force-killed.
//
// Unlike the force path, this does NOT go through requireCrossAgentPermission:
// self-mode only delivers an inbox message, which is an ungated
// capability (the cookie-auth human could equally send it via
// /api/message). Self-reincarnation itself is intrinsic to every active agent;
// cross-agent reincarnation remains gated on agent.reincarnate or ownership.
//
// requester names a linked node whose peer access asked: "" is this node's
// operator. A peer's request is not operator-authored, and says who asked.
func dashboardAskSelfReincarnate(w http.ResponseWriter, target, focusHint, requester string) {
	if pickAliveSession(target) == nil {
		writeReincarnateOfflineError(w, target)
		return
	}
	subject, instruction := buildSelfReincarnateInstruction(focusHint, requester)
	// The instruction rides the inbox like any agent_messages row, so it
	// must clear the same charset/length rule. A blank focus hint always
	// passes; this only ever fires on a hint carrying control characters
	// or one long enough to push the composed body past the cap.
	if !isValidInitialMessage(instruction) {
		writeError(w, http.StatusBadRequest, "invalid_focus_hint",
			fmt.Sprintf("the composed reincarnate instruction is invalid — the focus hint most "+
				"likely contains control characters, or it is long enough to push the message past "+
				"%d bytes. Shorten or clean up the focus hint.", agentwire.MaxInitialMessageBytes))
		return
	}
	// FromConv is empty: this is a daemon-originated system instruction,
	// not a peer-to-peer send — the same shape reincarnate's own handoff
	// uses when triggered from the dashboard. group_id 0 is a direct
	// message, the universal-inbox transport.
	id, err := queueAgentMessage(&db.AgentMessage{
		GroupID:          0,
		FromConv:         "",
		ToConv:           target,
		Subject:          subject,
		Body:             instruction,
		ToRecipients:     []string{target},
		OperatorAuthored: requester == "",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io",
			"queue self-reincarnate request: "+err.Error())
		return
	}
	note := fmt.Sprintf("asked %s to reincarnate itself; instruction queued in its inbox as "+
		"message #%d — it will write its own handoff and reincarnate at a clean point",
		short8(target), id)
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":       reincarnateModeSelf,
		"conv_id":    target,
		"message_id": id,
		"queued":     true,
		"pending":    queueDepthFor(target, false),
		"note":       note,
	})
}

// buildSelfReincarnateInstruction composes the subject + body of the
// "please reincarnate yourself" inbox message. focusHint, when
// non-empty, is appended as guidance on what to emphasise — phrased so
// the agent treats it as a hint, not a command and not the whole task.
//
// No backticks: the body is read by the agent and may be echoed into
// shells / forwarded messages downstream, where backticks would be
// eaten by shell command substitution. Plain text keeps it paste-safe.
func buildSelfReincarnateInstruction(focusHint, requester string) (subject, body string) {
	subject = "Please reincarnate yourself (dashboard request)"
	var b strings.Builder
	if requester != "" {
		subject = "Please reincarnate yourself (request from " + requester + ")"
		b.WriteString("The operator of " + requester + " has asked you, through that node's peer access, to reincarnate yourself. It is not this node's operator.\n\n")
	} else {
		b.WriteString("The human has asked you, from the dashboard, to reincarnate yourself.\n\n")
	}
	b.WriteString("Reincarnation replaces you with a fresh Claude Code instance that inherits your ")
	b.WriteString("identity (group memberships, permissions, ownerships) but starts with a clean ")
	b.WriteString("context window. Doing it yourself — rather than having the daemon force it — lets ")
	b.WriteString("you collect your own relevant context first, so your successor starts from a ")
	b.WriteString("handoff you wrote.\n\n")
	b.WriteString("At a clean point (finish your current turn or sub-task first — there is no need to ")
	b.WriteString("interrupt yourself mid-thought), please:\n")
	b.WriteString("  1. Persist any work-in-progress to disk.\n")
	b.WriteString("  2. Write a handoff for your successor: a concise but self-contained summary of ")
	b.WriteString("what you were working on, where the relevant files are, what is done, what is ")
	b.WriteString("next, and any open questions.\n")
	b.WriteString("  3. Run: tclaude agent reincarnate \"<your handoff text>\"\n")
	b.WriteString("     The handoff is the REQUIRED follow-up — it becomes your successor's first ")
	b.WriteString("turn, so make it stand on its own.\n\n")
	b.WriteString("See the agent-lifecycle skill for the full details of reincarnate.")
	if hint := strings.TrimSpace(focusHint); hint != "" {
		b.WriteString("\n\nFocus hint from the human — guidance on what to emphasise while gathering ")
		b.WriteString("context for your handoff. Treat it as a hint, not a command and not the whole ")
		b.WriteString("task:\n")
		b.WriteString(hint)
	}
	return subject, b.String()
}

// dashboardRenameAgent is the cookie-auth twin of POST
// /v1/agent/{conv}/rename. Body shape matches the daemon endpoint:
// `{title: "..."}` for an explicit rename, or `{auto: true}` to
// inject a system nudge that asks the agent to pick its own title
// via the agent-rename skill / CLI. Cookie auth ≈ human, so
// requireCrossAgentPermission sees a classHuman caller
// (asDashboardHumanPeer sets DashboardHuman).
func dashboardRenameAgent(w http.ResponseWriter, r *http.Request, convID string) {
	handleAgentRename(w, asDashboardHumanPeer(r), convID)
}

// dashboardCompactAgent is the cookie-auth twin of POST
// /v1/agent/{conv}/compact: the same handler, so the same harness gate and
// dispatch, with the dashboard human as caller.
func dashboardCompactAgent(w http.ResponseWriter, r *http.Request, convID string) {
	if peerActionFromRequest(r) != nil && !refusePeerFollowUp(w, r) {
		return
	}
	handleAgentCompact(w, asDashboardHumanPeer(r), convID)
}

// refusePeerFollowUp refuses a peer's follow-up: it would be typed into this
// node's pane as the agent's next prompt. It reports whether the request may
// go on, with its body intact.
func refusePeerFollowUp(w http.ResponseWriter, r *http.Request) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "read body: "+err.Error())
		return false
	}
	var body struct {
		FollowUp string `json:"follow_up"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &body) != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid JSON body")
		return false
	}
	if strings.TrimSpace(body.FollowUp) != "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a peer may not send a follow-up: it would be typed into this node's pane")
		return false
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
	return true
}

// peerForwarded reports a request a peer node relayed in, under any trust:
// the relays mark it remote-authed with a bare true (peer_member_routes.go,
// peer_grant_routes.go, peer_actions.go), where this node's own signed-in
// operator carries a remoteAuthSession and loopback carries nothing.
func peerForwarded(r *http.Request) bool {
	forwarded, _ := r.Context().Value(remoteAuthedCtxKey{}).(bool)
	return forwarded || peerGrantFromRequest(r) != nil || peerActionFromRequest(r) != nil
}

// dashboardInterruptAgent, dashboardAgentContextInfo and dashboardAgentPRs
// are the cookie-auth twins of POST /v1/agent/{conv}/interrupt, GET
// /v1/agent/{conv}/context and GET|POST /v1/agent/{conv}/prs.
// dashboardInterruptAgent is the operator's Interrupt (the phone's agent
// menu). A Codex agent on the app-server drive is interrupted through that
// API, as POST /v1/agent/{conv}/interrupt does. A Claude Code agent is sent
// its own interrupt key, Esc, as the operator's Esc in its terminal would
// be (runClaudeInterrupt): for this node's operator only, so a peer's view
// and the agent CLI keep the Codex-only route.
func dashboardInterruptAgent(w http.ResponseWriter, r *http.Request, convID string) {
	if !peerForwarded(r) && harnessForConv(convID).Name == harness.DefaultName {
		if _, ok := requireCrossAgentPermission(w, asDashboardHumanPeer(r), PermAgentInterrupt, convID); !ok {
			return
		}
		runClaudeInterrupt(w, convID)
		return
	}
	handleAgentInterrupt(w, asDashboardHumanPeer(r), convID)
}

func dashboardAgentContextInfo(w http.ResponseWriter, r *http.Request, convID string) {
	if peerActionFromRequest(r) != nil && r.URL.RawQuery != "" {
		// A fresh read spends the agent's own budget: a peer reads the
		// cached figures.
		r = r.Clone(r.Context())
		r.URL.RawQuery = ""
	}
	handleAgentContext(w, asDashboardHumanPeer(r), convID)
}

func dashboardAgentPRs(w http.ResponseWriter, r *http.Request, convID string) {
	if peerActionFromRequest(r) != nil && r.Method == http.MethodPost {
		// A peer presents a pull request link and its state, nothing else:
		// a repository directory names a path on this node, and a summary
		// would reach this node's operator and Steward as the agent's own
		// words. The handler gets this re-encoded body, never the peer's.
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "read body: "+err.Error())
			return
		}
		var body struct {
			URL     string `json:"url"`
			Summary string `json:"summary"`
			State   string `json:"state"`
			Handled bool   `json:"handled"`
			RepoDir string `json:"repo_dir"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "invalid JSON body")
			return
		}
		if body.RepoDir != "" || strings.TrimSpace(body.Summary) != "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "a peer presents a PR link and state only: no repository directory or summary")
			return
		}
		if err := validateAgentPRURL(body.URL, true); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_pr_url", err.Error())
			return
		}
		clean, _ := json.Marshal(map[string]any{"url": strings.TrimSpace(body.URL), "state": body.State, "handled": body.Handled})
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(clean)), int64(len(clean))
	}
	handleAgentPRs(w, asDashboardHumanPeer(r), convID)
}

// dashboardRemoteControlAgent is the cookie-auth twin of POST
// /v1/agent/{conv}/remote-control: it flips the agent's harness Remote
// Access (Claude Code's /remote-control toggle) on the operator's behalf so
// the fleet view can expose an agent to the phone before the human steps
// away (JOH-259). The dashboard cookie IS the human-consent layer, so it
// delegates to the shared /v1 handler under a synthetic human peer
// (asDashboardHumanPeer) — clearing the agent.remote-control gate exactly
// the way the rename / clone / reincarnate dashboard verbs clear theirs.
// Body: {intent} — "on" | "off" | "toggle" | "open" | "status" | "link"; the merged handler
// owns the toggle direction + the disable confirm-Enter, the UI only sends
// intent. Codex (no Remote Access) is rejected by the handler's
// CanRemoteControl gate; the UI also hides the control for it.
func dashboardRemoteControlAgent(w http.ResponseWriter, r *http.Request, convID string) {
	handleAgentRemoteControl(w, asDashboardHumanPeer(r), convID)
}

// dashboardResumeAgent is the cookie-auth twin of POST
// /v1/agent/{conv}/resume. Idempotent — already-online conv-ids
// surface as `skipped:already_online`. No body.
//
// ?recreate=1 opts into recreating a deleted launch dir empty before the
// relaunch. Without it, a resume whose recorded cwd was deleted comes back
// as `error:missing_cwd` (Detail = the path); the wake button then pops a
// confirm and retries with ?recreate=1 so the agent can start.
func dashboardResumeAgent(w http.ResponseWriter, r *http.Request, convID string) {
	// Route through the shared handler under a synthetic human peer so the
	// dashboard receives the same resume behavior as the CLI.
	handleAgentResume(w, asDashboardHumanPeer(r), convID)
}

// dashboardSetAgentNotify sets (or clears) the per-agent OS-notification
// override: POST /api/agents/{conv}/notify, body {mode}, where mode is
// "on" (notify even when a containing group is muted), "off" (always
// silent) or "inherit" (drop the override — follow group/global).
func dashboardSetAgentNotify(w http.ResponseWriter, r *http.Request, convID string) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Validate here so a bad mode is a 400 while a failed DB write
	// below stays a 500 — collapsing both into 400 would mislabel
	// lock/I-O failures as client bugs.
	mode := strings.TrimSpace(body.Mode)
	switch mode {
	case "", db.NotifyPrefInherit:
		mode = db.NotifyPrefInherit
	case db.NotifyPrefOn, db.NotifyPrefOff:
	default:
		http.Error(w, "invalid notify mode "+mode+" (want on, off or inherit)", http.StatusBadRequest)
		return
	}
	if err := db.SetConvNotifyPref(convID, mode); err != nil {
		http.Error(w, "set notify pref: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conv": convID, "mode": mode})
}

// dashboardSetAgentTags replaces an agent's tag set from the dashboard's
// edit-member panel (POST /api/agents/{conv}/tags {"tags": [...]}). This
// is the cookie-authed human twin of the CLI's /v1/agent/{conv}/tags — no
// permission slug (the dashboard IS the operator). The tags are agent-
// level (keyed on the stable agent_id), so they follow the actor across
// groups; the write is a replace-set, validated + de-duped + count-capped
// by db.ReplaceAgentTags. A bad tag is a 400 while a DB failure is a 500.
func dashboardSetAgentTags(w http.ResponseWriter, r *http.Request, convID string) {
	var body struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	agentID, err := db.AgentIDForConv(convID)
	if err != nil {
		http.Error(w, "resolve agent id: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if agentID == "" {
		http.Error(w, "no agent enrolled for this conversation", http.StatusNotFound)
		return
	}
	if err := db.ReplaceAgentTags(agentID, body.Tags); err != nil {
		if isTagValidationError(err) {
			http.Error(w, "invalid tag: "+err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, "set tags: "+err.Error(), http.StatusInternalServerError)
		return
	}
	tags, err := db.ListAgentTags(agentID)
	if err != nil {
		http.Error(w, "read tags: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conv": convID, "tags": tags})
}

// dashboardSetAgentTask is the cookie-authenticated human twin of POST
// /v1/agent/{conv}/task. It backs the Task column's edit dialog and accepts
// the same body shape: {"url":"https://…"} sets, while {"clear":true}
// clears. Resolving the selector first lets dashboard rows use stable agent_id
// handles; delegating to handleAgentTask keeps validation, label derivation,
// persistence, and response shape shared with the CLI/API path. The dashboard
// cookie is the operator-consent layer, so the synthetic peer is classified as
// human and does not depend on the target agent's self.task permission.
func dashboardSetAgentTask(w http.ResponseWriter, r *http.Request, convID string) {
	handleAgentTask(w, asDashboardHumanPeer(r), convID)
}

// notificationsStateJSON is the shared GET/POST response shape for the
// top-bar bell popover: the master switch, the per-type checklist (each
// canonical destination state → on/off, derived from the wildcard
// transition rules) and the human-messages intent. The Config tab edits
// the same underlying config.notifications block through the full-config
// save path; both views agree because both read these helpers.
func notificationsStateJSON(cfg *config.Config) map[string]any {
	var n *config.NotificationConfig
	if cfg != nil {
		n = cfg.Notifications
	}
	types := make(map[string]bool, len(config.NotifyTypes))
	for _, ty := range config.NotifyTypes {
		types[ty] = n.NotifyTypeEnabled(ty)
	}
	delivery := config.NotifyDeliveryOS
	if n != nil && n.Delivery != "" {
		delivery = n.Delivery
	}
	return map[string]any{
		"enabled":         n != nil && n.Enabled,
		"types":           types,
		"human_messages":  n.HumanMessagesIntent(),
		"access_requests": cfg.AccessRequestSystemNotification(),
		"present_pr":      cfg.PresentPRNotification(),
		"delivery":        delivery,
	}
}

// handleDashboardNotificationsAPI backs the top-bar bell popover (and is
// the lightweight twin of the Config tab's full-config editor for the
// notifications block in ~/.tclaude/config.json).
//
//	GET  → {enabled, types{state:bool…}, human_messages, access_requests, present_pr, delivery}
//	POST → any subset of {enabled?, types?{state:bool…}, human_messages?,
//	       access_requests?, present_pr?, delivery?}; only the provided
//	       fields change, response echoes the new state.
//
// The master `enabled` sits ABOVE the per-group/per-agent filters — off
// means nothing notifies, anywhere. The per-type `types` map toggles the
// wildcard transition rules ({from:"*", to:state}); from-specific or
// non-canonical "advanced" rules are preserved untouched (see
// config.SetNotifyType). `human_messages` is the notify-human OS-banner
// knob, default-on within an enabled block. `access_requests` is the
// --ask-human banner knob under agent config, default-off, and
// `present_pr` is the present-pr banner knob beside it, likewise
// default-off.
func handleDashboardNotificationsAPI(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		cfg, err := config.Load()
		if err != nil {
			http.Error(w, "load config: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, notificationsStateJSON(cfg))
	case http.MethodPost:
		var body struct {
			Enabled        *bool           `json:"enabled"`
			Types          map[string]bool `json:"types"`
			HumanMessages  *bool           `json:"human_messages"`
			AccessRequests *bool           `json:"access_requests"`
			PresentPR      *bool           `json:"present_pr"`
			Delivery       *string         `json:"delivery"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "expected body {enabled?, types?, human_messages?, access_requests?, present_pr?, delivery?}", http.StatusBadRequest)
			return
		}
		if body.Enabled == nil && body.Types == nil && body.HumanMessages == nil &&
			body.AccessRequests == nil && body.PresentPR == nil && body.Delivery == nil {
			http.Error(w, "no recognised field; expected one of enabled, types, human_messages, access_requests, present_pr, delivery", http.StatusBadRequest)
			return
		}
		// Reject an unknown channel up front — a clean 400 rather than a
		// stored value the notify path would silently degrade to OS.
		if body.Delivery != nil && !config.IsNotifyDelivery(*body.Delivery) {
			http.Error(w, "unknown notification delivery: "+*body.Delivery, http.StatusBadRequest)
			return
		}
		// Validate every type key up front so a typo is a clean 400 rather
		// than a silently-ignored no-op write.
		for k := range body.Types {
			if !config.IsNotifyType(k) {
				http.Error(w, "unknown notification type: "+k, http.StatusBadRequest)
				return
			}
		}
		// Serialized read-modify-write so a concurrent config writer
		// (another dashboard action, the Config tab save) can't drop this
		// change — and vice versa.
		saved, err := config.Update(func(cfg *config.Config, loadErr error) error {
			if loadErr != nil {
				// Load fell back to defaults, so a save here would replace
				// the corrupt file with defaults-plus-this-toggle — silently
				// discarding whatever it held (custom transitions, cooldown,
				// command, rate-limit, slop volumes…). Refuse; the Config
				// tab owns that recovery. Mirrors handleDashboardSlopVolumesPost.
				return errNotifConfigMalformed
			}
			if cfg.Notifications == nil {
				cfg.Notifications = config.DefaultConfig().Notifications
			}
			n := cfg.Notifications
			if body.Enabled != nil {
				n.Enabled = *body.Enabled
			}
			for ty, on := range body.Types {
				n.SetNotifyType(ty, on)
			}
			if len(body.Types) > 0 {
				n.MarkNotifyTypesKnown()
			}
			if body.HumanMessages != nil {
				if *body.HumanMessages {
					// Absence is the default-on state — keep the config
					// minimal rather than persisting an explicit `true`.
					n.HumanMessages = nil
				} else {
					off := false
					n.HumanMessages = &off
				}
			}
			// Both agent-block knobs are default-off, so an absent block
			// already means "both off": materialise it only when something
			// is actually being switched ON, rather than growing the saved
			// config an empty section meaning what its absence meant.
			on := func(p *bool) bool { return p != nil && *p }
			if cfg.Agent == nil && (on(body.AccessRequests) || on(body.PresentPR)) {
				cfg.Agent = &config.AgentConfig{}
			}
			if cfg.Agent != nil {
				if body.AccessRequests != nil {
					cfg.Agent.AccessRequestSystemNotification = *body.AccessRequests
				}
				if body.PresentPR != nil {
					cfg.Agent.PresentPRNotification = *body.PresentPR
				}
			}
			if body.Delivery != nil {
				// "os" is the default: store only a non-default choice so a
				// legacy config file does not grow a key meaning what its
				// absence already meant. (Validated above.)
				if *body.Delivery == "" || *body.Delivery == config.NotifyDeliveryOS {
					n.Delivery = ""
				} else {
					n.Delivery = *body.Delivery
				}
			}
			return nil
		})
		if errors.Is(err, errNotifConfigMalformed) {
			http.Error(w, "config.json on disk is corrupt — fix or replace it via the Config tab before changing notifications", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "save config: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, notificationsStateJSON(saved))
	default:
		http.Error(w, "GET or POST only", http.StatusMethodNotAllowed)
	}
}

// errNotifConfigMalformed signals that the bell popover's notification
// write refused because config.json failed to load — Update fell back to
// defaults and a blind save would discard the user's real config. The
// caller maps it to a 409 (the Config tab owns corrupt-file recovery).
// Mirrors errSlopConfigMalformed.
var errNotifConfigMalformed = errors.New("notifications config.json is malformed")

// dashboardAddMember is the cookie-auth twin of POST
// /v1/groups/{name}/members. Body: `{conv, role?, descr?}`.
// `conv` accepts a title / prefix / full conv-id selector and is
// resolved through agentwire.ResolveSelector — same rules as the CLI.
func dashboardAddMember(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	if fail := groupActiveFailure(g); fail != nil {
		http.Error(w, fail.Msg, fail.Status)
		return
	}
	if !routeMembershipMutationAllowed(w, g) {
		return
	}
	convID, fail := addGroupMember(r, g, nil)
	if fail != nil {
		http.Error(w, fail.Msg, fail.Status)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"conv_id": convID})
}

// dashboardSpawnInGroup is the cookie-auth twin of POST
// /v1/groups/{name}/spawn. Forks a fresh `tclaude session new -d --global`
// detached, waits for its conv-id to materialise, then joins it to the
// group with the supplied role/descr (and renames it to the supplied
// name). Delegates to handleGroupSpawn with a synthetic human peer so
// the inner requirePermission passes.
func dashboardSpawnInGroup(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	handleGroupSpawn(w, withSpawnQueueOrigin(asDashboardSpawnPeer(r), "dashboard"), g)
}

func dashboardRemoveMember(w http.ResponseWriter, g *db.AgentGroup, convSelector string) {
	if fail := groupActiveFailure(g); fail != nil {
		http.Error(w, fail.Msg, fail.Status)
		return
	}
	if !routeMembershipMutationAllowed(w, g) {
		return
	}
	if fail := removeGroupMember(g, convSelector); fail != nil {
		http.Error(w, fail.Msg, fail.Status)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func dashboardAddOwner(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	fail := groupActiveFailure(g)
	if fail == nil {
		var convID string
		if convID, fail = decodeGroupOwner(r); fail == nil {
			fail = addGroupOwner(g, convID, dashboardGranter)
		}
		if fail == nil {
			writeJSON(w, http.StatusOK, map[string]string{"conv_id": convID})
			return
		}
	}
	http.Error(w, fail.Msg, fail.Status)
}

func dashboardRemoveOwner(w http.ResponseWriter, g *db.AgentGroup, convSelector string) {
	fail := groupActiveFailure(g)
	if fail == nil {
		if fail = removeGroupOwner(g, convSelector); fail == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	http.Error(w, fail.Msg, fail.Status)
}

// handleDashboardSudoAPI is the cookie-auth twin of the daemon's
// /v1/sudo surface (peer-cred-auth on the Unix socket). Same DB
// writes, same human-only rules — the dashboard is human-only by
// definition, so these endpoints unconditionally treat the caller
// as human.
//
//	POST   /api/sudo                 → proactive grant (no popup —
//	                                   the cookie IS the human consent)
//	POST   /api/sudo/{id}/extend     → push one grant's expiry out
//	GET    /api/sudo/policy?agent_id=<id> → the limits for that agent
//	DELETE /api/sudo/{id}            → revoke one
//	DELETE /api/sudo?agent_id=<id>   → revoke all for one agent
//	DELETE /api/sudo?all=1           → revoke every active grant
//
// Grant reads (list / per-conv view) are not surfaced separately —
// the snapshot already exposes per-agent active sudo state, so the
// dashboard renders off that single round-trip.
func handleDashboardSudoAPI(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/sudo/policy" {
		handleDashboardSudoPolicy(w, r)
		return
	}
	if r.Method == http.MethodPost {
		if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/sudo/"), "/extend"); ok {
			handleDashboardSudoExtend(w, r, id)
			return
		}
		handleDashboardSudoGrant(w, r)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "POST or DELETE only", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/sudo")
	rest = strings.TrimPrefix(rest, "/")
	if rest != "" {
		// Per-id revoke: /api/sudo/{id}.
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			http.Error(w, "id must be a positive integer", http.StatusBadRequest)
			return
		}
		n, err := db.RevokeSudoGrant(id)
		if err != nil {
			http.Error(w, "revoke: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if n == 0 {
			http.Error(w, "no active grant with that id", http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revoked": n, "id": id})
		return
	}
	// Bulk revoke: /api/sudo?agent_id=… or /api/sudo?all=1.
	q := r.URL.Query()
	if q.Get("all") == "1" || q.Get("all") == "true" {
		n, err := db.RevokeAllActiveSudoGrants()
		if err != nil {
			http.Error(w, "revoke all: "+err.Error(), http.StatusInternalServerError)
			return
		}
		setAuditDetail(r, fmt.Sprintf("all agents, %d grants", n))
		writeJSON(w, http.StatusOK, map[string]any{"revoked": n, "scope": "all"})
		return
	}
	agentID := strings.TrimSpace(q.Get("agent_id"))
	if agentID == "" {
		http.Error(w, "DELETE /api/sudo requires ?agent_id=<id> or ?all=1", http.StatusBadRequest)
		return
	}
	if u, err := url.QueryUnescape(agentID); err == nil {
		agentID = u
	}
	actor, err := db.GetAgent(agentID)
	if err != nil {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if actor == nil {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}
	setAuditTargetConv(r, actor.CurrentConvID)
	setAuditTargetLabel(r, auditConvLabel(actor.CurrentConvID))
	n, err := db.RevokeSudoGrantsByAgent(actor.AgentID)
	if err != nil {
		http.Error(w, "revoke by agent: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n, "agent_id": actor.AgentID})
}

// sudoPolicyForAgent resolves the policy for an active agent, or answers the
// request and returns ok=false.
func sudoPolicyForAgent(w http.ResponseWriter, agentID string) (*db.Agent, string, resolvedSudo, bool) {
	actor, err := db.GetAgent(strings.TrimSpace(agentID))
	if err != nil {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusInternalServerError)
		return nil, "", resolvedSudo{}, false
	}
	if actor == nil || !actor.Active() {
		http.Error(w, "active agent not found", http.StatusNotFound)
		return nil, "", resolvedSudo{}, false
	}
	title := ""
	if row := agentwire.FreshConvRowResolved(actor.CurrentConvID); row != nil {
		title = agentwire.DisplayTitle(row)
	}
	cfg, _ := config.Load()
	return actor, title, resolveSudoConfig(cfg, actor.CurrentConvID, actor.AgentID, title), true
}

// handleDashboardSudoPolicy tells the sudo editor the limits for one agent.
func handleDashboardSudoPolicy(w http.ResponseWriter, r *http.Request) {
	_, _, policy, ok := sudoPolicyForAgent(w, r.URL.Query().Get("agent_id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, sudoPolicyWire(policy))
}

// handleDashboardSudoExtend adds time to one active grant. A slug put on the
// blocklist since the grant was made is refused, like a fresh grant.
func handleDashboardSudoExtend(w http.ResponseWriter, r *http.Request, rawID string) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil {
		http.Error(w, "id must be a positive integer", http.StatusBadRequest)
		return
	}
	var body struct {
		Duration string `json:"duration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	by, err := time.ParseDuration(strings.TrimSpace(body.Duration))
	if err != nil || by <= 0 {
		http.Error(w, "duration must be a positive duration such as 15m", http.StatusBadRequest)
		return
	}
	grant, err := db.GetSudoGrant(id)
	if err != nil {
		http.Error(w, "read grant: "+err.Error(), http.StatusInternalServerError)
		return
	}
	now := time.Now()
	if !grant.IsActive(now) {
		http.Error(w, "no active grant with that id", http.StatusNotFound)
		return
	}
	_, _, policy, ok := sudoPolicyForAgent(w, grant.AgentID)
	if !ok {
		return
	}
	if blocked := blockedSlugs([]string{grant.Slug}, policy.Blocklist); len(blocked) > 0 {
		http.Error(w, "slug blocklisted from sudo: "+grant.Slug, http.StatusForbidden)
		return
	}
	expires, refusal := extendedSudoExpiry(grant.ExpiresAt, now, by, policy)
	if refusal != "" {
		http.Error(w, refusal, http.StatusBadRequest)
		return
	}
	n, err := db.ExtendSudoGrant(id, expires)
	if err != nil {
		http.Error(w, "extend: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if n == 0 {
		http.Error(w, "no active grant with that id", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "expires_at": expires.Format(time.RFC3339Nano)})
}

// handleDashboardSudoGrant is the cookie-auth front for proactive
// sudo grants. The dashboard cookie + Origin pinning is the human-
// consent layer here; an agent reaching this endpoint would have
// to forge the cookie, which is the same threat model that protects
// every other dashboard mutate.
//
// Body shape and validation logic are shared with the daemon's
// /v1/sudo POST path via proactiveSudoGrantFailure / insertSudoBundle /
// resolveSudoDuration. The granter label is
// "<human-dashboard>:proactive" so audit can distinguish dashboard
// grants from CLI grants and from agent-requested ones.
func handleDashboardSudoGrant(w http.ResponseWriter, r *http.Request) {
	if rest := strings.TrimPrefix(r.URL.Path, "/api/sudo"); rest != "" && rest != "/" {
		http.Error(w, "POST /api/sudo only (no path suffix)", http.StatusBadRequest)
		return
	}
	var body struct {
		AgentID  string   `json:"agent_id"`
		Slugs    []string `json:"slugs"`
		Duration string   `json:"duration"`
		Reason   string   `json:"reason"`
		// Scopes narrows individual slugs, in the permissions editor's wire
		// shape. A slug it does not name is granted unscoped.
		Scopes map[string]json.RawMessage `json:"scopes"`
		// Carry names the slugs also stored for all future Stewards, with
		// this grant's expiry. Only a live Steward may name any.
		Carry []string `json:"carry"`
		// Uses limits individual slugs to that many uses. It ends the grant at
		// whichever limit comes first, this or the duration.
		Uses map[string]int64 `json:"uses"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	body.AgentID = strings.TrimSpace(body.AgentID)
	if body.AgentID == "" {
		http.Error(w, "missing agent_id (stable id of the agent to elevate)",
			http.StatusBadRequest)
		return
	}
	body.Slugs = dedupeNonEmpty(body.Slugs)
	if len(body.Slugs) == 0 {
		http.Error(w, "slugs[] is required (at least one slug to elevate)",
			http.StatusBadRequest)
		return
	}
	actor, title, policy, ok := sudoPolicyForAgent(w, body.AgentID)
	if !ok {
		return
	}
	convID := actor.CurrentConvID
	if fail := proactiveSudoGrantFailure(convID, body.Slugs, policy); fail != nil {
		http.Error(w, fail.Msg, fail.Status)
		return
	}
	if len(body.Carry) > 0 && !isLiveSteward(convID) {
		http.Error(w, "only a live Steward's grants can be kept for future Stewards", http.StatusForbidden)
		return
	}
	for _, slug := range body.Carry {
		if !slices.Contains(body.Slugs, slug) {
			http.Error(w, "carry names slug "+slug+" which the grant does not include", http.StatusBadRequest)
			return
		}
	}

	scopes := map[string]string{}
	for slug, raw := range body.Scopes {
		if !slices.Contains(body.Slugs, slug) {
			http.Error(w, "scope given for slug "+slug+" which the grant does not include", http.StatusBadRequest)
			return
		}
		canonical, err := canonicalPermissionScopeForSlug(slug, string(raw))
		if err != nil {
			http.Error(w, "invalid scope for slug "+slug+": "+err.Error(), http.StatusBadRequest)
			return
		}
		scopes[slug] = canonical
	}
	for slug, uses := range body.Uses {
		if !slices.Contains(body.Slugs, slug) {
			http.Error(w, "uses given for slug "+slug+" which the grant does not include", http.StatusBadRequest)
			return
		}
		if !slices.Contains(countableSudoSlugs, slug) {
			http.Error(w, slug+" takes no use limit. "+sudoUseLimitRefusal(slug), http.StatusBadRequest)
			return
		}
		if uses < 1 || uses > maxSudoUses {
			http.Error(w, fmt.Sprintf("uses for %s must be between 1 and %d", slug, maxSudoUses), http.StatusBadRequest)
			return
		}
		if scope, err := permissionScopeForEval(scopes[slug]); err != nil || len(scope[ScopeDimPeer]) != 0 {
			http.Error(w, "a use limit covers local actions only, so "+slug+" cannot have one with a peer scope", http.StatusBadRequest)
			return
		}
	}
	dur, ok := resolveSudoDuration(w, body.Duration, policy)
	if !ok {
		return
	}
	out, status := insertSudoBundle(actor.AgentID, convID, title, body.Slugs, scopes, body.Uses, dur,
		strings.TrimSpace(body.Reason), dashboardSudoGranter)
	for _, grant := range out.Grants {
		if grant.ID > 0 && slices.Contains(body.Carry, grant.Slug) {
			if err := db.CarrySudoGrant(grant.ID); err != nil {
				http.Error(w, "save for future Stewards: "+err.Error(), http.StatusInternalServerError)
				return
			}
		}
	}
	writeJSON(w, status, out)
}

// handleDashboardPermissionsAPI is the cookie-auth endpoint behind the
// dashboard's permanent-permission editor. It applies a batch of
// per-conv tri-state overrides in a single round-trip:
//
//	POST /api/permissions
//	  { "conv": "<selector>",
//	    "overrides": { "<slug>": "grant" | "deny" | "default" },
//	    "scopes":    { "<slug>": { "<dim>": ["<matcher>", …] } } }
//
// A slug's scope narrows its GRANT to the actions matching it (dimensions
// AND, matchers within a dimension OR). Sending {} for a slug writes it
// unscoped — which is how the editor clears a scope — while OMITTING a slug
// from scopes{} keeps whatever scope is stored. A scope on a slug not being
// granted is a 400 rather than a silent drop, and a deny never carries one: a
// deny is unconditional by design, so a scoped deny would be a hole, not a
// narrowing.
//
// "grant" / "deny" write an agent_permissions row; "default" clears any
// existing row so the slug falls back to the config defaults. Slugs
// absent from the map are left untouched. These are PERMANENT
// overrides — distinct from the time-bounded `+ sudo` elevation.
//
// scopes is optional and only meaningful beside a "grant": it narrows the
// written grant to the given dimensions (§4). It exists because deny rows
// carry NO scope by design, so the stored scope of a grant is gone the moment
// the editor flips it to deny — a later flip back to grant has nothing to
// restore and would otherwise silently write the UNSCOPED, widest form. With
// scopes the caller re-states the narrowing in the same round-trip, making the
// flip non-lossy; without it the widening still happens and is the caller's
// explicit choice. A "grant" whose effect is unchanged is skipped entirely, so
// re-posting the current state never disturbs a scope already stored.
//
// The dashboard cookie + Origin pin is the human-consent layer, same as
// every other /api mutation; the granter is recorded as
// "<human-dashboard>". The whole batch is validated before any write,
// so a malformed slug / effect can't leave a partial apply behind.
//
// No attenuation check runs here (unlike /v1/permissions/grant and the spawn
// path): checkDashboardAuth admits only the authenticated human operator —
// via the loopback cookie or the remote listener's stronger mTLS + passphrase
// bar — and the human is unconstrained by attenuation by design. An agent
// cannot reach this endpoint, so there is no granter scope to attenuate
// against.
func handleDashboardPermissionsAPI(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Conv      string            `json:"conv"`
		Overrides map[string]string `json:"overrides"`
		// Scopes narrows individual GRANT overrides — slug → {dim: [matchers]}
		// — in the same request that sets the effects. A slug PRESENT with an
		// empty object is written unscoped, which is how the editor clears a
		// scope; a slug absent from this map keeps whatever scope is stored.
		Scopes map[string]json.RawMessage `json:"scopes"`
		// Rules is slug → db.GrantRule for a grant with a scope. A slug absent
		// from it keeps the rule that is stored beside a scope, and a new grant
		// without one holds back.
		Rules map[string]string `json:"rules"`
		// Carry is the Steward editor's per-grant choice: true stores the slug
		// for all future Stewards, false stops doing so. On a slug set back to
		// default, true takes it off this Steward and keeps what is stored for
		// future ones. Only a live Steward may name it.
		Carry map[string]bool `json:"carry"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	body.Conv = strings.TrimSpace(body.Conv)
	if body.Conv == "" {
		http.Error(w, "missing conv (selector for the agent to edit)", http.StatusBadRequest)
		return
	}
	if len(body.Overrides) == 0 {
		http.Error(w, "overrides{} is required (at least one slug → grant|deny|default)", http.StatusBadRequest)
		return
	}
	// Validate and canonicalize the whole batch before the first write, so a
	// rejected scope cannot leave half of it applied.
	scopeJSON := map[string]string{}
	for slug, effect := range body.Overrides {
		if !IsKnownPermSlug(slug) {
			http.Error(w, "unknown permission slug: "+slug, http.StatusBadRequest)
			return
		}
		switch effect {
		case db.PermEffectGrant, db.PermEffectDeny, "default":
		default:
			http.Error(w, "invalid effect "+strconv.Quote(effect)+" for slug "+slug+
				" (want grant, deny, or default)", http.StatusBadRequest)
			return
		}
		canonical, err := canonicalPermissionScopeForSlug(slug, string(body.Scopes[slug]))
		if err != nil {
			http.Error(w, "invalid scope for slug "+slug+": "+err.Error(), http.StatusBadRequest)
			return
		}
		// A scope on a slug that is not being granted is refused rather than
		// silently dropped: it means the caller and the daemon disagree about
		// what is being written. A deny is unconditional by design.
		if canonical != "" && effect != db.PermEffectGrant {
			http.Error(w, "slug "+slug+" carries a scope but is not a grant; only a grant can be scoped",
				http.StatusBadRequest)
			return
		}
		scopeJSON[slug] = canonical
	}
	for slug := range body.Scopes {
		if _, ok := body.Overrides[slug]; !ok {
			http.Error(w, "scope given for slug "+slug+" which the overrides batch does not set",
				http.StatusBadRequest)
			return
		}
	}
	for slug, rule := range body.Rules {
		if _, err := parseGrantRule(rule); err != nil || body.Overrides[slug] != db.PermEffectGrant {
			http.Error(w, "invalid rule "+strconv.Quote(rule)+" for slug "+slug+" (want adds or instead, on a grant)", http.StatusBadRequest)
			return
		}
	}
	res, _, err := agentwire.ResolveSelector(body.Conv)
	if err != nil {
		http.Error(w, "resolve conv: "+err.Error(), http.StatusNotFound)
		return
	}
	for slug, effect := range body.Overrides {
		if effect != db.PermEffectGrant {
			continue
		}
		if refusal := refuseExternalStewardGrant(res.ConvID, slug); refusal != "" {
			http.Error(w, refusal, http.StatusConflict)
			return
		}
		scope, err := permissionScopeForEval(scopeJSON[slug])
		if err != nil {
			http.Error(w, "invalid scope for slug "+slug+": "+err.Error(), http.StatusBadRequest)
			return
		}
		if refusal := refuseExternalStewardSpawnGrant(res.ConvID, slug, scope); refusal != "" {
			http.Error(w, refusal, http.StatusConflict)
			return
		}
	}
	steward := isLiveSteward(res.ConvID)
	var overridesBefore map[string]db.PermissionOverride
	if steward {
		var err error
		if overridesBefore, err = agentPermissionOverrides(res.ConvID); err != nil {
			http.Error(w, "read overrides: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if len(body.Carry) > 0 && !steward {
		http.Error(w, "only a live Steward's grants can be kept for future Stewards", http.StatusForbidden)
		return
	}
	var storedForFuture map[string]db.PermissionOverride
	for slug, carry := range body.Carry {
		if !carry {
			continue
		}
		effect, ok := body.Overrides[slug]
		if ok && effect == "default" {
			// Default with carry true takes the grant off this Steward and keeps
			// what is stored for future ones, which needs something stored.
			if storedForFuture == nil {
				var err error
				if storedForFuture, err = db.ListStewardCarriedPermissions(); err != nil {
					http.Error(w, "read stored permissions: "+err.Error(), http.StatusInternalServerError)
					return
				}
			}
			if _, held := storedForFuture[slug]; !held {
				http.Error(w, "carry keeps slug "+slug+" for future Stewards, but nothing is stored for it", http.StatusBadRequest)
				return
			}
			continue
		}
		if !ok {
			http.Error(w, "carry names slug "+slug+" which the batch does not grant or deny", http.StatusBadRequest)
			return
		}
	}
	currentOverrides, err := agentPermissionOverrides(res.ConvID)
	if err != nil {
		http.Error(w, "load current overrides: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// A stored scope this build cannot decode authorizes nothing at the gate.
	// Overwriting it from here would turn a grant that permits NOTHING into one
	// that permits everything, off an editor that could not even show what it
	// was replacing — so refuse, unless the caller is deleting the row
	// (default) or making it a deny, both of which only ever remove authority.
	// Checked for the whole batch before the first write.
	for slug, stored := range currentOverrides {
		if stored.Scope == "" || permissionScopeFromJSON(stored.Scope) != nil {
			continue
		}
		switch body.Overrides[slug] {
		case "", "default", db.PermEffectDeny:
		default:
			http.Error(w, "refusing to overwrite "+slug+
				": its stored scope cannot be read by this build (edit it with `tclaude agent permissions`, or set it back to Default first)",
				http.StatusConflict)
			return
		}
	}
	// A peer's write is recorded as the peer's: a group= scope it wrote
	// then pins the group's name (peerNameBindsAGrant).
	granter := dashboardGranter
	if a := peerGrantFromRequest(r); a != nil {
		granter = "peer:" + a.peer
	}
	changed := 0
	for slug, effect := range body.Overrides {
		stored, held := currentOverrides[slug]
		if effect == "default" {
			if !held {
				continue // already at the inherited default
			}
			if _, err := db.RevokeAgentPermission(res.ConvID, slug); err != nil {
				http.Error(w, "clear "+slug+": "+err.Error(), http.StatusInternalServerError)
				return
			}
			changed++
			continue
		}
		// A slug the batch does not mention in scopes keeps whatever scope is
		// stored. The editor posts EVERY displayed slug at its current effect,
		// so treating a missing scope as "unscoped" would strip the narrowing
		// off every scoped grant on the agent each time the human saved an
		// unrelated row. A deny stores no scope, which is exactly why a
		// deny→grant flip has nothing to keep (see the doc comment).
		desired := stored.Scope
		if _, given := body.Scopes[slug]; given {
			desired = scopeJSON[slug]
		}
		if effect != db.PermEffectGrant {
			desired = ""
		}
		next := db.PermissionOverride{Effect: effect, Scope: desired}
		if effect == db.PermEffectGrant {
			next.Rule = ruleAfter(stored, desired, db.GrantRule(strings.TrimSpace(body.Rules[slug])))
		}
		// A scope change is a real change even when the effect is unchanged:
		// narrowing an existing grant is the whole point of the scope pickers.
		// So is its rule.
		if held && stored == next {
			continue // already at the requested grant/deny with the same scope
		}
		if err := db.SetAgentPermission(res.ConvID, slug, next, granter); err != nil {
			http.Error(w, "set "+slug+": "+err.Error(), http.StatusInternalServerError)
			return
		}
		changed++
	}
	if steward {
		if err := saveStewardCarry(res.ConvID, overridesBefore, body.Overrides, body.Carry); err != nil {
			http.Error(w, "save for future Stewards: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	// A peer reads the agent's overrides from its own projection, which
	// leaves out what it may not see; the editor reloads from it.
	if peerGrantFromRequest(r) != nil {
		writeJSON(w, http.StatusOK, map[string]any{"conv_id": res.ConvID, "changed": changed})
		return
	}
	overrides, _ := db.ListAgentPermissionOverridesForConv(res.ConvID)
	effective, _ := db.ListAgentPermissionsForConv(res.ConvID)
	// The editor reseeds its chips from the response, so it has to carry what
	// was actually stored rather than what was posted.
	savedScopes, savedRules := map[string]PermissionScope{}, map[string]db.GrantRule{}
	if saved, err := agentPermissionOverrides(res.ConvID); err == nil {
		for slug, row := range saved {
			if scope := permissionScopeFromJSON(row.Scope); len(scope) > 0 {
				savedScopes[slug], savedRules[slug] = scope, row.Rule
			}
		}
	}
	title := ""
	if row := agentwire.FreshConvRowResolved(res.ConvID); row != nil {
		title = agentwire.DisplayTitle(row)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"conv_id":   res.ConvID,
		"title":     title,
		"changed":   changed,
		"overrides": overrides,
		"scopes":    savedScopes,
		"rules":     savedRules,
		"effective": effective,
	})
}
