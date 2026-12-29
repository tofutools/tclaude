package agentd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Enrollment lifecycle endpoints — the explicit promote / retire /
// reinstate verbs that move a conversation across the agent boundary.
//
//	POST /v1/agent/{selector}/promote    plain conversation → agent
//	POST /v1/agent/{selector}/retire     agent → plain conversation
//	POST /v1/agent/{selector}/reinstate  retired agent → active agent
//
// All three route through handleAgentByConv's dispatcher and are gated
// by requireCrossAgentPermission, so a human (CLI or dashboard) always
// passes, an agent needs the slug, and a group owner may act on its
// own members. The dashboard's per-row buttons reach the same handlers
// via dashboardEnrollmentVerb with a synthetic human peer.

// retireConvOutcome reports what one retire pass actually changed, so
// the CLI / dashboard can show the human a precise summary.
type retireConvOutcome struct {
	GroupsLeft   []string `json:"groups_left"`
	PermsRevoked int64    `json:"perms_revoked"`
	SudoRevoked  int64    `json:"sudo_revoked"`
	CronDisabled int64    `json:"cron_disabled"`
	// StandingOrdersDisabled is reported separately from CronDisabled: a
	// paused rhythm stops nudging, a paused standing order stops injecting
	// high-authority text into other agents' context.
	StandingOrdersDisabled int64 `json:"standing_orders_disabled"`
	Retired                bool  `json:"retired"`
	// Dependents is what the retire did to what refers to the agent: removed,
	// cancelled, cleared, or kept (agent_dependents.go). Nil on the internal
	// retirements that hand the identity on (a federation move, a Steward
	// handover, an export clone).
	Dependents *agentCascade `json:"dependents,omitempty"`
}

// retireAgentConv demotes convID from an agent to a plain
// conversation: it unjoins every group (owner rows included), revokes
// every permission and sudo grant in one transaction, then flips the
// enrollment bit. The conversation data — the .jsonl, the conv_index row,
// the worktree — is left completely untouched; generated agent-owned cache
// directories are the exception and are removed after a successful transition.
// A cache cleanup failure is reported separately and does not undo or block the
// security-sensitive demotion. Safe on a conv that is already retired or was
// never an agent: the group/grant revokes are no-ops and Retired comes back
// false. Shared by the /v1 retire verb and the bulk cleanup endpoint.
//
// The second return value is the IDs of groups whose owner roster this
// retire touched — the bulk cleanup uses them for its ownerless-group
// warning; the /v1 handler ignores them.
func retireAgentConv(convID, by, reason string) (retireConvOutcome, []int64, error) {
	return retireAgentConvWithPrecondition(convID, by, reason, false)
}

// retireAgentConvCascading is the operator-facing retirement: the demotion,
// with what refers to the agent removed or repaired in the same step unless
// keep is set (agent_dependents.go). guard is retireAgentConvGuarded's.
func retireAgentConvCascading(convID, by, reason string, requireOffline bool, guard func() error, keep bool) (retireConvOutcome, []int64, error) {
	return retireAgentConvCascadingAs(convID, by, reason, requireOffline, guard, keep, "retired")
}

// retireAgentConvCascadingAs is retireAgentConvCascading with the word the
// cascade's notes use for what happened to the agent ("retired", "deleted").
func retireAgentConvCascadingAs(convID, by, reason string, requireOffline bool, guard func() error, keep bool, verb string) (retireConvOutcome, []int64, error) {
	agentID, _ := db.AgentIDForConv(convID)
	var matches func(string) bool
	if !keep && agentID != "" {
		matches = agentAssigneeMatcher(agentID)
	}
	var removed []db.AgentDependent
	transition := func(conv, by, reason string) (db.RetireAgentAuthorizationOutcome, error) {
		retired, err := db.RetireAgentAuthorizationWithOptions(conv, by, reason, false,
			db.RetireOptions{Cascade: !keep, OwnedOnly: cascadeCallerIsAgent(by)})
		removed = retired.Removed
		return retired, err
	}
	out, owners, err := retireAgentConvWithTransition(convID, by, reason, requireOffline, guard, false, transition)
	if err != nil {
		return out, owners, err
	}
	cascade := finishAgentCascade(context.Background(), agentID, by, verb, keep, removed, matches)
	out.Dependents = &cascade
	return out, owners, nil
}

