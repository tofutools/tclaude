package session

import (
	"log/slog"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/startupctx"
)

// reinjectionDedupeWindow collapses the several hooks one boundary can fire —
// Claude Code announces a compaction as both PostCompact and
// SessionStart(source=compact) — into a single queued message. It is short
// enough that two genuinely separate compactions are never merged: a
// compaction needs a context window's worth of new turns before it repeats.
const reinjectionDedupeWindow = 2 * time.Minute

// reinjectionBoundary maps a hook event onto the context boundary it
// announces, if any.
func reinjectionBoundary(input HookCallbackInput) (startupctx.Boundary, bool) {
	switch input.HookEventName {
	case "SessionStart":
		switch strings.ToLower(strings.TrimSpace(input.Source)) {
		case "compact":
			return startupctx.BoundaryCompact, true
		case "clear":
			return startupctx.BoundaryClear, true
		}
	case "PostCompact":
		return startupctx.BoundaryCompact, true
	}
	return "", false
}

// reinjectionTarget resolves the conversation a hook may queue for. Like the
// standing-order path, the recipient is the RESOLVED session row's
// conversation and the payload's conv-id must agree with it; a hook naming
// somebody else's conversation yields nothing.
func reinjectionTarget(input HookCallbackInput, envSessionID string) (*SessionState, string) {
	state, err := loadStandingOrderSession(envSessionID)
	if err != nil || state == nil || state.Harness == ShellHarnessName {
		return nil, ""
	}
	convID := strings.TrimSpace(state.ConvID)
	if convID == "" || convID != strings.TrimSpace(input.ConvID) {
		return nil, ""
	}
	return state, convID
}

// QueueContextReinjection queues the agent's startup context as an ordinary
// agent message after a compaction or /clear boundary, so the durable
// guidance tclaude briefed it with survives the harness summarizing (or
// clearing) its first turn.
//
// Every harness gets the same transport — a queued message, delivered as the
// next turn — rather than hook additionalContext, so the behaviour is uniform
// and an observation-only harness (OpenCode) is not a special case.
//
// It runs after the event has been applied, so a /clear rotation has already
// moved the actor onto the new conversation. Failures are logged and
// swallowed: no reminder is worth disrupting a turn over.
//
// A compaction announced while a subagent runs may be the subagent's own, and
// the hook cannot say (see harness.Harness.AmbiguousCompactionHooks), so it
// is held and settled later from the transcript follower's facts, by the
// next main-thread hook or by the follower itself. See holdCompaction.
func QueueContextReinjection(input HookCallbackInput, envSessionID string) {
	boundary, ok := reinjectionBoundary(input)
	if !ok {
		settleHeldReinjection(input, envSessionID)
		return
	}
	if input.AgentID != "" {
		// AgentID marks an in-harness subagent sharing the main conv-id.
		return
	}
	state, convID := reinjectionTarget(input, envSessionID)
	if state == nil {
		return
	}
	if boundary == startupctx.BoundaryCompact {
		if compactionHeld(input, envSessionID) {
			return
		}
		if input.Trigger == "manual" {
			// Only the main thread takes a /compact, and an idle prompt may
			// not produce a settling hook for a long time. This also covers
			// the SessionStart(compact) held just before it, which cannot say
			// it was manual, so that hook's orders are still owed.
			released, err := db.ReleaseHeldContextReinjection(state.ID)
			if err != nil {
				slog.Warn("context re-injection: release failed",
					"session_id", state.ID, "error", err, "module", "hooks")
			}
			if released {
				replayStandingOrders(input, envSessionID, compactSessionStart)
			}
		}
	}
	queueReinjection(convID, boundary)
}

// queueVibeCompaction does for Vibe what the hooks of a compaction do for
// others: the startup context, and the standing orders on a compaction. Vibe
// has no such hook, so its prompts carry how often it has compacted so far.
// The messages come after the turn that this prompt starts.
func queueVibeCompaction(input HookCallbackInput, envSessionID string) {
	if input.VibeCompactions == nil || input.AgentID != "" {
		return
	}
	state, convID := reinjectionTarget(input, envSessionID)
	if state == nil || state.Harness != harness.VibeName {
		return
	}
	more, err := db.NoteVibeCompactions(convID, *input.VibeCompactions)
	if err != nil {
		slog.Warn("context re-injection: cannot note Vibe's compactions",
			"session_id", state.ID, "error", err, "module", "hooks")
	}
	if more {
		replayStandingOrders(input, envSessionID, compactSessionStart)
		queueReinjection(convID, startupctx.BoundaryCompact)
	}
}

// QueueCompactionReinjection queues the startup context after a compaction
// tclaude learned of outside a hook. Copilot announces its compactions only in
// the session event log, which the daemon follows.
func QueueCompactionReinjection(convID string) {
	queueReinjection(convID, startupctx.BoundaryCompact)
}

