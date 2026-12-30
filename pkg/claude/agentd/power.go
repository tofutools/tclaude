package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The dashboard's power buttons — a matched pair of bulk controls,
// each behind the same cookie + Origin pin as every other /api
// mutation:
//
//   - Shutdown   (POST /api/shutdown)  — stop a scope of running
//     agents fast. Stop-only: no conversation, enrollment, group or
//     permission row is touched, so every shut-down agent is
//     reinstatable by simply resuming its session.
//   - Power On   (POST /api/power-on)  — the inverse: resume every
//     OFFLINE agent in scope. Resume-only: it reuses the per-agent
//     session-resume primitive (resumeOneConv) and starts nothing
//     that wasn't already a recorded conversation.
//
// Both take the same two scopes, picked by the request body:
//   - {"scope":"group","group":"<name>"} — the members of one group
//     (the same membership set `tclaude agent groups stop` / `resume`
//     walk; owner-only rows are not members and are left alone).
//   - {"scope":"all"} — every agent on the dashboard's active roster
//     (db.ListActiveAgents): grouped and ungrouped alike.
//     Retired/superseded convs are excluded by ListActiveAgents. The
//     request comes from the human's browser, so there is no "self"
//     to exclude.
//
// The two are mirror images at collection time: shutdown collects the
// ALIVE convs in scope (aliveConvIDs) and skips the offline ones;
// power-on collects the OFFLINE convs (offlineConvIDs) and skips the
// alive ones. An agent already in the desired state is never in the
// target list and so gets no outcome row.
//
// Per agent, shutdown escalates gracefully: inject /exit (soft), wait
// a grace window, and force-kill the tmux session only if the agent
// is still alive when the window closes. Every agent in scope is
// escalated in PARALLEL so one hung agent can't delay the rest.
// Power-on runs each human-authorized resume in parallel and joins the
// per-agent outcomes before replying. That keeps the bulk button on the same
// resume path as an individual dashboard wake while avoiding one slow launch
// serialising the rest of the scope.

// shutdownGrace is the soft→hard escalation window: how long an agent
// has to honour its injected /exit before it gets force-killed. A
// package var (not a const) so it stays overridable; the per-request
// `grace_ms` body field overrides it per call — the flow test passes
// a few milliseconds so it never sleeps for real seconds.
var shutdownGrace = 10 * time.Second

// shutdownPollInterval is the gap between liveness polls while waiting
// out the grace window. Small enough that a quick exiter is noticed
// promptly, large enough not to spin.
var shutdownPollInterval = 100 * time.Millisecond

// shutdownGraceCap bounds the per-request grace override so a browser
// bug (or a fat-fingered value) can't wedge the request for minutes.
const shutdownGraceCap = 2 * time.Minute

// powerOnConcurrency bounds the expensive part of bulk resume: each worker
// performs synchronous database/filesystem checks and starts a child process.
// A small pool keeps group/global operations parallel without turning a large
// dashboard roster into an unbounded process and file-descriptor burst.
const powerOnConcurrency = 4

// Per-agent outcome strings for a shutdown. Stable wire values — the
// dashboard reads them back into the result toast.
const (
	shutdownExited  = "exited_gracefully" // honoured /exit within the grace window
	shutdownKilled  = "force_killed"      // still alive after grace → tmux kill-session
	shutdownOffline = "already_offline"   // raced — exited between collection and escalation
	shutdownFailed  = "failed"            // neither /exit nor kill-session succeeded
)

// Per-agent outcome strings for a power-on. Stable wire values.
const (
	powerOnResumed       = "resumed"        // a fresh tmux session was spawned for the conv
	powerOnAlreadyOnline = "already_online" // raced — came online between collection and resume
	powerOnFailed        = "failed"         // the resume spawn failed
)