var (
	errRetireRequiresOffline = errors.New("agent is online")
	errRetireOnlineUnknown   = errors.New("cannot tell whether the agent is online")
)

// requireConvOffline returns nil only when every session of convID is known to
// have ended: a lookup that failed is no answer, not an offline agent.
func requireConvOffline(convID string) error {
	sessions, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return fmt.Errorf("%w: %v", errRetireOnlineUnknown, err)
	}
	for _, s := range sessions {
		if s.TmuxSession == "" {
			continue
		}
		probe, _ := probeLifecyclePane(s.TmuxSession)
		switch probe.state {
		case paneProbeLive:
			return errRetireRequiresOffline
		case paneProbeDead:
			continue
		}
		if listed, known := lifecycleSessionAlive(s.TmuxSession); !known || listed {
			return fmt.Errorf("%w: tmux did not answer", errRetireOnlineUnknown)
		}
	}
	return nil
}

// retireAgentConvWithPrecondition optionally requires the target to remain
// offline until the demotion commits. The check happens under the same launch
// lock as resume, so a stale UI confirmation cannot retire an agent that was
// resumed after the prompt opened.
func retireAgentConvWithPrecondition(
	convID, by, reason string,
	requireOffline bool,
) (retireConvOutcome, []int64, error) {
	return retireAgentConvGuarded(convID, by, reason, requireOffline, nil)
}