// QueueClearReinjection is QueueCompactionReinjection for a /clear.
func QueueClearReinjection(convID string) {
	queueReinjection(convID, startupctx.BoundaryClear)
}

// subagentsShareCompactionHooks reports whether a harness announces a
// subagent's compaction through the main thread's hooks.
func subagentsShareCompactionHooks(harnessName string) bool {
	h, err := harness.Resolve(harnessName)
	return err == nil && h.AmbiguousCompactionHooks
}

// holdCompaction holds a compaction hook's compaction if it may be a
// subagent's, and reports whether it is held. Holding from PreCompact, rather
// than from the hooks that follow, lets every effect of the compaction wait on
// the same answer: a compaction that is refused or fails leaves no boundary,
// and settles as if it had been a subagent's.
//
// A hold still standing covers this compaction too, so one replay accounts for
// everything skipped, unless the conversation rotated away from it: its
// transcript can no longer show the boundary. A /compact is only ever the main
// thread's.
func holdCompaction(input HookCallbackInput, envSessionID string) bool {
	if input.AgentID != "" || input.Trigger == "manual" || envSessionID == "" {
		return false
	}
	state, convID := reinjectionTarget(input, envSessionID)
	if state == nil {
		return false
	}
	if held, err := db.PeekHeldContextReinjection(state.ID); err == nil && held != nil {
		if held.ConvID == convID {
			return true
		}
		if _, err := db.ReleaseHeldContextReinjection(state.ID); err != nil {
			slog.Warn("context re-injection: release failed",
				"session_id", state.ID, "error", err, "module", "hooks")
		}
	}
	return holdReinjection(state, convID)
}

// compactionHeld reports whether a post-compaction hook's compaction is held.
// It holds again if need be: a background subagent's compaction does not block
// the main thread, whose hooks can settle the hold before these ones arrive.
func compactionHeld(input HookCallbackInput, envSessionID string) bool {
	boundary, ok := reinjectionBoundary(input)
	return ok && boundary == startupctx.BoundaryCompact && holdCompaction(input, envSessionID)
}

// holdReinjection defers an unattributed compaction and reports whether it
// did. With no subagent running the compaction can only be the main thread's.
// The hold records how far the transcript follower had folded the main
// transcript (db.ConvTranscriptFacts); a compact boundary starting at or past
// that is this compaction's. The hook never reads or stats the transcript.
// A follower slightly behind only lowers the offset, which can at worst take
// an earlier boundary for this one: a spurious reminder, the cheap mistake.
func holdReinjection(state *SessionState, convID string) bool {
	h, err := harness.Resolve(state.Harness)
	if err != nil || !h.AmbiguousCompactionHooks || state.Subagents.LiveCount(time.Now()) == 0 {
		return false
	}
	facts, err := db.GetConvTranscriptFacts(convID)
	if err != nil || facts == nil {
		// The follower has not recorded this transcript, so nothing could
		// prove the compaction later either: decline, as a spurious
		// reminder costs far less than an agent losing its briefing.
		slog.Warn("context re-injection: no transcript facts recorded yet, not holding",
			"session_id", state.ID, "conv_id", convID, "error", err, "module", "hooks")
		return false
	}
	err = db.HoldContextReinjection(state.ID, db.HeldContextReinjection{
		ConvID: convID, TranscriptOffset: facts.FoldedOffset,
	})
	if err != nil {
		slog.Warn("context re-injection: hold failed",
			"session_id", state.ID, "error", err, "module", "hooks")
		return false
	}
	return true
}

// settleHeldReinjection decides a held compaction once the main thread is
// demonstrably past it. The main thread is blocked while it compacts and its
// boundary lands as soon as the compaction hooks return, so by its next turn
// event a boundary is in the transcript if the compaction was the main
// thread's. The hook reads that from the transcript follower's facts, never
// from the file: a recorded boundary past the hold settles it now. If none
// is recorded yet the follower may simply not have caught up, so the hook
// only marks the turn and leaves the decision to the follower
// (SettleHeldReinjectionsFromFacts). A subagent's remaining compaction hooks
// may still follow; compactionHeld absorbs those.
func settleHeldReinjection(input HookCallbackInput, envSessionID string) {
	switch input.HookEventName {
	case "PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop", "StopFailure":
		// Not UserPromptSubmit: a prompt is not proof the main thread is past
		// a compaction, and every turn it starts reaches one of these anyway.
	default:
		return
	}
	if input.AgentID != "" || envSessionID == "" {
		return
	}
	held, err := db.PeekHeldContextReinjection(envSessionID)
	if err != nil || held == nil {
		return
	}
	state, convID := reinjectionTarget(input, envSessionID)
	if state == nil {
		return
	}
	if convID != held.ConvID {
		// The conversation rotated away; its transcript can no longer show
		// the boundary.
		_, _ = db.ReleaseHeldContextReinjection(state.ID)
		return
	}
	facts, err := db.GetConvTranscriptFacts(convID)
	if err == nil && (facts == nil || facts.CompactBoundaryOffset >= held.TranscriptOffset) {
		// A recorded boundary past the hold: the main thread compacted. No
		// facts at all means the transcript is gone (the follower forgets
		// a deleted one), so nothing can prove it either way; assume the
		// main thread's, as a lost briefing is the expensive mistake.
		settleMainCompaction(state, *held, convID, input.Cwd)
		return
	}
	if held.TurnSeenAt.IsZero() {
		if err := db.MarkHeldContextReinjectionTurnSeen(state.ID, time.Now()); err != nil {
			slog.Warn("context re-injection: could not mark the held compaction's turn",
				"session_id", state.ID, "error", err, "module", "hooks")
			return
		}
		// The follower may have recorded the boundary between the read
		// above and the mark, and found no marked hold to settle then.
		// Look again (a database read only), so that fold is not missed.
		SettleHeldReinjectionsFromFacts(convID)
	}
}