// powerAgentOutcome is the per-agent result of one power op — shared
// by the shutdown and power-on responses; the Outcome string says
// which op (and which result) it carries.
type powerAgentOutcome struct {
	// AgentID is the powered agent's stable actor key — the canonical ID
	// the dashboard/CLI leads with; ConvID is the live generation behind
	// it (kept as the snapshot/hover). "" when the conv is not a known
	// agent.
	AgentID string `json:"agent_id,omitempty"`
	ConvID  string `json:"conv_id"`
	Title   string `json:"title,omitempty"`
	Outcome string `json:"outcome"`          // shutdown: exited_gracefully|force_killed|already_offline|failed — power-on: resumed|already_online|failed
	Detail  string `json:"detail,omitempty"` // human-readable note (escalation reason / error)
	// Warnings are the resume's, for an agent that a power-on brought up.
	Warnings []string `json:"warnings,omitempty"`
}

// shutdownResp is the wire shape returned by /api/shutdown. Agents is
// always non-nil so the dashboard can iterate it unconditionally.
type shutdownResp struct {
	Scope            string              `json:"scope"`
	Group            string              `json:"group,omitempty"`
	GraceMs          int64               `json:"grace_ms"`
	Targeted         int                 `json:"targeted"`
	ExitedGracefully int                 `json:"exited_gracefully"`
	ForceKilled      int                 `json:"force_killed"`
	AlreadyOffline   int                 `json:"already_offline"`
	Failed           int                 `json:"failed"`
	Agents           []powerAgentOutcome `json:"agents"`
}

// powerOnResp is the wire shape returned by /api/power-on. Agents is
// always non-nil so the dashboard can iterate it unconditionally.
type powerOnResp struct {
	Scope         string              `json:"scope"`
	Group         string              `json:"group,omitempty"`
	Targeted      int                 `json:"targeted"`
	Resumed       int                 `json:"resumed"`
	AlreadyOnline int                 `json:"already_online"`
	Failed        int                 `json:"failed"`
	Agents        []powerAgentOutcome `json:"agents"`
}

// handleShutdown is the cookie-auth endpoint behind the dashboard's
// group-level and whole-dashboard Shutdown buttons. Body:
//
//	POST /api/shutdown
//	  {"scope":"group","group":"<name>"}   — one group's alive members
//	  {"scope":"all"}                      — every alive agent
//	  optional: "grace_ms": <int>          — override the escalation
//	                                         window (default 10s; the
//	                                         flow test passes a tiny
//	                                         value so it never really
//	                                         sleeps)
//
// The dashboard cookie + Origin pin is the human-consent layer, same
// as every other /api mutation. The op is stop-only — it never
// deletes a conversation, enrollment, group membership or permission
// — so it needs no confirm beyond the modal the dashboard already
// shows.
func handleShutdown(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Scope   string `json:"scope"`
		Group   string `json:"group"`
		GraceMs *int64 `json:"grace_ms"` // nil → shutdownGrace default
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}

	scope := strings.TrimSpace(body.Scope)
	groupName, memberIDs, ok := resolvePowerScope(w, scope, body.Group)
	if !ok {
		return
	}
	serveShutdown(w, scope, groupName, aliveConvIDs(memberIDs), shutdownGraceFor(body.GraceMs))
}