// retireAgentConvGuarded is retireAgentConv with an arbitrary precondition
// evaluated under the launch lock, immediately before the demotion commits.
//
// It exists for a caller whose decision to retire rests on a reading that takes
// real time to obtain — an unattended sweep that consults a tracker, a remote,
// or git before it acts. Re-checking at the caller shrinks nothing: whatever it
// learned is already stale by the time the commit runs. Re-checking HERE bounds
// the staleness to the commit itself. A guard that returns an error aborts the
// retire with that error and changes nothing.
//
// The lock does not extend to the agent's pane, so this is a narrowing, not an
// interlock: no lock in this daemon can stop a human typing into a tmux window.
// What it buys is that a guard reading "still idle" was true microseconds before
// the demotion rather than seconds, and that the abort path is fail-closed.
func retireAgentConvGuarded(
	convID, by, reason string,
	requireOffline bool,
	guard func() error,
) (retireConvOutcome, []int64, error) {
	return retireAgentConvGuardedWithGeneration(convID, by, reason, requireOffline, guard, false)
}
func retireAgentConvGuardedWithGeneration(convID, by, reason string, requireOffline bool, guard func() error, requireCurrent bool) (retireConvOutcome, []int64, error) {
	return retireAgentConvWithTransition(convID, by, reason, requireOffline, guard, requireCurrent, nil)
}
func retireAgentConvWithTransition(convID, by, reason string, requireOffline bool, guard func() error, requireCurrent bool, transition func(string, string, string) (db.RetireAgentAuthorizationOutcome, error)) (retireConvOutcome, []int64, error) {
	// Publish cancellation before waiting for the in-process launch mutex. A
	// recovery worker may already own that mutex while it prepares a resume;
	// its final durable claim check immediately before Spawn then observes this
	// operator intent and aborts rather than launching a soon-to-be-retired actor.
	commitLock := recoveryLaunchCommitLock(convID)
	commitLock.Lock()
	cancelled, cancelErr := db.CancelAgentRecoveryForConv(convID, db.AgentExitActionRetire, time.Now())
	commitLock.Unlock()
	if cancelErr != nil {
		return retireConvOutcome{}, nil, cancelErr
	} else if cancelled {
		if recovery, _ := db.AgentRecoveryForConv(convID); recovery != nil {
			_ = db.RecordAgentRecoveryAudit(*recovery, db.AuditVerbAgentRecoveryCancelled, db.AgentExitActionRetire, time.Now())
		}
	}
	// Lock order is load-bearing: cronAuthorityMu BEFORE the launch lock. The
	// cron scheduler already holds cronAuthorityMu when a Replace-policy fire
	// stops its prior worker (fireCronSpawn → stopOneConvAndWait), which
	// acquires that worker's launch lock — so a retire that took the launch
	// lock first and cronAuthorityMu second would be the AB-BA half of a
	// deadlock whenever both target the same conversation. Every path that
	// needs both must follow the cron scheduler's order.
	cronAuthorityMu.Lock()
	defer cronAuthorityMu.Unlock()
	launchLock := resumeLaunchLock(convID)
	launchLock.Lock()
	defer launchLock.Unlock()
	if requireOffline {
		if err := requireConvOffline(convID); err != nil {
			return retireConvOutcome{}, nil, err
		}
	}
	if guard != nil {
		if err := guard(); err != nil {
			return retireConvOutcome{}, nil, err
		}
	}
	var out retireConvOutcome
	retire := db.RetireAgentAuthorizationByConv
	if requireCurrent {
		retire = db.RetireAgentAuthorizationAtGeneration
	}
	if transition != nil {
		retire = transition
	}
	retired, err := retire(convID, by, reason)
	if err != nil {
		return out, nil, err
	}
	out.GroupsLeft = retired.GroupsLeft
	out.PermsRevoked = retired.PermsRevoked
	out.SudoRevoked = retired.SudoRevoked
	out.CronDisabled = retired.CronDisabled
	out.StandingOrdersDisabled = retired.StandingOrdersDisabled
	out.Retired = retired.Retired
	forgetRetiredSteward(convID)
	closeLivePagesForConv(convID)
	if db.AgentConvAway(convID) {
		return out, retired.OwnerGroupIDs, nil
	}
	notifyAwayAgentTerminal(convID)
	// Still under the same launch lock as resume. Offline retirement can clean
	// immediately; an online generation is deliberately deferred until its exit
	// observer proves the pane is gone.
	cleanupRetiredCodexNativeProfilesUnderLaunchLock(convID)
	return out, retired.OwnerGroupIDs, nil
}

// isDanglingAgentEntry reports whether convID names a known agent
// enrollment (active or retired) that agentwire.ResolveSelector can no
// longer resolve — its conversation data is gone (no conv_index row,
// no group membership, no succession chain), yet the enrollment table
// still lists it as an agent. This is the "dangling agent" case: the
// dashboard roster surfaces the row (it walks db.ListActiveAgents),
// but retire — which resolves the selector first — used to dead-end on
// "no conversation matches" and the entry got stuck.
//
// Caller contract: only consult this AFTER ResolveSelector has already
// failed — a resolvable conv is never dangling. A "none" enrollment
// (nothing references convID as an agent) returns false, so callers
// never offer to "clean up" an arbitrary unknown conv-id.
func isDanglingAgentEntry(convID string) bool {
	state, err := db.AgentState(convID)
	if err != nil {
		return false
	}
	return state == db.AgentStateActive || state == db.AgentStateRetired
}

// writeDanglingAgentResponse signals a dangling agent entry to the
// caller: HTTP 409 with {dangling:true, conv_id, error}. The dashboard
// turns this into a "remove the dangling entry?" confirm that purges the
// orphan rows via the DELETE endpoint; the CLI prints guidance pointing
// at `tclaude agent delete`. Distinct from the generic 404 resolve
// error so callers can offer best-effort cleanup instead of dead-ending.
func writeDanglingAgentResponse(w http.ResponseWriter, convID string) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"dangling": true,
		"conv_id":  convID,
		"error": "no conversation data found for " + short8(convID) +
			" — dangling agent entry (remove it instead of retiring)",
	})
}

