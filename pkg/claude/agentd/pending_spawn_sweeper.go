package agentd

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// pendingSpawnSweepInterval is how often the sweeper checks pending_spawns
// for a conv-id that has finally materialised. A few seconds keeps the
// pending→enrolled latency low — the operator wants a gated agent to "click
// into place" soon after they clear its startup modal — without the scan
// being costly: the table is normally empty, and each non-empty row costs one
// cheap session-row lookup.
const pendingSpawnSweepInterval = 5 * time.Second

// pendingSpawnLaunchGrace bounds protection for a reservation whose session
// wrapper never created a row. Normal launches clear Launching as soon as the
// row appears; a crashed daemon/launcher cannot leave the reservation forever.
// Sized to clear the deferred OpenCode pre-fork chain with headroom — the
// managed-server boot (openCodeStartupTimeout, 12s) plus the fork and the
// wrapper's session-row write on a loaded host — because dropping a
// reservation whose launch is merely slow would make the operator's Pending
// row vanish mid-launch.
const pendingSpawnLaunchGrace = 60 * time.Second

// startPendingSpawnSweeper runs the pending-spawn back-fill sweeper in its
// own goroutine until stop closes (the daemon-wide quit channel). JOH-205
// inc2: a non-blocking dashboard spawn whose conv-id had not materialised
// within the inline grace is recorded in pending_spawns; once its first turn
// lands and the conv-id appears, this sweep finishes the enrollment and drops
// the row.
//
// Restart-safe — the durable pending_spawns table is the whole state, so a
// daemon that restarts mid-pending resumes from it. The first sweep fires
// immediately so a restart picks up ready rows without waiting a full
// interval.
func startPendingSpawnSweeper(stop <-chan struct{}) {
	go func() {
		sweepPendingSpawns()
		t := time.NewTicker(pendingSpawnSweepInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				sweepPendingSpawns()
			}
		}
	}()
}

// sweepPendingSpawns is one sweep over every pending_spawns row.
func sweepPendingSpawns() {
	defer theChat.Starts.Settle()
	pending, err := db.ListPendingSpawns()
	if err != nil {
		slog.Warn("pending-spawn sweeper: list failed", "error", err)
		return
	}
	for _, ps := range pending {
		sweepOnePendingSpawn(ps)
	}
}