// SettleHeldReinjectionsFromFacts settles the held compactions on convID
// whose main thread has reached a turn event, now that the transcript
// follower has recorded new facts for it. A boundary past the hold was the
// main thread's compaction. A record folded from after the turn event with no
// such boundary means the boundary never came, so the compaction was a
// subagent's. Anything else waits for the follower to fold further.
func SettleHeldReinjectionsFromFacts(convID string) {
	holds, err := db.TurnSeenHeldContextReinjections(convID)
	if err != nil || len(holds) == 0 {
		return
	}
	facts, err := db.GetConvTranscriptFacts(convID)
	if err != nil || facts == nil {
		return
	}
	for sessionID, held := range holds {
		if !facts.LastRecordAt.After(held.TurnSeenAt) && facts.CompactBoundaryOffset < held.TranscriptOffset {
			continue // the follower has not folded past the turn yet
		}
		switch {
		case facts.CompactBoundaryOffset >= held.TranscriptOffset:
			state, err := LoadSessionState(sessionID)
			if err != nil || state == nil || state.ConvID != convID {
				// The session is gone or has moved to another conversation
				// since: a reminder would land on the wrong one.
				_, _ = db.ReleaseHeldContextReinjectionIf(sessionID, held)
				continue
			}
			settleMainCompaction(state, held, convID, state.Cwd)
		case facts.LastRecordAt.After(held.TurnSeenAt):
			if released, err := db.ReleaseHeldContextReinjectionIf(sessionID, held); err == nil && released {
				slog.Info("context re-injection: skipped a subagent's compaction",
					"conv_id", convID, "module", "hooks")
			}
		}
	}
}

// settleMainCompaction releases a held compaction that was the main
// thread's and delivers what it held back: the re-injection, the compact
// reset, and the standing orders its compaction hooks owed.
func settleMainCompaction(state *SessionState, held db.HeldContextReinjection, convID, cwd string) {
	released, err := db.ReleaseHeldContextReinjectionIf(state.ID, held)
	if err != nil || !released {
		return
	}
	queueReinjection(convID, startupctx.BoundaryCompact)
	if err := db.ResetCompact(state.ID); err != nil {
		slog.Warn("context re-injection: post-compact reset failed",
			"session_id", state.ID, "error", err, "module", "hooks")
	}
	settled := HookCallbackInput{ConvID: convID, Cwd: cwd}
	replayStandingOrders(settled, state.ID, compactPreCompact, compactSessionStart, compactPostCompact)
}

// queueReinjection composes and queues the message for one boundary.
func queueReinjection(convID string, boundary startupctx.Boundary) {
	agentID, err := db.AgentIDForConv(convID)
	if err != nil || agentID == "" {
		return
	}
	r, err := startupctx.ComposeReinjection(agentID, boundary)
	if err != nil {
		slog.Warn("context re-injection: compose failed",
			"agent", agentID, "boundary", boundary, "error", err, "module", "hooks")
		return
	}
	if r.Body == "" {
		return
	}
	subject := db.ReinjectedAfterCompactSubject
	if boundary == startupctx.BoundaryClear {
		subject = db.ReinjectedAfterClearSubject
	}
	id, err := db.InsertReinjectedContextMessage(&db.AgentMessage{
		GroupID:      r.GroupID,
		ToConv:       convID,
		ToRecipients: []string{convID},
		Subject:      subject,
		Body:         r.Body,
	}, reinjectionDedupeWindow)
	if err != nil {
		slog.Warn("context re-injection: queue failed",
			"agent", agentID, "boundary", boundary, "error", err, "module", "hooks")
		return
	}
	if id > 0 {
		slog.Info("context re-injection: queued startup context",
			"agent", agentID, "conv_id", convID, "boundary", boundary,
			"message_id", id, "module", "hooks")
	}
}