// enrollmentActor names who performed an enrollment action for the
// audit columns: "human" for a human caller (callerConv empty), the
// caller's conv-id for an agent.
func enrollmentActor(callerConv string) string {
	if callerConv == "" {
		return "human"
	}
	return callerConv
}

// retireShouldShutdown reports whether a retire request should also
// soft-stop the agent's running tmux session. Shutdown is the default
// across every retire surface — a human retiring an agent almost
// always wants the idle process gone, not left occupying a pane. The
// caller opts OUT with ?shutdown=0 (or =false); an absent or
// unparseable param keeps the default ON, so a forgetful caller fails
// safe to the documented behaviour.
func retireShouldShutdown(r *http.Request) bool {
	v := strings.TrimSpace(r.URL.Query().Get("shutdown"))
	if v == "" {
		return true
	}
	on, err := strconv.ParseBool(v)
	return err != nil || on
}

// retireShouldDeleteWorktree reports whether a retire request should
// also remove the agent's git worktree and delete its local branch.
// Unlike shutdown, this defaults OFF for an absent param: a caller that
// omits it must never nuke a worktree by accident. Both retire surfaces
// that delete worktrees send the flag explicitly — the dashboard modal
// (after probing for a removable worktree) and the `tclaude agent retire`
// CLI (delete is its default; --no-delete-worktree sends =0). The OFF
// default is the failsafe for any other / future caller.
// ?delete_worktree=1 (or =true) opts in.
func retireShouldDeleteWorktree(r *http.Request) bool {
	v := strings.TrimSpace(r.URL.Query().Get("delete_worktree"))
	on, err := strconv.ParseBool(v)
	return err == nil && on
}

