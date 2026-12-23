package statusbar

import (
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/grouplabel"
	"github.com/tofutools/tclaude/pkg/claude/common/usageapi"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// --- the host-touching half of one statusline render ---
//
// TCL-754's second half. A `tclaude-layer` agent runs behind a mount
// namespace where ~/.tclaude/data is hidden and read-only, so the eleven
// writes and four reads a statusline render performs cannot reach the real
// database. This file is the seam: everything host-touching that a render
// implies, expressed once, so the direct path and the brokered path run
// the SAME code rather than two implementations that drift.
//
// The split that makes it work:
//
//   - renderDerived is pure. Given the payload and the resolved pin, it
//     produces every number the bar renders AND every number the writes
//     record. Both callers derive it identically.
//   - applyRenderWrites plus applyCostWrite are the whole write set, in
//     the order the inline code performed it, with the usage read between
//     them where it has always been. Nothing they write affects the bar.
//   - renderFacts is the whole read set. Everything the bar needs from the
//     database and nothing else.
//
// Under brokering the daemon calls the same two functions with the same
// inputs, which is what makes "brokered" a transport difference rather
// than a behaviour difference.

// renderDerived holds the values derived from one payload that both the
// rendered bar and the recorded writes need. Deriving them once is what
// keeps the stored context percentage equal to the displayed one.
type renderDerived struct {
	// EnvPinnedWindow is the pin OBSERVED in this pane's environment, in
	// tokens. Zero when unset or unparseable. This is the value that may
	// be written back to the row; the resolved one below must not be.
	EnvPinnedWindow int64

	// EffectiveWindow is the window compaction actually fires at.
	EffectiveWindow int64

	// CtxPct is the context percentage re-based onto EffectiveWindow.
	CtxPct int

	// RawWindow is the model's REAL context window, as the payload
	// reported it. The stored snapshot keeps this one, never the
	// re-based one — the relaunch layer reads it back to re-derive a 1M
	// model's [1m] suffix.
	RawWindow int64

	// TokensIn / TokensOut are the payload's token counts.
	TokensIn, TokensOut int64

	// HasContextData records whether the payload carried any context
	// block at all. Claude Code emits renders whose context_window is
	// empty (before a turn's first API response) and writing those
	// all-zero values would clobber a good snapshot.
	HasContextData bool
}

// deriveRender computes one render's numbers from its payload and the
// already-resolved auto-compaction pin.
//
// It takes the resolved pin rather than resolving it, because resolution
// is a database read whose two callers reach the database very
// differently — and because the environment-observed half must stay
// distinguishable from the row-read half all the way to the write, so a
// window READ from the row is never written straight back to it.
func deriveRender(input StatusLineInput, observedWindow, resolvedWindow int64) renderDerived {
	d := renderDerived{EnvPinnedWindow: observedWindow}

	cw := input.ContextWindow
	d.HasContextData = cw.UsedPercentage != nil || cw.TotalInputTokens != nil ||
		cw.TotalOutputTokens != nil || cw.ContextWindowSize != nil

	rawCtxPct := 0.0
	if cw.UsedPercentage != nil {
		rawCtxPct = *cw.UsedPercentage
	}
	if cw.ContextWindowSize != nil {
		d.RawWindow = *cw.ContextWindowSize
	}
	if cw.TotalInputTokens != nil {
		d.TokensIn = *cw.TotalInputTokens
	}
	if cw.TotalOutputTokens != nil {
		d.TokensOut = *cw.TotalOutputTokens
	}

	d.EffectiveWindow = harness.EffectiveContextWindow(d.RawWindow, resolvedWindow)
	tokens := cw.TotalInputTokens
	if !tokensAreCurrentContext(input.Version) {
		tokens = nil
	}
	d.CtxPct = contextPercentage(tokens, rawCtxPct, d.RawWindow, d.EffectiveWindow)
	return d
}

// contextPercentage is the share of the effective window the context fills.
//
// It is computed from total_input_tokens (the context as of the last API
// response, cache reads and writes included) rather than from Claude Code's
// used_percentage, because the meaning of used_percentage changed under us:
// before Claude Code 2.1.336 it was measured against context_window_size, and
// from 2.1.336 on it is measured against the auto-compact window, like
// /context. Re-basing it onto the pinned window was right for the first and
// double-counts the pin for the second — 174k of a 1M model pinned to 400k
// read 43% from Claude Code, ×2.5 = 109%, clamped to a full bar. The token
// count means the same on every version, so dividing it by the window
// compaction fires at needs no version sniffing.
//
// A nil token count or no window falls back to re-basing used_percentage.
// The caller passes nil for Claude Code before 2.1.132, whose
// total_input_tokens was a cumulative session total rather than the current
// context; those versions predate 2.1.336, so their percentage is still
// against the full window and the re-base is correct for them. A count above
// the model's window cannot be current context either, so it is treated the
// same way rather than pinning the bar at 100.
func contextPercentage(tokensIn *int64, usedPct float64, rawWindow, effectiveWindow int64) int {
	if tokensIn == nil || effectiveWindow <= 0 || (rawWindow > 0 && *tokensIn > rawWindow) {
		return int(harness.RebaseContextPercentage(usedPct, rawWindow, effectiveWindow))
	}
	pct := float64(*tokensIn) * 100 / float64(effectiveWindow)
	return int(max(min(pct, 100), 0))
}

// observedPinnedWindow parses the auto-compaction pin a pane exports in
// its own environment, in tokens, or zero when there is none.
//
// It routes the value through the SAME parser the spawn boundary uses, so
// this pane's bar is governed by a value the rest of the feature would
// accept: it applies the 10k–10M bounds and understands the `450k`
// spelling. Reading the raw integer instead would let a typo'd `=500` in
// the operator's shell re-base every percentage against a 500-token
// window — clamping the bar to 100%, storing that, firing the context
// nudge on every render, and (because the value is recorded durably by
// the caller) re-injecting itself on every later resume. An unparseable
// value is ignored, leaving Claude Code's own default threshold in
// charge, which is the same fail-soft direction
// durableRelaunchConfigForConv takes.
//
// It is a named function rather than an inline parse because the brokered
// path parses the same string on the far side of a socket, and the two
// must not drift: the daemon decides from it whether the pin is written
// back to the row.
func observedPinnedWindow(envValue string) int64 {
	parsed, err := harness.ParseAutoCompactWindow(envValue)
	if err != nil {
		return 0
	}
	return harness.AutoCompactWindowTokens(parsed)
}

// hasSubscriptionLimits reports whether the payload itself carried rate
// limit buckets. It is knowable before any database read, which is what
// lets the brokered path decide in advance whether it needs the usage
// cache at all — the fallback read is the one read that can make a
// network call, and asking for it speculatively on every render would be
// a real cost.
func hasSubscriptionLimits(input StatusLineInput) bool {
	rl := input.RateLimits
	if rl == nil {
		return false
	}
	return rl.FiveHour != nil || rl.SevenDay != nil ||
		(rl.SevenDaySonnet != nil && rl.SevenDaySonnet.UsedPercentage > 0)
}

// renderWrites is everything one render records. It is a value rather
// than a sequence of calls so the brokered path can carry it across a
// socket unchanged.
type renderWrites struct {
	Input   StatusLineInput
	Payload []byte
	Git     *GitSnapshot
	Derived renderDerived

	// Owned is the session row this render is allowed to write, already
	// through the attribution gate. Empty means no per-session write.
	Owned string

	// WorkspaceConv is the conversation id the workspace snapshot is
	// keyed by. Empty means no workspace write.
	WorkspaceConv string

	// UsageOwed reports that this render's rate limits could not be
	// published. Its payload is then not stored, because the stored payload
	// marks the limits in it as taken (see usage_reading.go).
	UsageOwed bool
}

// applyRenderWrites performs every host-touching write one statusline
// render implies EXCEPT the cost column, in the order the statusbar has
// always performed them. See applyCostWrite for why cost is separate.
//
// It reports whether every write it attempted succeeded. Locally that
// answer is ignored, because the very next render — a fraction of a
// second later — retries anyway. Brokered it is load-bearing: the change
// gate means a caller that believes a write landed will not re-send it
// until the payload changes again, so a failure the daemon swallowed
// would be a snapshot lost until the agent's next token tick. The gate
// removes the direct path's automatic retry, so the failure has to travel
// back instead.
//
// Every failure is still a warning and never an error: a statusline that
// exits non-zero is a visible defect in the agent's pane, and no
// telemetry write is worth that.
func applyRenderWrites(w renderWrites) (ok bool) {
	ok = true
	if w.WorkspaceConv != "" {
		ws := db.AgentWorkspace{
			ConvID:    w.WorkspaceConv,
			Cwd:       w.Input.Workspace.CurrentDir,
			UpdatedAt: time.Now(),
		}
		if w.Git != nil {
			ws.Branch = w.Git.Branch
			ws.RepoURL = w.Git.RepoURL
			ws.DefaultBranch = w.Git.DefaultBranch
			ws.PRNumber = w.Git.PRNumber
			ws.PRURL = w.Git.PRURL
			ws.PRState = w.Git.PRState
			// AgentWorkspace.UpdatedAt is also the freshness clock for the
			// published git/PR snapshot. A render may reuse the 15-second git
			// cache, so retain its actual fetch time instead of making stale PR
			// state look newer merely because the statusline rendered again.
			//
			// Never a FUTURE one, though. Under brokering this whole struct is
			// JSON the caller sent, and this field decides which observation
			// wins in agentd's reconcilePRSlot and which source ResolveLocation
			// believes — so a stamp far enough ahead would pin the caller's own
			// values in place permanently. Clamping to now costs an honest
			// render nothing: its snapshot was gathered in the past.
			if at := w.Git.FetchedAt; !at.IsZero() && !at.After(ws.UpdatedAt) {
				ws.UpdatedAt = at
			}
		}
		if err := db.UpsertAgentWorkspace(ws); err != nil {
			slog.Warn("status-bar: failed to upsert agent_workspace", "error", err, "module", "hooks")
			ok = false
		}
	}

	if w.Owned != "" && w.Derived.HasContextData {
		// The stored window stays the model's REAL one; the stored
		// PERCENTAGE is the re-based one. See renderDerived.
		if err := db.UpdateContextSnapshot(w.Owned, float64(w.Derived.CtxPct),
			w.Derived.TokensIn, w.Derived.TokensOut, w.Derived.RawWindow); err != nil {
			slog.Warn("status-bar: failed to update context snapshot", "error", err, "module", "hooks")
			ok = false
		}
	}

	if w.Owned != "" {
		if err := db.UpdateSessionModel(w.Owned, w.Input.Model.DisplayName); err != nil {
			slog.Warn("status-bar: failed to update session model", "error", err, "module", "hooks")
			ok = false
		}
		// Gated on the environment-OBSERVED value rather than the resolved
		// one so a window read from the row is not written straight back.
		if w.Derived.EnvPinnedWindow > 0 {
			if err := db.UpdateSessionAutoCompactWindow(w.Owned,
				strconv.FormatInt(w.Derived.EnvPinnedWindow, 10)); err != nil {
				slog.Warn("status-bar: failed to update session auto-compact window", "error", err, "module", "hooks")
				ok = false
			}
		}
		if err := db.UpdateSessionModelID(w.Owned, w.Input.Model.ID); err != nil {
			slog.Warn("status-bar: failed to update session model id", "error", err, "module", "hooks")
			ok = false
		}
		if err := db.UpdateSessionEffort(w.Owned, w.Input.Effort.Level); err != nil {
			slog.Warn("status-bar: failed to update session effort", "error", err, "module", "hooks")
			ok = false
		}
	}

	// Persist the VERBATIM statusline payload (latest snapshot, one
	// column, overwritten each render) so the full rate-limit picture can
	// be inspected off the database — including buckets StatusLineInput
	// does not name yet (Go drops unknown JSON keys). Gated on rate_limits
	// being present: those renders carry the data we're after, and
	// skipping the empty start-of-turn renders keeps a hollow payload from
	// clobbering a good snapshot. It doubles as the last usage reading taken
	// from this session, hence UsageOwed.
	if w.Input.RateLimits != nil && w.Owned != "" && !w.UsageOwed {
		if err := db.UpdateStatuslineSnapshot(w.Owned, string(w.Payload)); err != nil {
			slog.Warn("status-bar: failed to update statusline snapshot", "error", err, "module", "hooks")
			ok = false
		}
	}
	return ok
}

// applyCostWrite records the session's cost, real or hypothetical.
//
// It is separate from the rest of the write set, and runs after them,
// because it is the ONE write whose target column depends on the
// usage-cache read: a render carrying no rate-limit buckets of its own
// only learns it is on a subscription plan from the fallback. The inline
// code had exactly this shape — every other write, then the usage read,
// then cost. Preserve that dependency explicitly: folding cost into the
// other writes would either classify it before the cache verdict exists or
// make every unrelated write wait on a read it does not need.
func applyCostWrite(w renderWrites, hasLimits bool) (ok bool) {
	if w.Owned == "" || w.Input.Cost.TotalCostUSD <= 0 {
		return true
	}
	if hasLimits {
		// Subscription plan: the figure is what this WOULD have cost
		// per-token, kept for the dashboard's WHAT-IF view.
		if err := db.UpdateSessionVirtualCost(w.Owned, w.Input.Cost.TotalCostUSD); err != nil {
			slog.Warn("status-bar: failed to update session virtual cost", "error", err, "module", "hooks")
			return false
		}
		return true
	}
	if err := db.UpdateSessionCost(w.Owned, w.Input.Cost.TotalCostUSD); err != nil {
		slog.Warn("status-bar: failed to update session cost", "error", err, "module", "hooks")
		return false
	}
	return true
}

// updateUsageCacheFromRender publishes this render's rate-limit buckets
// into the shared usage cache, so other sessions and the dashboard see
// fresh figures without an API call.
//
// It is separate from applyRenderWrites, and called BEFORE the usage
// read, because that is the order the inline code had: a render that
// carries a rate_limits block writes the cache, and only then does the
// fallback read it. Folding it in with the other writes would invert
// that, and a render with a present-but-empty block would then render
// against a cache one write staler than it used to.
//
// Callers decide first whether the limits are news; see usage_reading.go. It
// reports whether both the cache and the history were saved.
func updateUsageCacheFromRender(input StatusLineInput) (ok bool) {
	rl := input.RateLimits
	if rl == nil {
		return true
	}
	var fh, sd, sds *usageapi.CachedBucket
	if rl.FiveHour != nil {
		fh = &usageapi.CachedBucket{Pct: rl.FiveHour.UsedPercentage, ResetsAt: time.Unix(rl.FiveHour.ResetsAt, 0)}
	}
	if rl.SevenDay != nil {
		sd = &usageapi.CachedBucket{Pct: rl.SevenDay.UsedPercentage, ResetsAt: time.Unix(rl.SevenDay.ResetsAt, 0)}
	}
	if rl.SevenDaySonnet != nil {
		sds = &usageapi.CachedBucket{Pct: rl.SevenDaySonnet.UsedPercentage, ResetsAt: time.Unix(rl.SevenDaySonnet.ResetsAt, 0)}
	}
	return usageapi.UpdateFromStatusLine(fh, sd, sds)
}

// temporarySandboxOff reports the reversible sandbox override for the
// agent behind a conversation generation. It is the boolean behind the
// ⚠ SB-OFF badge; the badge text itself is rendered pane-side so the
// brokered response carries a fact rather than terminal escapes.
func temporarySandboxOff(convID string) bool {
	agentID, err := db.AgentIDForConv(strings.TrimSpace(convID))
	if err != nil || agentID == "" {
		return false
	}
	_, active, err := db.TemporaryHarnessBuiltinModeForAgent(agentID)
	return err == nil && active
}

// renderAgentLabel is the agent label a render shows, for a render that owns
// its session (owned is the attribution gate's verdict): a foreign
// conversation running under an agent's session is not that agent.
func renderAgentLabel(owned string) grouplabel.Label {
	if owned == "" {
		return grouplabel.Label{}
	}
	label, _ := grouplabel.ForSession(owned)
	return label
}

// tokensAreCurrentContext reports whether a Claude Code version's
// total_input_tokens is the last API response's context (2.1.132 on) rather
// than a cumulative session total. An absent or unparseable version is taken
// as current: every release that matters now sends one.
func tokensAreCurrentContext(version string) bool {
	parts := strings.SplitN(strings.TrimSpace(version), ".", 3)
	if len(parts) != 3 {
		return true
	}
	want := [3]int{2, 1, 132}
	for i, p := range parts {
		// Tolerate a suffix such as "132-beta" or "132 (Claude Code)".
		end := 0
		for end < len(p) && p[end] >= '0' && p[end] <= '9' {
			end++
		}
		n, err := strconv.Atoi(p[:end])
		if err != nil {
			return true
		}
		if n != want[i] {
			return n > want[i]
		}
	}
	return true
}