// handleGroupShutdown serves POST /api/groups/{name}/shutdown: the group
// scope of /api/shutdown, addressed by its path so a peer's grant for that
// one group can cover it (peer_grant_routes.go). Body: {grace_ms?}.
func handleGroupShutdown(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	var body struct {
		GraceMs *int64 `json:"grace_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	memberIDs, ok := groupMemberConvIDs(w, g)
	if !ok {
		return
	}
	targets := aliveConvIDs(memberIDs)
	if !peerMayPower(w, r, targets, PermGroupsMembersStop) {
		return
	}
	serveShutdown(w, "group", g.Name, targets, shutdownGraceFor(body.GraceMs))
}

// peerMayPower holds a peer's group shut down or power on to the agents its
// grant covers in every group they belong to, as its per-agent stop and
// wake are (peerAgentActionAllowed): the route's grant names only the group
// in its path, and a member may also sit in a group the peer holds nothing
// in. A local caller passes.
func peerMayPower(w http.ResponseWriter, r *http.Request, targets []string, slug string) bool {
	a := peerGrantFromRequest(r)
	if a == nil {
		return true
	}
	for _, conv := range targets {
		if !peerAgentActionAllowed(a.peer, conv, slug) {
			writeError(w, http.StatusForbidden, "permission", fmt.Sprintf("requires %s for every affected group", slug))
			return false
		}
	}
	return true
}

// shutdownGraceFor resolves the grace window: the body override wins,
// clamped to [0, cap]. 0 is legitimate ("no grace — escalate immediately").
func shutdownGraceFor(ms *int64) time.Duration {
	if ms == nil {
		return shutdownGrace
	}
	grace := time.Duration(max(*ms, 0)) * time.Millisecond
	return min(grace, shutdownGraceCap)
}

// serveShutdown stops targets, running agents, and reports each.
func serveShutdown(w http.ResponseWriter, scope, groupName string, targets []string, grace time.Duration) {

	outcomes := runShutdown(targets, grace)
	// Deterministic order so the dashboard list (and the flow test)
	// don't depend on goroutine scheduling.
	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].ConvID < outcomes[j].ConvID })

	resp := shutdownResp{
		Scope:    scope,
		Group:    groupName,
		GraceMs:  grace.Milliseconds(),
		Targeted: len(outcomes),
		Agents:   outcomes,
	}
	for _, o := range outcomes {
		switch o.Outcome {
		case shutdownExited:
			resp.ExitedGracefully++
		case shutdownKilled:
			resp.ForceKilled++
		case shutdownOffline:
			resp.AlreadyOffline++
		default:
			resp.Failed++
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handlePowerOn is the cookie-auth endpoint behind the dashboard's
// group-level and whole-dashboard Power On buttons — the inverse of
// handleShutdown. Body:
//
//	POST /api/power-on
//	  {"scope":"group","group":"<name>"}   — one group's offline members
//	  {"scope":"all"}                      — every offline agent
//
// For each OFFLINE agent in scope it spawns a fresh detached tmux
// session for the conv (resumeOneConv — the same primitive the
// per-agent "wake" button and `tclaude agent groups resume` use).
// Agents already online are skipped at collection, mirroring how
// shutdown skips already-offline ones. Resume-only: nothing is
// created that wasn't already a recorded conversation, so the
// dashboard cookie + Origin pin is consent enough — no extra gating.
func handlePowerOn(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Scope string `json:"scope"`
		Group string `json:"group"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}

	scope := strings.TrimSpace(body.Scope)
	groupName, memberIDs, ok := resolvePowerScope(w, scope, body.Group)
	if !ok {
		return
	}
	servePowerOn(w, r, scope, groupName, offlineConvIDs(memberIDs))
}

// handleGroupPowerOn serves POST /api/groups/{name}/power-on: the group
// scope of /api/power-on, addressed by its path like handleGroupShutdown.
func handleGroupPowerOn(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	memberIDs, ok := groupMemberConvIDs(w, g)
	if !ok {
		return
	}
	targets := offlineConvIDs(memberIDs)
	if !peerMayPower(w, r, targets, PermGroupsMembersResume) {
		return
	}
	servePowerOn(w, r, "group", g.Name, targets)
}