// handleAgentRetire serves POST /v1/agent/{selector}/retire.
//
// Unless ?shutdown=0 is passed, a successful retire also soft-exits
// the agent's running tmux session (stopOneConv with force=false —
// injects /exit, never a kill). Retire semantics are unchanged: the
// conversation stays on disk and is reinstatable; shutdown only ends
// the live process. A retired agent whose session is already dead is
// a no-op (stopOneConv reports skipped:already_offline).
func handleAgentRetire(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	caller, ok := requireCrossAgentPermission(w, r, PermAgentRetire, convID)
	if !ok {
		return
	}
	// Gate on the LIVE generation, not just "active": retiring acts on the
	// actor, so accepting a superseded predecessor handle would demote the live
	// agent. Every normal caller already resolves to the current generation
	// (agentwire.ResolveSelector redirects a predecessor to the chain head); this is
	// the explicit guard for that invariant.
	live, err := db.IsLiveAgentConv(convID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if !live && !db.AgentConvAway(convID) {
		state, _ := db.AgentState(convID)
		writeError(w, http.StatusConflict, "conflict",
			fmt.Sprintf("conv %s is not a live agent at this generation (state: %s) — nothing to retire", short8(convID), state))
		return
	}
	shutdown := retireShouldShutdown(r)
	deleteWorktree := retireShouldDeleteWorktree(r)
	query := r.URL.Query()

	// The precondition pair is the caller's frozen probe result: the worktree
	// path and the branch checked out there. Both halves travel together —
	// retire force-deletes the branch as well as the worktree, and an agent can
	// `git switch` in place without ever leaving the confirmed path, so a
	// path-only precondition would leave that branch unguarded. Presence, not
	// emptiness, binds the branch: a detached HEAD legitimately freezes "".
	_, hasExpectedWorktree := query["expected_worktree"]
	_, hasExpectedBranch := query["expected_branch"]
	if (hasExpectedWorktree || hasExpectedBranch) && !deleteWorktree {
		writeError(w, http.StatusBadRequest, "request",
			"expected_worktree/expected_branch require delete_worktree=1")
		return
	}
	if hasExpectedWorktree != hasExpectedBranch {
		writeError(w, http.StatusBadRequest, "request",
			"expected_worktree and expected_branch must be sent together")
		return
	}
	var expectedWorktreePath, expectedBranch string
	if hasExpectedWorktree {
		expectedWorktreePath = query.Get("expected_worktree")
		if expectedWorktreePath == "" {
			writeError(w, http.StatusBadRequest, "request",
				"expected_worktree must not be empty")
			return
		}
		expectedBranch = query.Get("expected_branch")
	}

	// The ids of the other worktrees that the operator ticked; see otherAgentWorktrees.
	otherIDs := query["other_worktree"]
	if len(otherIDs) > 0 && caller != "" {
		writeError(w, http.StatusForbidden, "operator_only", "only the operator can have a worktree removed that wasn't created for the agent")
		return
	}

	// Resolve before demotion as well as before shutdown. Historical retired
	// session rows are not worktree claimants, so the safety view must be taken
	// while this target and every sibling still have their pre-retire state.
	var wt agentWorktreeView
	if deleteWorktree {
		wt = resolveRetireWorktree(convID)
		wt.AskedBy = caller
		// A Preact opt-in freezes the exact removable identity returned by its
		// earlier probe — the same path and branch the confirmation row showed.
		// Re-check it here, before the demotion and every later destructive
		// phase, so neither a moved agent nor an in-place branch switch can
		// redirect deletion onto anything the operator never reviewed. Older
		// callers that omit the pair retain the established delete_worktree
		// contract.
		if hasExpectedWorktree &&
			(wt.Path != expectedWorktreePath || wt.Branch != expectedBranch ||
				!wt.Removable()) {
			writeError(w, http.StatusConflict, "conflict",
				"worktree or branch changed since confirmation; reopen retire to re-probe and retry")
			return
		}
	}

	// Without a shutdown a running agent keeps its worktree, so there's nothing to ask.
	if shutdown || pickAliveSession(convID) == nil {
		var changed bool
		var ask *unsavedError
		if wt, changed, ask = wt.askedUnsaved(convID, query); changed {
			writeError(w, http.StatusConflict, "conflict", otherWorktreeChanged)
			return
		} else if ask != nil {
			writeUnsaved(w, ask)
			return
		}
	}
	if len(otherIDs) > 0 {
		others, ok := chosenOthers(convID, retireExcluding(convID), captureAgentWorktreeClaims(), otherIDs)
		if !ok {
			writeError(w, http.StatusConflict, "conflict", otherWorktreeChanged)
			return
		}
		wt.Others, wt.NotMade = others, ""
		if !deleteWorktree {
			wt.Kind, deleteWorktree = "none", true
		}
	}

	reason := strings.TrimSpace(query.Get("reason"))
	outcome, _, err := retireAgentConvCascading(
		convID,
		enrollmentActor(caller),
		reason,
		query.Get("require_offline") == "1",
		nil,
		agentDependentsKeep(r),
	)
	if err != nil {
		if errors.Is(err, errRetireRequiresOffline) {
			writeError(w, http.StatusConflict, "conflict",
				"agent is online; take it offline before retiring")
			return
		}
		if errors.Is(err, errRetireOnlineUnknown) {
			writeError(w, http.StatusServiceUnavailable, "unavailable",
				err.Error()+"; it was not retired, try again")
			return
		}
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	resp := map[string]any{
		"conv_id": convID,
		"outcome": outcome,
	}

	// Everything after the demotion is the shared teardown (finishRetiredConv):
	// stop the pane soft-first and wait for the process to really be gone, then
	// remove the agent-owned directories, then apply the worktree plan resolved
	// above. Soft only — a retired agent's pane should close gracefully; the
	// escalation ladder inside the stop is what handles one that will not.
	td := finishRetiredConv(convID, shutdown, deleteWorktree, wt, auditRequestEventID(r))
	if shutdown {
		resp["shutdown"] = td.Stop
	}
	if td.Worktree != nil {
		resp["worktree"] = *td.Worktree
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleAgentPromote serves POST /v1/agent/{selector}/promote — turns a
// plain conversation into an agent. Also reinstates a retired conv
// (PromoteAgent always lands the conv active), so the dashboard's
// "promote" button works regardless of prior state.
func handleAgentPromote(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	if _, ok := requireCrossAgentPermission(w, r, PermAgentPromote, convID); !ok {
		return
	}
	launchLock := resumeLaunchLock(convID)
	launchLock.Lock()
	prior, err := db.PromoteAgent(convID, "promote")
	launchLock.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	out := map[string]any{
		"conv_id":     convID,
		"prior_state": prior,
		"state":       db.AgentStateActive,
	}
	if prior == db.AgentStateRetired {
		addStandingDenies(out, convID)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleAgentReinstate serves POST /v1/agent/{selector}/reinstate —
// returns a retired agent to active status. Distinct from promote in
// that it only acts on a conv that is actually retired; a 409 makes a
// mistargeted reinstate obvious rather than silently succeeding.
func handleAgentReinstate(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	if _, ok := requireCrossAgentPermission(w, r, PermAgentPromote, convID); !ok {
		return
	}
	did, err := reinstateAgentUnderLaunchLock(convID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if !did {
		state, _ := db.AgentState(convID)
		writeError(w, http.StatusConflict, "conflict",
			fmt.Sprintf("conv %s is not retired (state: %s) — nothing to reinstate", short8(convID), state))
		return
	}
	out := map[string]any{
		"conv_id": convID,
		"state":   db.AgentStateActive,
	}
	addStandingDenies(out, convID)
	writeJSON(w, http.StatusOK, out)
}

// addStandingDenies names in the answer to a reinstate what the agent is denied:
// its denies stood through the retirement.
func addStandingDenies(out map[string]any, convID string) {
	if denied := standingDenies(convID); len(denied) > 0 {
		out["denied"] = denied
	}
}

func standingDenies(convID string) []string {
	rows, err := agentPermissionOverrides(convID)
	if err != nil {
		slog.Warn("reinstate: the agent's denies cannot be read", "conv", convID, "error", err)
		return nil
	}
	var denied []string
	for slug, row := range rows {
		if row.Effect == db.PermEffectDeny {
			denied = append(denied, slug)
		}
	}
	slices.Sort(denied)
	return denied
}

func reinstateAgentUnderLaunchLock(convID string) (bool, error) {
	launchLock := resumeLaunchLock(convID)
	launchLock.Lock()
	defer launchLock.Unlock()
	return db.ReinstateAgent(convID)
}

// dashboardEnrollmentVerb backs the Agents-tab per-row promote / retire
// / reinstate buttons (POST /api/agents/{conv}/{verb}). It resolves the
// selector and delegates to the matching /v1 handler with a synthetic
// human peer — the dashboard cookie + Origin pin is the consent layer,
// so no permission slug is required.
func dashboardEnrollmentVerb(w http.ResponseWriter, r *http.Request, selector, verb string) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	res, _, err := agentwire.ResolveSelector(selector)
	if err != nil {
		// A retire whose target can't be resolved but looks like a raw
		// conv-id may be a DANGLING agent entry — an enrollment whose
		// conversation data is gone, so the resolver legitimately can't
		// find it. Rather than a dead-end 404 that leaves the entry
		// stuck on the roster, signal the dashboard so it can offer to
		// purge the orphan via DELETE (whose union cleanup is a no-op on
		// the missing conv but drops the leftover enrollment/group/perm
		// rows). promote/reinstate intentionally stay a 404 — there is
		// nothing to promote when the conversation is gone.
		if verb == "retire" && clcommon.IsValidUUID(selector) && isDanglingAgentEntry(selector) {
			writeDanglingAgentResponse(w, selector)
			return
		}
		http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
		return
	}
	hr := asDashboardHumanPeer(r)
	switch verb {
	case "promote":
		handleAgentPromote(w, hr, res.ConvID)
	case "retire":
		handleAgentRetire(w, hr, res.ConvID)
	case "reinstate":
		handleAgentReinstate(w, hr, res.ConvID)
	default:
		http.Error(w, "unknown enrollment verb "+verb, http.StatusNotFound)
	}
}
