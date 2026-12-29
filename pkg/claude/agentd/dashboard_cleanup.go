package agentd

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/conv"
)

// Bulk-cleanup endpoints for the dashboard's "🧹 cleanup" affordances.
// Two sub-paths, both POST:
//
//	/api/cleanup/group   — remove confirmed-offline members from ONE
//	                       group (the per-group cleanup button).
//	/api/cleanup/agents  — operate on a human-picked set of
//	                       conversations across the whole system —
//	                       active agents, retired agents and plain
//	                       (never-enrolled) conversations alike. One of
//	                       four tiers per request: unjoin, retire,
//	                       delete or reinstate (see dashboardCleanupAgents).
//	                       Powers the Agents-tab cleanup button and the
//	                       Groups-tab "clean up all groups" one.
//
// Cleanup is human-only by construction: these routes live on the
// loopback dashboard server and are gated by the dashboard cookie +
// Origin pin, exactly like every other /api mutation. Agents talk to
// /v1 and have no path here.
//
// Safety model. The browser sends an explicit, human-edited list of
// conv-ids — the daemon never trusts the "offline" label the snapshot
// rendered. Every conv-id is re-checked against live tmux
// (isConvOnline) at execute time; a conv that turns out still-alive is
// skipped, not touched — unless the request opts in with
// include_online, which lets the tier act on running sessions (delete
// force-stops them first). The non-destructive reinstate tier ignores
// liveness entirely. A few races remain unavoidable (an agent could
// spawn a pane in the window between the check and the DB write); the
// session reaper resolves those on its next sweep. The endpoints are
// idempotent — re-running a cleanup over already-cleaned conv-ids just
// reports them as skipped.

// cleanupOutcome is the per-conv-id result of one cleanup pass. The
// dashboard renders these back into the modal so the human sees
// exactly what happened, including every skip and its reason.
type cleanupOutcome struct {
	// AgentID is the cleaned-up actor's stable key — the canonical ID the
	// dashboard/CLI leads with; ConvID is the live generation behind it
	// (kept as the snapshot/hover). "" when the conv is not a known agent
	// (e.g. a plain conversation being deleted).
	AgentID string   `json:"agent_id,omitempty"`
	ConvID  string   `json:"conv_id"`
	Title   string   `json:"title,omitempty"`
	Result  string   `json:"result"`           // removed | retired | deleted | reinstated | skipped | failed
	Detail  string   `json:"detail,omitempty"` // human-readable reason
	Groups  []string `json:"groups,omitempty"` // groups touched (agents mode)
	// Dependents is what a retire or delete did to what refers to the agent
	// (agent_dependents.go).
	Dependents *agentCascade `json:"dependents,omitempty"`
}