// sweepOnePendingSpawn resolves one pending spawn's conv-id and, when it has
// materialised, completes the enrollment via the shared finishSpawnEnrollment
// tail and deletes the row. A row whose session died before taking a turn (so
// its conv-id can never appear) is dropped; a row still waiting behind a
// startup gate is left for a later sweep. Every terminal outcome removes the
// row; every transient error leaves it for retry.
func sweepOnePendingSpawn(ps *db.PendingSpawn) {
	// The spawn label is the session-row id; the first-turn hook writes the
	// conv-id onto that row (keyed by the spawned process's
	// TCLAUDE_SESSION_ID=label). LoadSession surfaces a missing row as
	// sql.ErrNoRows (it never returns nil, nil), so that terminal case must be
	// separated from genuinely transient DB errors here — treating it as
	// transient made an orphaned pending row (wrapper died before
	// SaveSessionState, so the session row never existed) warn-loop forever.
	sess, err := db.LoadSession(ps.Label)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("pending-spawn sweeper: load session failed",
			"label", ps.Label, "error", err)
		return // transient — retry next tick
	}
	// A preset conversation/session row precedes pane creation. Capacity
	// reservations may only promote once the pane is live. Even "exited" can
	// be a premature attach observation; wrapper failures clean up explicitly.
	if ps.CapacityReserved {
		if sess == nil || sess.TmuxSession == "" || !session.IsTmuxSessionAlive(sess.TmuxSession) {
			return
		}
	}
	if sess == nil {
		if ps.Launching {
			if created, parseErr := time.Parse(time.RFC3339Nano, ps.CreatedAt); parseErr == nil && time.Since(created) < pendingSpawnLaunchGrace {
				return
			}
		}
		// The session row is gone (deleted, or never created because the
		// launch wrapper — or, for a deferred OpenCode spawn, the daemon
		// itself mid-server-boot — died before writing it) — the spawn can
		// never enroll. Drop the orphaned pending row so the table doesn't
		// leak, and tell the operator: they watched this row appear in the
		// Pending list, so a silent disappearance would be indistinguishable
		// from a spawn that never happened.
		slog.Info("pending-spawn sweeper: session row gone; dropping pending spawn",
			"label", ps.Label)
		revokePendingRouteHelperCredentials(ps.AgentID, ps.Label)
		discardOrphanedOpenCodeState(ps)
		deletePendingSpawnRow(ps.Label)
		surfacePendingSpawnDrop(ps)
		return
	}
	if ps.Launching {
		if err := db.MarkPendingSpawnLaunched(ps.Label); err != nil {
			slog.Warn("pending-spawn sweeper: failed to clear launch marker",
				"label", ps.Label, "error", err)
			return // transient — retry next tick
		}
		ps.Launching = false
	}

	// The first-turn hook is the authoritative, per-spawn conv-id signal: it
	// writes the conv-id onto THIS session row, keyed by the spawned process's
	// TCLAUDE_SESSION_ID=label. We deliberately do NOT fall back to conv-store
	// discovery here. Discovery resolves by cwd + launch-time with no
	// label→conv-id linkage, so with two gated spawns sharing one cwd it could
	// grab the wrong conv and collapse two agents into one — and a pending row
	// can linger for minutes (until a human clears the gate), so that window is
	// wide open. The exact hook path suffices: a pending spawn is the delayed
	// case by definition, and by the time its gate clears and it takes its
	// first turn, the hook has written the conv-id. (executeSpawn's inline poll
	// keeps discovery as its fast path for a trusted-dir Codex, where the race
	// window is seconds, not minutes.)
	convID := sess.ConvID
	if convID == "" {
		// No conv-id yet. If the pane has exited it will never take its first
		// turn — drop the dead row; otherwise leave it for the operator to
		// clear the startup gate, which may take a while.
		if sess.Status == session.StatusExited {
			slog.Info("pending-spawn sweeper: session exited before conv-id; dropping pending spawn",
				"label", ps.Label)
			revokePendingRouteHelperCredentials(ps.AgentID, ps.Label)
			deletePendingSpawnRow(ps.Label)
		}
		return
	}

	// Group 0 is an intentional ungrouped reservation. A missing
	// nonzero group still means the operator deleted the target.
	g, err := db.GetAgentGroupByID(ps.GroupID)
	if err != nil {
		slog.Warn("pending-spawn sweeper: load group failed",
			"label", ps.Label, "group_id", ps.GroupID, "error", err)
		return // transient — retry
	}
	if g == nil && ps.GroupID != 0 {
		slog.Warn("pending-spawn sweeper: group gone; dropping pending spawn",
			"label", ps.Label, "group_id", ps.GroupID)
		revokePendingRouteHelperCredentials(ps.AgentID, ps.Label)
		deletePendingSpawnRow(ps.Label)
		return
	}

	// Atomically replace the durable reservation with the exact actor binding.
	// This closes the claim→enroll gap where a hook/reaper could otherwise mint
	// a competing identity after the pending row disappeared.
	claimed, err := db.ClaimPendingSpawnAndBindAgent(ps.Label, convID, ps.AgentID, "spawn")
	if err != nil {
		slog.Warn("pending-spawn sweeper: claim failed",
			"label", ps.Label, "conv", convID, "error", err)
		return // transient — retry
	}
	if !claimed {
		return // another back-fill path claimed it
	}

	// Idempotency: a prior enrollment may have completed its membership and
	// one-shot welcome but failed before clearing the pending row. The atomic
	// claim above has now cleared it; do not deliver the welcome twice.
	member, enrolled, err := pendingSpawnEnrolled(g, ps, convID)
	if err != nil {
		slog.Warn("pending-spawn sweeper: enrollment check failed",
			"label", ps.Label, "conv", convID, "error", err)
		requeuePendingSpawn(ps.Label, ps)
		return
	}
	if enrolled {
		// Make sure of the authorization lineage and the task ref before dropping
		// the row: it is the only durable copy of this spawn intent.
		if !ensurePendingSpawnLineageBound(convID, ps) {
			requeuePendingSpawn(ps.Label, ps)
			return
		}
		if !ensurePendingTaskRefBound(convID, ps) {
			requeuePendingSpawn(ps.Label, ps)
			return
		}
		if db.IsExternalStewardConv(ps.SpawnedByConv) {
			if err := writeExternalStewardChildDenies(convID, ps.SpawnedByConv); err != nil {
				slog.Warn("pending-spawn sweeper: external steward denies repair failed",
					"label", ps.Label, "conv", convID, "error", err)
				requeuePendingSpawn(ps.Label, ps)
				return
			}
		}
		bindPendingWorktree(convID, ps, sess.Cwd)
		attachRouteHelperConversation(ps.AgentID, convID, routeHelperGenerationForSession(ps.Label))
		slog.Info("pending-spawn sweeper: already enrolled; cleared pending row",
			"label", ps.Label, "conv", convID)
		return
	}

	// Reconstruct the spawnParams subset finishSpawnEnrollment consumes from
	// the persisted intent, then back-fill the enrollment. This runs the same
	// membership add + pending-name + inbox briefing + post-init (/rename +
	// welcome) the inline path runs — and, because the conv-id now exists, it
	// only send-keys to a Codex pane that has cleared its startup gates.
	sshWorkaround := codexSSHWorkaroundEnabledInSnapshot(ps.EffectiveSandbox)
	if ps.SSHWorkaround != nil {
		sshWorkaround = *ps.SSHWorkaround
	}
	p := spawnParams{
		AgentID:                     ps.AgentID,
		routeHelperLaunchGeneration: routeHelperGenerationForSession(ps.Label),
		Harness:                     sess.Harness,
		launchBriefing:              ps.Briefing,
		// For inlineCap, where a row from before has no briefing. Only a harness that is seeded
		// asks it here (Codex); that has no tool governance, and the session row keeps none.
		HarnessBuiltinMode:    sess.HarnessBuiltinMode,
		SandboxImplementation: sess.SandboxImplementation,
		ApprovalPolicy:        sess.ApprovalPolicy,
		EffectiveSandbox:      ps.EffectiveSandbox,
		SSHWorkaround:         sshWorkaround,
		SSHWorkaroundSet:      true,
		Role:                  ps.Role,
		Descr:                 ps.Descr,
		Name:                  ps.Name,
		InitialMessage:        ps.InitialMessage,
		GroupContext:          ps.GroupContext,
		ProfileContext:        ps.ProfileContext,
		ReplyToConv:           ps.ReplyToConv,
		SpawnedByConv:         ps.SpawnedByConv,
		RequesterPeer:         ps.MadeByPeer,
		// The durable agent_id companions (JOH-321 F2): minutes have passed since
		// the spawn was recorded, so the spawner may have rotated. These let
		// finishSpawnEnrollment re-resolve its LIVE generation for the briefing
		// reply-target + welcome attribution rather than the stale recorded conv.
		ReplyToAgent:   ps.ReplyToAgent,
		SpawnedByAgent: ps.SpawnedByAgent,
		WorktreePath:   ps.WorktreePath,
		WorktreeBranch: ps.WorktreeBranch,
		// The per-agent task-reference link the spawn requested (TCL-568).
		// Persisted on the pending row precisely so this delayed-
		// materialization path binds it like the inline paths do; dropping
		// it here was how `spawn --task` lost the link whenever enrollment
		// went through the sweeper. (SpawnConfigJSON is still not carried —
		// it is a best-effort audit snapshot, not caller-visible state.)
		// Birth-time access controls: the sweeper applies the same
		// owner grant + permission overrides the inline paths do, now that the
		// conv-id exists. enrollSpawnedConv reads these off spawnParams.
		TaskURL:             sweeperTaskRefURL(ps),
		TaskLabel:           ps.TaskLabel,
		IsOwner:             ps.IsOwner,
		PermissionOverrides: ps.PermissionOverrides,
		ProcessCommandID:    ps.ProcessCommandID,
		FastModeAtLaunch:    ps.FastModeAtLaunch,
	}
	if ps.CodexAppServer != nil {
		p.CodexAppServer = *ps.CodexAppServer
		p.CodexAppServerSet = true
		p.CodexAppServerSource = ps.CodexAppServerSource
		p.CodexStateRoot = ps.CodexStateRoot
		p.CodexStateRootSource = ps.CodexStateRootSource
	}
	p.fromPending, p.wasMember = true, member
	if fail := finishSpawnEnrollment(g, p, convID); fail != nil {
		if err := db.InsertPendingSpawn(ps); err != nil {
			slog.Warn("pending-spawn sweeper: enrollment failed and requeue failed",
				"label", ps.Label, "conv", convID, "enroll_error", fail.Msg, "requeue_error", err)
			return
		}
		slog.Warn("pending-spawn sweeper: enrollment failed; will retry",
			"label", ps.Label, "conv", convID, "error", fail.Msg)
		return // leave the row; retry next tick
	}
	bindPendingWorktree(convID, ps, sess.Cwd)
	slog.Info("pending-spawn sweeper: enrolled pending spawn",
		"label", ps.Label, "conv", convID, "group", spawnGroupName(g))
}