// servePowerOn resumes targets, offline agents, and reports each.
func servePowerOn(w http.ResponseWriter, r *http.Request, scope, groupName string, targets []string) {

	outcomes := runPowerOn(targets, startFolderAnswer{Person: startedByOperator(r, "")})
	// Deterministic order so the dashboard list (and the flow test)
	// don't depend on map iteration.
	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].ConvID < outcomes[j].ConvID })

	resp := powerOnResp{
		Scope:    scope,
		Group:    groupName,
		Targeted: len(outcomes),
		Agents:   outcomes,
	}
	for _, o := range outcomes {
		switch o.Outcome {
		case powerOnResumed:
			resp.Resumed++
		case powerOnAlreadyOnline:
			resp.AlreadyOnline++
		default:
			resp.Failed++
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// resolvePowerScope resolves a power-button scope — "group" (with a
// non-empty name) or "all" — to the set of member conv-ids in scope,
// and the canonical group name ("" for the "all" scope, echoed back
// in the response). It writes the HTTP error and returns ok=false on
// a bad scope, a missing group, or a DB error.
//
// Liveness filtering is the caller's job: shutdown narrows to the
// alive convs, power-on to the offline ones. Both ops resolve scope
// the same way, so this is the single place "what is in scope" is
// decided.
func resolvePowerScope(w http.ResponseWriter, scope, group string) (resolvedGroup string, convIDs []string, ok bool) {
	switch scope {
	case "group":
		groupName := strings.TrimSpace(group)
		if groupName == "" {
			http.Error(w, "scope \"group\" requires a non-empty \"group\" name", http.StatusBadRequest)
			return "", nil, false
		}
		g, err := db.GetAgentGroupByName(groupName)
		if err != nil {
			http.Error(w, "group lookup: "+err.Error(), http.StatusInternalServerError)
			return "", nil, false
		}
		if g == nil {
			http.Error(w, "no such group "+groupName, http.StatusNotFound)
			return "", nil, false
		}
		ids, ok := groupMemberConvIDs(w, g)
		return groupName, ids, ok
	case "all":
		agents, err := db.ListActiveAgents()
		if err != nil {
			http.Error(w, "list agents: "+err.Error(), http.StatusInternalServerError)
			return "", nil, false
		}
		ids := make([]string, 0, len(agents))
		for _, a := range agents {
			ids = append(ids, a.CurrentConvID)
		}
		return "", ids, true
	default:
		http.Error(w, "invalid scope "+strconv.Quote(scope)+" (expected \"group\" or \"all\")", http.StatusBadRequest)
		return "", nil, false
	}
}

// aliveConvIDs filters convIDs down to the ones with a live tmux
// session right now, de-duplicating along the way. Collection-time
// liveness is only a snapshot — the escalation re-checks per agent,
// so a conv that dies between here and there still resolves cleanly
// (already_offline).
func aliveConvIDs(convIDs []string) []string {
	seen := make(map[string]bool, len(convIDs))
	out := []string{}
	for _, id := range convIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if pickAliveSession(id) != nil {
			out = append(out, id)
		}
	}
	return out
}

// offlineConvIDs is the mirror of aliveConvIDs: it filters convIDs
// down to the ones with NO live tmux session, de-duplicating along
// the way. Empty conv-ids — placeholder members with no conversation
// yet — are dropped here: they have no .jsonl to resume from.
// Collection-time liveness is a snapshot; resumeOneConv re-checks per
// agent, so a conv that comes online between here and there still
// resolves cleanly (already_online).
func offlineConvIDs(convIDs []string) []string {
	seen := make(map[string]bool, len(convIDs))
	out := []string{}
	for _, id := range convIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		// An external steward is never live here, and is not tclaude's to start.
		if pickAliveSession(id) == nil && !db.IsExternalStewardConv(id) {
			out = append(out, id)
		}
	}
	return out
}

// runShutdown escalates every target in parallel and returns one
// outcome per target, in input order. Each agent gets its own
// goroutine; the caller (the HTTP handler) blocks on the WaitGroup so
// the response carries the full summary. A hung agent only delays its
// own slot — never the others.
func runShutdown(targets []string, grace time.Duration) []powerAgentOutcome {
	outcomes := make([]powerAgentOutcome, len(targets))
	// Deliberately unbounded (limit = the whole cohort): a shutdown is the one
	// bulk op whose wall-clock IS the grace window, and queueing agents behind
	// a small pool would multiply it by the number of batches. Each worker is
	// asleep in a poll for almost all of that time.
	forEachAgentConcurrently(targets, len(targets), func(i int, convID string) {
		outcomes[i] = escalateShutdown(convID, grace)
	})
	return outcomes
}

// runPowerOn resumes every offline target in parallel and returns one outcome
// per target, in input order. The dashboard cookie has already authenticated
// the human, so each worker uses the same trust-root resume as the individual
// dashboard wake button. The caller joins all workers before summarising the
// successes and failures.
func runPowerOn(targets []string, answer startFolderAnswer) []powerAgentOutcome {
	return runPowerOnWithResume(targets, func(convID string) memberOpResult {
		return resumeOneConvLocked(convID, resumeOptions{StartFolder: answer})
	})
}