// cleanupResponse is the wire shape returned by both cleanup
// sub-paths. Outcomes is always non-nil so the dashboard can .map()
// over it unconditionally.
type cleanupResponse struct {
	Mode       string           `json:"mode"`
	Outcomes   []cleanupOutcome `json:"outcomes"`
	Removed    int              `json:"removed"`
	Retired    int              `json:"retired"`
	Deleted    int              `json:"deleted"`
	Reinstated int              `json:"reinstated"`
	Skipped    int              `json:"skipped"`
	Failed     int              `json:"failed"`
	// RhythmsDisabled is the number of enabled group-target cron jobs
	// auto-disabled because this cleanup retired the last live agents from
	// their groups. Mirrors the per-group retire lifecycle invariant.
	RhythmsDisabled int      `json:"rhythms_disabled,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

// handleDashboardCleanup dispatches the /api/cleanup/{group,agents,unsaved}
// sub-paths. Registered from registerDashboardEditRoutes.
func handleDashboardCleanup(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	switch strings.TrimPrefix(r.URL.Path, "/api/cleanup/") {
	case "group":
		dashboardCleanupGroup(w, r)
	case "agents":
		dashboardCleanupAgents(w, r)
	case "unsaved":
		dashboardUnsavedWorktrees(w, r)
	default:
		http.Error(w, "expected POST /api/cleanup/group, /api/cleanup/agents or /api/cleanup/unsaved", http.StatusNotFound)
	}
}

// dashboardCleanupGroup removes the listed confirmed-offline members
// from a single group. Body:
//
//	{
//	  "group":          "<group name>",
//	  "members":        ["<conv-id>", ...],   // the human-edited list
//	  "include_owners": false                 // strip owner rows too?
//	}
//
// An offline member that is also a group owner is skipped unless
// include_owners is set — matching the modal's default, where owner
// rows stay unchecked until the human opts in. When include_owners is
// set, the owner row is dropped alongside the membership row.
func dashboardCleanupGroup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Group         string   `json:"group"`
		Members       []string `json:"members"`
		IncludeOwners bool     `json:"include_owners"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	body.Group = strings.TrimSpace(body.Group)
	if body.Group == "" {
		http.Error(w, "missing group", http.StatusBadRequest)
		return
	}
	g, err := db.GetAgentGroupByName(body.Group)
	if err != nil {
		http.Error(w, "group lookup: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if g == nil {
		http.Error(w, "no such group "+body.Group, http.StatusNotFound)
		return
	}
	setAuditGroup(r, g.Name)
	setAuditDetail(r, fmt.Sprintf("remove %d members", len(body.Members)))

	// Snapshot the owner roster once so each conv-id is an O(1) lookup
	// and the ownerless-group warning can compare before/after.
	owners, err := db.ListAgentGroupOwners(g.ID)
	if err != nil {
		http.Error(w, "owner lookup: "+err.Error(), http.StatusInternalServerError)
		return
	}
	ownerSet := make(map[string]bool, len(owners))
	for _, o := range owners {
		ownerSet[o.ConvID] = true
	}
	ownerCountBefore := len(owners)

	resp := cleanupResponse{Mode: "group", Outcomes: []cleanupOutcome{}}
	ownersRemoved := 0

	// One outcome slot per requested member, filled concurrently. The dominant
	// per-member cost here is isConvOnline — a tmux probe, i.e. a subprocess —
	// so the old sequential walk made "clean up this group" scale linearly in
	// process spawns for work that is entirely independent per member. ownerSet
	// is read-only from here on and each worker writes only its own slot, so the
	// counters and the ownerless warning are still folded by one goroutine
	// afterwards, in input order.
	type groupCleanupResult struct {
		outcome      cleanupOutcome
		keep         bool
		removedOwner bool
	}
	slots := make([]groupCleanupResult, len(body.Members))
	forEachAgentConcurrently(body.Members, batchAgentOpConcurrency, func(idx int, raw string) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		convID, ok := resolveCleanupConv(raw)
		out := cleanupOutcome{AgentID: peerAgentID(convID), ConvID: convID, Title: cleanupTitle(convID)}
		removedOwner := false
		switch {
		case !ok:
			out.Result, out.Detail = "skipped", "could not resolve conv-id"
		case isConvOnline(convID):
			// The tmux double-check: snapshot said offline, reality
			// says otherwise — leave it alone.
			out.Result, out.Detail = "skipped", "still online — tmux session is alive"
		default:
			isOwner := ownerSet[convID]
			member, ferr := db.FindMemberInGroup(g.ID, convID)
			switch {
			case ferr != nil:
				out.Result, out.Detail = "failed", "membership lookup: "+ferr.Error()
			case member == nil && !isOwner:
				out.Result, out.Detail = "skipped", "not in group "+g.Name
			case isOwner && !body.IncludeOwners:
				out.Result, out.Detail = "skipped", "group owner — enable \"include offline owners\" to remove"
			default:
				if rerr := removeConvFromGroup(g.ID, convID, isOwner, member != nil); rerr != nil {
					out.Result, out.Detail = "failed", rerr.Error()
				} else {
					out.Result = "removed"
					if isOwner {
						removedOwner = true
						out.Detail = "owner status also removed"
					}
				}
			}
		}
		slots[idx] = groupCleanupResult{outcome: out, keep: true, removedOwner: removedOwner}
	})

	for _, slot := range slots {
		if !slot.keep {
			continue
		}
		resp.Outcomes = append(resp.Outcomes, slot.outcome)
		switch slot.outcome.Result {
		case "skipped":
			resp.Skipped++
		case "failed":
			resp.Failed++
		case "removed":
			resp.Removed++
		}
		if slot.removedOwner {
			ownersRemoved++
		}
	}

	if ownerCountBefore > 0 && ownersRemoved >= ownerCountBefore {
		resp.Warnings = append(resp.Warnings,
			fmt.Sprintf("group %q now has no owners — grant one so the manager pattern still works", g.Name))
	}
	writeJSON(w, http.StatusOK, resp)
}