// bindPendingWorktree is bindWorktreeMade for a spawn that was enrolled later: its
// intent doesn't say where it was started, its session does.
func bindPendingWorktree(convID string, ps *db.PendingSpawn, cwd string) {
	if agentID, err := db.AgentIDForConv(convID); err == nil && agentID != "" {
		bindWorktreeMade(agentID, cmp.Or(ps.SpawnedByAgent, worktreeMaker(ps.SpawnedByConv)), ps.WorktreePath, cwd)
	}
}

// ensurePendingSpawnLineageBound repairs the authorization edge on an
// already-enrolled retry. RecordAgentLineage is idempotent, so this also
// safely verifies an edge written by the first attempt. A failure retains the
// pending row for another sweep instead of silently losing ancestry.
func ensurePendingSpawnLineageBound(convID string, ps *db.PendingSpawn) bool {
	childAgentID, err := db.AgentIDForConv(convID)
	if err != nil {
		slog.Warn("pending-spawn sweeper: cannot repair lineage (no child actor)",
			"label", ps.Label, "conv", convID, "error", err)
		return false
	}
	if err := recordSpawnLineage(childAgentID, ps.SpawnedByAgent, ps.SpawnedByConv); err != nil {
		slog.Warn("pending-spawn sweeper: lineage repair failed",
			"label", ps.Label, "conv", convID, "error", err)
		return false
	}
	return true
}