func runPowerOnWithResume(targets []string, resume func(string) memberOpResult) []powerAgentOutcome {
	outcomes := make([]powerAgentOutcome, len(targets))
	forEachAgentConcurrently(targets, powerOnConcurrency, func(i int, convID string) {
		out := powerAgentOutcome{AgentID: peerAgentID(convID), ConvID: convID, Title: agentwire.FreshTitle(convID)}
		res := resume(convID)
		switch res.Action {
		case "resumed":
			// The spawn was launched — now confirm the agent actually came up.
			// Without this a resume that dies during harness startup reports
			// success and the operator is left with a "resumed" agent that is
			// not running.
			if !confirmConvOnline(convID, powerOnOnlineGrace) {
				out.Outcome = powerOnFailed
				out.Detail = "resume was launched but the agent did not come online within " +
					powerOnOnlineGrace.String()
				break
			}
			out.Outcome, out.Warnings = powerOnResumed, res.Warnings
		case "skipped:already_online":
			// Raced — the agent came online between collection and now.
			out.Outcome = powerOnAlreadyOnline
		default:
			// "error" — the resume spawn failed — or "error:missing_cwd", the
			// agent's recorded launch dir was deleted (Detail carries the path).
			// A bulk power-on can't recreate dirs interactively, so it surfaces
			// the failure; the human recreates via `agent resume --recreate-dir`
			// or the dashboard wake confirm. ("skipped:no_conv_id" can't reach
			// here: offlineConvIDs already drops empty ids.)
			out.Outcome = powerOnFailed
			out.Detail = res.Detail
			if out.Detail == "" {
				out.Detail = "resume failed (" + res.Action + ")"
			}
		}
		outcomes[i] = out
	})
	return outcomes
}

// escalateShutdown runs the soft→grace→hard escalation for one agent:
//
//  1. Inject /exit (stopOneConv force=false) — the soft stop.
//  2. Poll the agent's tmux liveness for up to `grace`. An agent that
//     honours /exit within the window exits gracefully and is never
//     force-killed.
//  3. Still alive when the window closes (or the /exit injection
//     itself failed) → force-kill the tmux session (stopOneConv
//     force=true).
//
// It reuses stopOneConv unchanged, so it touches nothing but the tmux
// session — no DB row, no .jsonl. Idempotent: an already-offline conv
// comes back as already_offline.
func escalateShutdown(convID string, grace time.Duration) powerAgentOutcome {
	launchLock := resumeLaunchLock(convID)
	launchLock.Lock()
	defer launchLock.Unlock()
	return escalateShutdownUnderLaunchLock(convID, grace)
}

// escalateShutdownUnderLaunchLock performs the full soft→hard sequence while
// its caller holds the conversation launch lock.
//
// The sequence itself is NOT reimplemented here. This used to be a second,
// slightly different escalation ladder living next to the one in
// soft_exit_escalation.go: it went soft exit → grace → `tmux kill-session` and
// stopped there, reporting force_killed on a successful tmux call without ever
// checking that the harness process had actually died — and never reaching the
// SIGTERM/SIGKILL rungs that exist precisely for a pane tmux cannot close. The
// power buttons now run the SAME ladder every other stop runs, with the
// per-request grace as its deadline, so there is one definition of "stopped".
func escalateShutdownUnderLaunchLock(convID string, grace time.Duration) powerAgentOutcome {
	out := powerAgentOutcome{AgentID: peerAgentID(convID), ConvID: convID, Title: agentwire.FreshTitle(convID)}

	stopped, outcome := stopOneConvUnderLaunchLock(
		convID, false, db.AgentExitActionStop, "", stopWaitForExit(grace),
	)
	if stopped.Action == "skipped:already_offline" {
		// Raced — the agent exited between collection and now.
		out.Outcome = shutdownOffline
		return out
	}

	// softExitUnattempted means the soft path never reached the pane — target
	// capture failed, the launch intent went stale, or a busy OpenCode TUI
	// refused control input — so no exit command was delivered and no rung of
	// the ladder ran. The pre-ladder code force-killed here, and it must keep
	// doing so: a Shutdown button that leaves the agent running because its TUI
	// was busy is the bug, and reporting that as a graceful exit is worse.
	forced := false
	if outcome == softExitUnattempted {
		out.Detail = "soft exit unavailable (" + stopped.Detail + "); escalated to force-kill"
		forced = true
		stopped, outcome = stopOneConvUnderLaunchLock(
			convID, true, db.AgentExitActionForceStop, "", stopWaitForExit(0),
		)
		if stopped.Action == "skipped:already_offline" {
			// It went away between the two attempts — the kill was a no-op.
			out.Outcome = shutdownExited
			return out
		}
	} else if stopped.Action == "error" {
		// The exit command itself failed to land (a send-keys error), but the
		// ladder DID run for it, so the outcome below is what decides — this
		// note only records why it got there.
		out.Detail = "soft exit failed (" + stopped.Detail + ")"
	}

	switch {
	case outcome == softExitUnattempted:
		// Even the force attempt could not act on the pane.
		out.Outcome = shutdownFailed
		out.Detail = joinPowerDetail(out.Detail, "could not act on the pane: "+stopped.Detail)
	case outcome == softExitStuck:
		out.Outcome = shutdownFailed
		out.Detail = joinPowerDetail(out.Detail, "pane process still alive after kill escalation")
	case outcome == softExitEscalated || forced:
		out.Outcome = shutdownKilled
	default:
		out.Outcome = shutdownExited
	}
	return out
}