// dashboardCleanupAgents operates on a human-picked set of
// conversations across the whole system — active agents, retired
// agents and plain (never-enrolled) conversations alike. Body:
//
//	{
//	  "agents":           ["<conv-id>", ...], // the human-edited list
//	  "mode":             "unjoin",           // unjoin | retire | delete | reinstate
//	  "include_owners":   false,              // (unjoin) strip owner rows?
//	  "include_online":   false,              // act on still-running sessions too?
//	  "delete_worktrees": false,              // (delete/retire) also remove git worktrees?
//	  "shutdown":         true                // (retire) also soft-stop the session?
//	}
//
// Four tiers:
//
//   - unjoin — the agent is removed from every group it belongs to;
//     it stays an agent (its enrollment is untouched) and its
//     conversation history stays on disk.
//   - retire — the agent is demoted to a plain conversation:
//     retireAgentConv unjoins all groups, revokes every permission and
//     sudo grant, and flips the enrollment bit. The .jsonl is left
//     intact and the agent can be reinstated. The non-destructive
//     soft-delete. Unless shutdown is false, a retired agent whose
//     tmux session is still alive is also soft-exited (force=false).
//   - delete — a full purge via conv.DeleteAgentAllGenerations (the
//     per-agent delete button's path), which unlinks the .jsonl and cascades
//     every group/owner/perm row, and for an agent's head generation sweeps
//     its predecessor generations too (JOH-26 PR3d). Irreversible. Works on
//     any conversation, agent or not.
//   - reinstate — the inverse of retire: db.ReinstateAgent clears the
//     retired flag on a retired enrollment, returning it to the active
//     roster. Groups and grants are NOT restored (retire stripped
//     them). A no-op skip for anything that isn't a retired agent.
//
// A target whose tier doesn't apply to it is reported skipped, never
// failed — so a mixed-category selection degrades gracefully:
// retire/unjoin skip non-agents, reinstate skips non-retired convs.
//
// include_online lets a tier act on a conv whose tmux session is still
// alive instead of skipping it; delete force-stops the session first.
// reinstate ignores liveness regardless. The legacy boolean `delete`
// is still honoured when `mode` is absent (delete=true → "delete",
// else → "unjoin") so an older dashboard build keeps working.
// delete_worktrees also removes each acted-on agent's git worktree —
// skipping the repo's main worktree and any worktree a surviving agent
// still works in. In delete mode the removal is inline (the target is
// force-stopped first); in retire mode it reuses the single-agent
// retire machinery (scheduleRetireWorktreeCleanup), which defers the
// removal until a soft-exited pane dies and keeps the worktree when
// shutdown was declined. shutdown (retire mode only) is a *bool
// defaulting to true: an omitted field keeps the shutdown-ON default,
// so an older dashboard build that never sends it still soft-stops
// retired agents' sessions.
func dashboardCleanupAgents(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Agents          []string `json:"agents"`
		Mode            string   `json:"mode"`
		Delete          bool     `json:"delete"` // legacy — superseded by Mode
		IncludeOwners   bool     `json:"include_owners"`
		IncludeOnline   bool     `json:"include_online"`
		DeleteWorktrees bool     `json:"delete_worktrees"`
		// DiscardChanges are the agents whose worktrees may go with the unsaved
		// changes that were shown. Any other with changes stays.
		DiscardChanges []string `json:"discard_changes"`
		Shutdown       *bool    `json:"shutdown"` // (retire) nil → default ON
		// KeepDependents keeps what refers to each agent instead of removing
		// or repairing it (retire and delete); false, the default, cascades.
		KeepDependents bool `json:"keep_dependents"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Resolve the tier: explicit mode wins; fall back to the legacy
	// boolean for older dashboard builds.
	mode := strings.TrimSpace(body.Mode)
	if mode == "" {
		if body.Delete {
			mode = "delete"
		} else {
			mode = "unjoin"
		}
	}
	switch mode {
	case "unjoin", "retire", "delete", "reinstate":
	default:
		http.Error(w, "invalid mode "+mode+" (expected unjoin, retire, delete or reinstate)", http.StatusBadRequest)
		return
	}
	setAuditDetail(r, fmt.Sprintf("%s %d agents", mode, len(body.Agents)))

	// Pre-pass: resolve every target and decide which will actually be
	// deleted. The worktree "shared with a survivor" check needs the
	// exact set going away — an online target that gets skipped still
	// exists, so its worktree must still count as in-use.
	type cleanupTarget struct {
		convID string
		ok     bool
		online bool
	}
	targets := make([]cleanupTarget, 0, len(body.Agents))
	willDelete := map[string]bool{}
	for _, raw := range body.Agents {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		convID, ok := resolveCleanupConv(raw)
		online := ok && isConvOnline(convID)
		targets = append(targets, cleanupTarget{convID: convID, ok: ok, online: online})
		// An online target is deleted only when include_online lifts the
		// skip — otherwise it survives, so its worktree still counts as
		// in-use for the survivor check.
		if mode == "delete" && ok && (!online || body.IncludeOnline) {
			willDelete[convID] = true
		}
	}
	// Capture claimant state once for either destructive worktree path. The
	// snapshot is reused across the whole batch and fails closed if discovery
	// was incomplete.
	var claimSnapshot agentWorktreeClaimSnapshot
	if body.DeleteWorktrees && (mode == "delete" || mode == "retire") {
		claimSnapshot = captureAgentWorktreeClaims()
	}
	// Snapshot retire worktree decisions before demoting or stopping any
	// target. Otherwise a multi-agent pass can become scheduling/order
	// dependent: an earlier co-sharer may be retired and offline by the time a
	// later target asks whether their shared worktree is still claimed.
	retireWorktrees := map[string]agentWorktreeView{}
	if mode == "retire" && body.DeleteWorktrees {
		for _, tg := range targets {
			if tg.ok {
				wt := claimSnapshot.resolve(tg.convID, map[string]bool{tg.convID: true})
				wt.OfMany = true
				retireWorktrees[tg.convID] = wt
			}
		}
	}
	discard := resolvedConvs(body.DiscardChanges)
	mayDiscard := func(convID string) bool { return discard[convID] }
	if len(retireWorktrees) > 0 {
		lookForUnsaved(retireWorktrees, slices.Collect(maps.Keys(retireWorktrees)), mayDiscard)
	}

	// retireShutdown (retire tier only): whether a successfully-retired
	// agent's still-live session should also be soft-stopped. nil → ON,
	// the documented default — an older dashboard build omits the field.
	retireShutdown := body.Shutdown == nil || *body.Shutdown

	resp := cleanupResponse{Mode: "agents", Outcomes: []cleanupOutcome{}}
	// Group IDs whose owner roster this pass may have emptied — swept
	// once at the end for the ownerless-group warning.
	ownerless := map[int64]bool{}
	// Every group touched by a successful retire. A fleet cleanup can retire
	// agents from several groups in one request; defer the liveness check until
	// the whole cohort settles so groups emptied across multiple targets have
	// their template-seeded rhythms disabled exactly once.
	retiredGroups := map[int64]*db.AgentGroup{}

	// Per-target side effects a worker cannot merge itself: the group ids its
	// retire may have orphaned, and the groups it left. Each worker owns its own
	// slot, so the maps above are still built by ONE goroutine after the join.
	type cleanupSideEffects struct {
		outcome     cleanupOutcome
		ownerGroups []int64
		leftGroups  []*db.AgentGroup
	}
	effects := make([]cleanupSideEffects, len(targets))

	// This is the fleet-wide bulk surface — "retire every idle agent", "retire
	// the ungrouped ones", "delete the retired backlog" — and it used to walk
	// its targets one at a time. Per target that is a tmux liveness probe, the
	// demotion writes, a soft stop that now WAITS for the pane to die, directory
	// removal and (on delete) a full conversation purge; sequentially the human
	// watched a spinning dialog retire an agent or two at a time. The work is
	// independent per target — every shared input (the worktree claim snapshot,
	// the willDelete set) was deliberately resolved above, before anything
	// mutates — so it fans out under the same bound as the group retire.
	forEachAgentConcurrently(targets, batchAgentOpConcurrency, func(idx int, tg cleanupTarget) {
		// Resolve the title up-front: the delete path wipes the
		// conv_index row, so a post-delete lookup would come back empty.
		out := cleanupOutcome{AgentID: peerAgentID(tg.convID), ConvID: tg.convID, Title: cleanupTitle(tg.convID)}
		var ownerGroupIDs []int64
		var leftGroups []*db.AgentGroup
		switch {
		case !tg.ok:
			out.Result, out.Detail = "skipped", "could not resolve conv-id"
		case tg.online && !body.IncludeOnline && mode != "reinstate":
			// The tmux double-check: snapshot said offline (or the human
			// ticked it anyway), reality says alive — leave it untouched
			// unless the request opted in. Reinstate is non-destructive,
			// so it never blocks on liveness.
			out.Result, out.Detail = "skipped", "still online — enable \"include online sessions\" to act on it"
		case mode == "reinstate":
			// The inverse of retire: clear the retired flag, returning a
			// demoted agent to the active roster. Groups and grants stay
			// gone — retire stripped them; its denies stand.
			did, rerr := reinstateAgentUnderLaunchLock(tg.convID)
			switch {
			case rerr != nil:
				out.Result, out.Detail = "failed", "reinstate: "+rerr.Error()
			case !did:
				out.Result, out.Detail = "skipped", "not a retired agent — nothing to reinstate"
			default:
				out.Result = "reinstated"
				out.Detail = "returned to the active roster — groups and granted permissions were not restored"
				if denied := standingDenies(tg.convID); len(denied) > 0 {
					out.Detail += "; still denied: " + strings.Join(denied, ", ")
				}
			}
		case mode == "retire":
			// Soft-delete: demote to a plain conversation. The .jsonl
			// and conv_index row are left intact and the agent can be
			// reinstated later.
			groupsBefore, groupsErr := db.ListGroupsForConv(tg.convID)
			if groupsErr != nil {
				slog.Warn("cleanup retire: could not snapshot group memberships for rhythm cleanup",
					"conv", tg.convID, "err", groupsErr)
			}
			outcome, ownerGroups, rerr := retireAgentConvCascading(tg.convID, "human", "", false, nil, body.KeepDependents)
			switch {
			case rerr != nil:
				out.Result, out.Detail = "failed", "retire: "+rerr.Error()
			case !outcome.Retired:
				out.Result, out.Detail = "skipped", "not an active agent — nothing to retire"
			default:
				out.Result = "retired"
				out.Groups = outcome.GroupsLeft
				out.Detail = fmt.Sprintf("demoted to a plain conversation · left %d group(s), revoked %d perm + %d sudo grant(s)",
					len(outcome.GroupsLeft), outcome.PermsRevoked, outcome.SudoRevoked)
				out.Dependents = outcome.Dependents
				if summary := outcome.Dependents.summary(); summary != "" {
					out.Detail += " · " + summary
				}
				leftGroups = groupsBefore
				ownerGroupIDs = ownerGroups
				// The shared post-demotion teardown: stop the pane and wait
				// for the process to actually be gone, remove the agent-owned
				// directories, then apply the worktree plan resolved above
				// (per-agent safety rules unchanged — the main repo and any
				// worktree a surviving agent still works in are kept). Each
				// step's one-line note is folded into Detail so the outcome row
				// says what happened.
				for _, note := range finishRetiredConv(
					tg.convID, retireShutdown, body.DeleteWorktrees,
					retireWorktrees[tg.convID], "",
				).Notes {
					out.Detail += " · " + note
				}
			}
		case mode == "delete":
			// Resolve the worktree BEFORE the purge — DeleteConvByID
			// wipes the session rows the resolution reads from.
			wt := claimSnapshot.resolve(tg.convID, willDelete)
			wt.OfMany = true
			if body.DeleteWorktrees && wt.Removable() {
				wt = wt.withUnsaved()
				wt.Discard = mayDiscard(tg.convID)
			}
			// Capture owned groups before the purge so the warning
			// sweep can tell which ones lose their last owner.
			ownedBefore, _ := db.ListGroupsOwnedBy(tg.convID)
			// Stop anything still running BEFORE the purge, and wait for it
			// to be gone: the next two steps unlink the agent's directories
			// and its .jsonl, which must not happen under a live process. The
			// stop goes through the soft-exit ladder rather than straight to a
			// kill — the harness gets its exit command (and the double-tap
			// re-injections) first, and only a pane that will not go is killed.
			// Normally a no-op: the target is confirmed offline unless the
			// human ticked "include online sessions".
			if _, stopErr := stopBeforePurge(tg.convID, ""); stopErr != nil {
				// Refuse THIS target and move on; the rest of the batch is
				// unaffected. Purging under a live process would leave an orphan
				// writing into a conversation that no longer exists.
				out.Result, out.Detail = "failed", stopErr.Error()
				break
			}
			dependents, cascadeErr := cascadeAgentDelete(tg.convID, "human", body.KeepDependents)
			if cascadeErr != nil {
				out.Result, out.Detail = "failed", "retire before delete: "+cascadeErr.Error()
				break
			}
			out.Dependents = dependents
			// Pages close, and saved ones go, while the agent ID still
			// resolves (before the purge).
			deletePagesForConv(tg.convID)
			if _, cleanupErr := removeAgentDirectoriesForConv(tg.convID); cleanupErr != nil {
				out.Result, out.Detail = "failed", "delete agent-owned directories: "+cleanupErr.Error()
				break
			}
			// Actor-aware (JOH-26 PR3d): an agent's head-generation delete
			// also sweeps its predecessor generations' rows + .jsonl.
			counts, _, derr := conv.DeleteAgentAllGenerations(tg.convID)
			if derr != nil {
				out.Result, out.Detail = "failed", "delete: "+derr.Error()
			} else {
				out.Result = "deleted"
				out.Detail = fmt.Sprintf("purged · dropped %d group + %d owner row(s)",
					counts.GroupMembers, counts.GroupOwners)
				if summary := dependents.summary(); summary != "" {
					out.Detail += " · " + summary
				}
				if note := applyWorktreeCleanup(wt, body.DeleteWorktrees); note != "" {
					out.Detail += " · " + note
				}
				ownerGroupIDs = ownedBefore
			}
		default:
			removed, kept, ownerGroups, rerr := unjoinConvFromAllGroups(tg.convID, body.IncludeOwners)
			switch {
			case rerr != nil:
				out.Result, out.Detail = "failed", rerr.Error()
			case len(removed) == 0 && len(kept) == 0:
				out.Result, out.Detail = "skipped", "not a member of any group"
			case len(removed) == 0:
				out.Result = "skipped"
				out.Detail = "only owns group(s) — enable \"include offline owners\" to remove"
				out.Groups = kept
			default:
				out.Result = "removed"
				out.Groups = removed
				out.Detail = "removed from " + strings.Join(removed, ", ")
				if len(kept) > 0 {
					out.Detail += " · kept in " + strings.Join(kept, ", ") + " (owner)"
				}
				ownerGroupIDs = ownerGroups
			}
		}
		effects[idx] = cleanupSideEffects{outcome: out, ownerGroups: ownerGroupIDs, leftGroups: leftGroups}
	})

	// Single-threaded fold: the counters, the ownerless set and the
	// rhythm-sweep roster are all derived here, in input order, so the response
	// is byte-identical to what the sequential loop produced.
	for _, eff := range effects {
		resp.Outcomes = append(resp.Outcomes, eff.outcome)
		switch eff.outcome.Result {
		case "skipped":
			resp.Skipped++
		case "failed":
			resp.Failed++
		case "reinstated":
			resp.Reinstated++
		case "retired":
			resp.Retired++
		case "deleted":
			resp.Deleted++
		case "removed":
			resp.Removed++
		}
		for _, gid := range eff.ownerGroups {
			ownerless[gid] = true
		}
		for _, g := range eff.leftGroups {
			retiredGroups[g.ID] = g
		}
	}

	for _, g := range retiredGroups {
		resp.RhythmsDisabled += disableGroupRhythmsIfEmptied(g)
	}
	var details []string
	for _, out := range resp.Outcomes {
		details = append(details, out.Detail)
	}
	resp.Warnings = append(resp.Warnings, append(warnOwnerlessGroups(ownerless), warnNotMadeForThem(details)...)...)
	writeJSON(w, http.StatusOK, resp)
}

// removeConvFromGroup drops convID's membership and/or owner row from
// one group. isOwner / isMember tell it which rows actually exist so
// it doesn't issue no-op deletes. The owner row goes first so a mid-op
// failure can't leave an owner with no membership.
func removeConvFromGroup(groupID int64, convID string, isOwner, isMember bool) error {
	if isOwner {
		if _, err := db.RemoveAgentGroupOwner(groupID, convID); err != nil {
			return fmt.Errorf("remove owner: %w", err)
		}
	}
	if isMember {
		if err := db.RemoveAgentGroupMember(groupID, convID); err != nil {
			return fmt.Errorf("remove member: %w", err)
		}
	}
	return nil
}

// unjoinConvFromAllGroups removes convID from every group it belongs
// to. A group convID OWNS is left untouched unless includeOwners is
// set, in which case the owner row is dropped alongside the
// membership. Returns the group names it was removed from, the names
// it was kept in (owner, includeOwners=false), and the IDs of groups
// whose owner roster was touched (for the ownerless-group warning).
func unjoinConvFromAllGroups(convID string, includeOwners bool) (removed, kept []string, ownerGroups []int64, err error) {
	groups, err := db.ListGroupsForConv(convID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list groups: %w", err)
	}
	for _, g := range groups {
		owner, oerr := db.IsAgentGroupOwner(g.ID, convID)
		if oerr != nil {
			return removed, kept, ownerGroups, fmt.Errorf("owner check for %s: %w", g.Name, oerr)
		}
		if owner && !includeOwners {
			kept = append(kept, g.Name)
			continue
		}
		if rerr := removeConvFromGroup(g.ID, convID, owner, true); rerr != nil {
			return removed, kept, ownerGroups, fmt.Errorf("%s: %w", g.Name, rerr)
		}
		removed = append(removed, g.Name)
		if owner {
			ownerGroups = append(ownerGroups, g.ID)
		}
	}
	sort.Strings(removed)
	sort.Strings(kept)
	return removed, kept, ownerGroups, nil
}

// warnOwnerlessGroups returns a warning string for every group in the
// set that has no owners left. Best-effort: a lookup error for one
// group is silently skipped rather than failing the whole cleanup.
func warnOwnerlessGroups(groupIDs map[int64]bool) []string {
	var warnings []string
	for gid := range groupIDs {
		owners, err := db.ListAgentGroupOwners(gid)
		if err != nil || len(owners) > 0 {
			continue
		}
		name := fmt.Sprintf("#%d", gid)
		if g, gerr := db.GetAgentGroupByID(gid); gerr == nil && g != nil {
			name = fmt.Sprintf("%q", g.Name)
		}
		warnings = append(warnings,
			fmt.Sprintf("group %s now has no owners — grant one so the manager pattern still works", name))
	}
	sort.Strings(warnings)
	return warnings
}

// resolveCleanupConv normalises a cleanup target into a canonical
// conv-id. The dashboard sends snapshot conv-ids, which normally
// resolve cleanly through agentwire.ResolveSelector; an orphan whose
// conv_index row is already gone falls back to the UUID-shape check
// — the same defence-in-depth handleDashboardAgentsAPI uses for its
// raw-conv-id delete path. ok=false means the input matched nothing
// and is not even UUID-shaped, so the caller skips it.
func resolveCleanupConv(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if res, _, err := agentwire.ResolveSelector(s); err == nil {
		return res.ConvID, true
	}
	if clcommon.IsValidUUID(s) {
		return s, true
	}
	return s, false
}

// cleanupTitle resolves a conv-id to its display title for the
// per-item result rows. Best-effort — an orphan whose conv_index row
// is already gone comes back as "" and the dashboard falls back to the
// short conv-id.
func cleanupTitle(convID string) string {
	if row := agentwire.FreshConvRowResolved(convID); row != nil {
		return agentwire.DisplayTitle(row)
	}
	return ""
}