// sweeperTaskRefURL returns a pending row's task-reference URL, re-applying
// the write-path scheme guard the spawn boundary enforced when the row was
// written. The row is trusted state, so a failure here is defence in depth
// (every path into agents.task_ref_url stays validated); it logs and drops
// the link rather than wedging the enrollment.
func sweeperTaskRefURL(ps *db.PendingSpawn) string {
	if ps.TaskURL == "" {
		return ""
	}
	if err := validateTaskRefURL(ps.TaskURL); err != nil {
		slog.Warn("pending-spawn sweeper: dropping invalid task-reference link",
			"label", ps.Label, "error", err)
		return ""
	}
	return ps.TaskURL
}

// ensurePendingTaskRefBound re-applies a pending spawn's task-reference link
// on the "already enrolled" path, where the enrollment is not done again.
//
// The write is a DB-level compare-and-set (SetAgentTaskRefIfEmpty) so a link
// the operator set or edited concurrently is never clobbered by the stale
// spawn value — a plain read-then-write would race exactly that edit.
//
// Returns true when the link is settled (bound now, already bound/edited, or
// none requested) and false on any failure — the row being claimed is the
// ONLY durable copy of the intent, so a false return tells the caller to
// requeue the pending row rather than silently dropping the link with it.
func ensurePendingTaskRefBound(convID string, ps *db.PendingSpawn) bool {
	taskURL := sweeperTaskRefURL(ps)
	if taskURL == "" {
		return true
	}
	agentID, err := db.AgentIDForConv(convID)
	if err != nil || agentID == "" {
		slog.Warn("pending-spawn sweeper: cannot repair task-reference link (no actor)",
			"label", ps.Label, "conv", convID, "error", err)
		return false
	}
	n, err := db.SetAgentTaskRefIfEmpty(agentID, taskURL, ps.TaskLabel)
	if err != nil {
		slog.Warn("pending-spawn sweeper: task-reference repair write failed",
			"label", ps.Label, "agent", agentID, "error", err)
		return false
	}
	if n > 0 {
		slog.Info("pending-spawn sweeper: repaired task-reference link on already-enrolled spawn",
			"label", ps.Label, "agent", agentID)
		return true
	}
	// CAS matched no row: either a link is already present (bound earlier, or
	// an operator's edit that must win) — settled — or the agent row itself is
	// missing, which the empty read distinguishes and the caller must retry.
	ref, err := db.GetAgentTaskRef(agentID)
	if err != nil {
		slog.Warn("pending-spawn sweeper: task-reference repair read-back failed",
			"label", ps.Label, "agent", agentID, "error", err)
		return false
	}
	if ref.URL == "" {
		slog.Warn("pending-spawn sweeper: task-reference repair found no agent row",
			"label", ps.Label, "agent", agentID)
		return false
	}
	return true
}