// joinPowerDetail appends a clause to a power outcome's detail, keeping the
// existing "why we got here" prefix in front of it.
func joinPowerDetail(existing, add string) string {
	if existing == "" {
		return add
	}
	return existing + "; " + add
}

// powerOnOnlineGrace is how long a resumed agent has to actually appear as a
// live tmux session before the resume is reported as failed.
//
// A resume spawns `tclaude session new -r <conv>` DETACHED, so the spawn call
// returning means the child was launched, not that the agent came up. Anything
// after that — a harness that exits on startup, a sandbox that refuses, a cwd
// that vanished between the check and the launch — used to be invisible: the
// response said "resumed" and the agent simply was not there. The operator's
// report was exactly that ("one failed to resume without any indication").
//
// The budget matches reincarnateSpawnTimeout, which the repo already uses for
// exactly this event ("a resumed pane's FRESH session row comes online"). A
// shorter window would report healthy agents as failed whenever a cold sandbox
// or harness start runs long — a wrong failure is worse than the silent success
// this replaces.
//
// A package var so flow tests can shrink it.
var powerOnOnlineGrace = reincarnateSpawnTimeout

// confirmConvOnline is the online-verification seam. Production always points
// at waitForConvOnline; the unit test that measures resume CONCURRENCY drives
// runPowerOnWithResume with a fake resume that never launches a real session,
// and would otherwise sit through the full spawn budget per target and see
// every one of them reported failed.
var confirmConvOnline = waitForConvOnline

// onlinePollInterval is how often waitForConvOnline re-checks tmux liveness.
const onlinePollInterval = 250 * time.Millisecond

// waitForConvOnline is the mirror of waitForConvOffline: it polls until convID
// HAS a live tmux session, or the grace closes. Returns true if the agent came
// up within the window.
func waitForConvOnline(convID string, grace time.Duration) bool {
	deadline := time.Now().Add(grace)
	for {
		if pickAliveSession(convID) != nil {
			return true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		// Slower than the shutdown poll on purpose: each pass is a DB query
		// plus tmux liveness probes per candidate row, and a startup is not
		// something we can hurry by asking more often. Matches the cadence
		// armRemoteControlAfterResume uses for the same wait.
		sleep := onlinePollInterval
		if sleep > remaining {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}

// waitForConvOffline polls convID's tmux liveness until it goes
// offline or the grace window closes. Returns true if the agent
// exited within the window. A grace of 0 means "check once, don't
// wait".
func waitForConvOffline(convID string, grace time.Duration) bool {
	deadline := time.Now().Add(grace)
	for {
		if pickAliveSession(convID) == nil {
			return true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		sleep := shutdownPollInterval
		if sleep > remaining {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}

// groupMemberConvIDs lists g's members' conversations.
func groupMemberConvIDs(w http.ResponseWriter, g *db.AgentGroup) ([]string, bool) {
	members, err := db.ListAgentGroupMembers(g.ID)
	if err != nil {
		http.Error(w, "list members: "+err.Error(), http.StatusInternalServerError)
		return nil, false
	}
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ConvID)
	}
	return ids, true
}