// discardOrphanedOpenCodeState removes the private OpenCode state of a dropped
// reservation whose session row never appeared. executeServerSpawnDeferred
// allocates it before the launch and only memory knew how to remove it, so a
// daemon restart mid-boot would leave it for good. No pane can be behind it: the
// launch writes the session row before it creates a pane. A deferred launch still
// running here owns its state, and an agent row means something else may read it,
// so neither is touched.
func discardOrphanedOpenCodeState(ps *db.PendingSpawn) {
	if ps.AgentID == "" || core.DeferredSpawnRunning(ps.Label) {
		return
	}
	agent, err := db.GetAgent(ps.AgentID)
	if err != nil {
		slog.Warn("pending-spawn sweeper: agent lookup failed; keeping OpenCode state",
			"label", ps.Label, "agent", ps.AgentID, "error", err)
		return
	}
	if agent != nil {
		return
	}
	allocation, err := db.GetOpenCodeAgentStateAllocation(ps.AgentID)
	if err != nil {
		slog.Warn("pending-spawn sweeper: OpenCode state lookup failed",
			"label", ps.Label, "agent", ps.AgentID, "error", err)
		return
	}
	if allocation == nil || allocation.Mode != db.OpenCodeStatePrivate {
		return
	}
	// A server that outlived the daemon must not outlive the state it serves from.
	if err := stopOpenCodeRuntime(ps.Label); err != nil {
		slog.Warn("pending-spawn sweeper: stop OpenCode server; keeping its state",
			"label", ps.Label, "agent", ps.AgentID, "error", err)
		return
	}
	// The record goes first: a directory nothing points at is only unused.
	if err := db.DeleteOpenCodeAgentStateAllocation(ps.AgentID); err != nil {
		slog.Warn("pending-spawn sweeper: forget unused OpenCode state",
			"label", ps.Label, "agent", ps.AgentID, "error", err)
		return
	}
	if err := os.RemoveAll(allocation.StateRoot); err != nil {
		slog.Warn("pending-spawn sweeper: remove unused OpenCode state",
			"label", ps.Label, "agent", ps.AgentID, "error", err)
	}
}

// surfacePendingSpawnDrop lands a daemon-originated Messages-tab notice when
// the sweeper drops a reservation whose launch never produced a session row —
// a launcher that died before writing it, or a daemon restart that killed a
// deferred OpenCode boot in flight. The Pending row the operator watched is
// gone; without this notice the spawn would just silently vanish. Failure
// paths that are still in memory (executeServerSpawnDeferred's background
// wrapper) surface richer messages themselves and delete the row before the
// sweeper can see it, so this is the restart/orphan backstop only.
func surfacePendingSpawnDrop(ps *db.PendingSpawn) {
	name := ps.Name
	if name == "" {
		name = ps.Role
	}
	if name == "" {
		name = ps.Label
	}
	body := fmt.Sprintf("Pending spawn %q (label %s) never started — its launch died before creating a session (for example a daemon restart during startup) — and was removed from the Pending list. Re-run the spawn if it is still wanted.",
		name, ps.Label)
	if _, err := recordHumanMessage("", "Agent spawn never started: "+name, body); err != nil {
		slog.Warn("pending-spawn sweeper: failed to record spawn-drop notice",
			"label", ps.Label, "error", err)
	}
}

// deletePendingSpawnRow removes a pending row, logging (not bubbling) a
// failure — a row left behind is simply re-processed next tick, which the
// membership idempotency guard above makes safe.
func deletePendingSpawnRow(label string) {
	if err := db.DeletePendingSpawn(label); err != nil {
		slog.Warn("pending-spawn sweeper: delete pending row failed",
			"label", label, "error", err)
	}
}
