package agentd

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// Bulk window-focus endpoint for the dashboard. One POST route,
// /api/agent-windows, behind the same cookie + Origin pin as every
// other /api mutation. It is purely a DESKTOP-WINDOW concern: it
// raises, opens or dismisses the terminal windows of a set of agents.
// It NEVER stops, kills or detaches an agent PROCESS — every agent
// keeps running untouched; only the windows move.
//
// Two directions, picked by the request body:
//   - "focus"   — raise the OS terminal window attached to each agent's
//                 tmux session, opening a fresh window when none is open
//                 (unless focus.raise_only is configured, in which case
//                 it raises an existing window only and is a no-op for a
//                 windowless agent — use the explicit "open window"
//                 action then). The same per-agent call POST
//                 /api/jump/{conv} makes, applied in bulk.
//   - "unfocus" — detach every tmux client from each agent's session,
//                 so the windows go away and the desktop is
//                 decluttered. The agent process keeps running; the
//                 window can be brought back at any time with focus.
//
// unfocus is detach-only — it runs `tmux detach-client`, never a
// window-close. tmux clients are per-tty, so detaching is per window
// OR per tab: a sibling tab and the window frame are never touched. A
// terminal that tclaude spawned (the focus button / auto-focus open a
// window or tab whose sole command is `tclaude session attach`) exits
// and closes ITSELF once detach ends that attach process — and only
// that one tab/window. A shell the human attached by hand just returns
// to its prompt. We deliberately do not hunt down the OS window and
// close it: that would be the heavy-handed thing that closes a whole
// multi-tab window.
//
// Two scopes, picked the same way as the shutdown / power-on buttons:
//   - {"scope":"group","group":"<name>"} — the members of one group.
//   - {"scope":"all"}                    — every active agent on the
//     dashboard roster (db.ListActiveAgents): grouped and ungrouped
//     alike.
//
// The dashboard's selection modal narrows the set further: an optional
// "convs" list is the explicit subset the human ticked (by role, by
// agent, by filter — all selected by default). When "convs" is absent
// the whole scope is acted on — the select-all default, and the
// pure-scope path the flow test drives. A "convs" entry outside the
// resolved scope is dropped, so the group modal can never reach an
// agent outside its group.
//
// Permission: this endpoint follows the same gate as the per-agent
// focus endpoint (handleDashboardJumpAPI) and the shutdown / power-on
// endpoints — the dashboard cookie + Origin pin IS the human-consent
// layer. Focusing a window is a human-desktop operation with no /v1
// twin and no permission slug, so there is no shared permission-checked
// handler to funnel through (the asDashboardHumanPeer pattern from
// commit 6a1ade5 applies only where such a /v1 handler exists). This
// is the consistent pattern, not a divergent one.

// Per-agent outcome strings. Stable wire values — the dashboard reads
// them back into the result toast.
const (
	windowFocused  = "focused"   // focus dispatched (raised, or opened a window unless raise_only)
	windowDetached = "detached"  // unfocus detached >=1 tmux client (window dismissed)
	windowNoWindow = "no_window" // unfocus ran but the agent had no window open — a no-op
	windowFailed   = "failed"    // the underlying tmux op errored
)

// agentWindowOutcome is the per-agent result of one window op.
type agentWindowOutcome struct {
	// AgentID is the targeted agent's stable actor key — the canonical ID
	// the dashboard/CLI leads with; ConvID is the live generation behind
	// it (kept as the snapshot/hover). "" when the conv is not a known
	// agent.
	AgentID string `json:"agent_id,omitempty"`
	ConvID  string `json:"conv_id"`
	Title   string `json:"title,omitempty"`
	Outcome string `json:"outcome"`          // focused | detached | no_window | failed
	Detail  string `json:"detail,omitempty"` // human-readable note (window count / error)
}

// agentWindowsResp is the wire shape returned by /api/agent-windows.
// Agents is always non-nil so the dashboard can iterate it
// unconditionally.
type agentWindowsResp struct {
	Direction string               `json:"direction"`
	Scope     string               `json:"scope"`
	Group     string               `json:"group,omitempty"`
	Targeted  int                  `json:"targeted"`
	Focused   int                  `json:"focused"`
	Detached  int                  `json:"detached"`
	NoWindow  int                  `json:"no_window"`
	Failed    int                  `json:"failed"`
	Agents    []agentWindowOutcome `json:"agents"`
}

// focusAgentWindow raises — or, when none is open, opens — the OS
// terminal window attached to one agent's tmux session (raise-only, no
// open, when focus.raise_only is configured). It is the per-agent unit
// the bulk endpoint dispatches for direction "focus", the same call POST
// /api/jump/{conv} makes for a single agent.
//
// Seam: production focuses for real via
// session.TryFocusAttachedSessionWithID (per-platform: AppleScript /
// wmctrl / PowerShell); flow tests swap in a recorder. The OS-window
// effect is not unit-testable — tests assert the dispatch set instead.
// Mirrors the openTerminal seam in dir.go.
var focusAgentWindow = func(sess *db.SessionRow) {
	// Pass the session ID explicitly so the WSL focus path can match
	// "tclaude:<id>" titles — same reason handleDashboardJumpAPI does.
	session.TryFocusAttachedSessionWithID(sess.TmuxSession, sess.ID)
}

// detachAgentWindows detaches every tmux client attached to one
// agent's session — the agent PROCESS keeps running untouched; only
// the terminal windows go away. Returns the number of clients
// detached (0 when the agent had no window open — a clean no-op).
// The per-agent unit dispatched for direction "unfocus".
//
// Seam, same rationale as focusAgentWindow.
var detachAgentWindows = func(sess *db.SessionRow) (int, error) {
	return session.DetachSessionClients(sess.TmuxSession)
}

// windowTarget pairs a selected conv with its resolved live tmux session
// — the row a per-agent window op (focus / unfocus / tile) acts on.
type windowTarget struct {
	convID string
	sess   *db.SessionRow
}

// Auto-tiling seams. After a bulk "focus" op, agentd optionally arranges
// the focused windows into a grid (config focus.tile.enabled). Like the
// focus/unfocus seams above, the OS-window effect is not unit-testable —
// so config resolution, the settle delay, and the per-platform dispatch
// are all package vars a flow test swaps to force tiling on and observe
// the dispatched spec set without a live desktop.

// tileConfigForFocus reports whether the post-focus tiling pass should run
// and, if so, the resolved layout options. Production reads config.json
// (config.Load returns a usable DefaultConfig even on error, so the
// resolvers are nil-safe); tests swap it to force tiling on.
var tileConfigForFocus = func() (bool, session.TileOptions) {
	cfg, _ := config.Load()
	if !cfg.TileOnFocus() {
		return false, session.TileOptions{}
	}
	gap, margin := cfg.ResolvedTileGeometry()
	return true, session.TileOptions{
		Layout: cfg.TileLayout(),
		Resize: cfg.TileResize(),
		Gap:    gap,
		Margin: margin,
	}
}

// tileAgentWindows dispatches the per-platform window arrangement. Seam:
// tests swap in a recorder and assert the spec set.
var tileAgentWindows = func(specs []session.TileSpec, opts session.TileOptions) {
	session.TileAgentWindows(specs, opts)
}

// Settle knobs for the post-focus tiling pass. Instead of sleeping a
// fixed delay, tileFocusedWindows POLLS tmux for each target session's
// attached client: a freshly-opened terminal registers its tmux client
// the moment its `tclaude session attach` runs, so "every target has a
// client" is the all-windows-are-up signal — and a pure-raise bulk focus
// (every window already open) passes the first poll and tiles
// immediately. tileSettleMaxWait caps the wait on a window that never
// comes up (open failed, focus.raise_only); tileSettleStableFor gives up
// early once the attached set has stopped growing — no more windows are
// coming, tile what's there. (Flow tests don't touch these knobs — they
// no-op the whole waitForFocusedWindows seam instead.)
var (
	tileSettlePollEvery = 150 * time.Millisecond
	tileSettleMaxWait   = 5 * time.Second
	tileSettleStableFor = 1200 * time.Millisecond
)

// tmuxSessionHasClient reports whether the tmux session has at least one
// attached client — i.e. its terminal window exists. Goes through the
// clcommon tmux seam like every other tmux call.
func tmuxSessionHasClient(tmuxSession string) bool {
	out, err := clcommon.TmuxOutput("list-clients", "-t", clcommon.ExactTarget(tmuxSession), "-F", clcommon.TmuxViewerTTYFormat)
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// waitForFocusedWindows blocks until every target session has an attached
// client, the attached set stops growing for tileSettleStableFor, or
// tileSettleMaxWait passes — whichever comes first. A package var seam:
// flow tests no-op it (the TmuxSim answers list-clients empty, which
// would otherwise hold every tiling flow test at the stability timeout).
var waitForFocusedWindows = func(targets []windowTarget) {
	start := time.Now()
	deadline := start.Add(tileSettleMaxWait)
	grew := start
	seen := 0
	for {
		n := 0
		for _, t := range targets {
			if tmuxSessionHasClient(t.sess.TmuxSession) {
				n++
			}
		}
		if n == len(targets) {
			return
		}
		now := time.Now()
		if n > seen {
			seen, grew = n, now
		}
		// The stable-set cutoff only applies once at least one window has
		// attached: an all-fresh open whose terminal app is cold-launching
		// can sit at zero past tileSettleStableFor and still come up —
		// give that case the full deadline.
		if !now.Before(deadline) || (n > 0 && now.Sub(grew) >= tileSettleStableFor) {
			slog.Debug("tiling: gave up waiting for windows to come up",
				"attached", n, "targets", len(targets), "waited", now.Sub(start), "module", "tile")
			return
		}
		time.Sleep(tileSettlePollEvery)
	}
}

// tileFocusedWindows runs the opt-in auto-tiling pass after a bulk focus.
// It no-ops unless more than one window was focused AND config
// focus.tile.enabled is set, then arranges that set into the configured
// layout. Windows are tiled in a deterministic order (by conv id) so the
// grid placement is stable across runs and the flow test can assert the
// dispatched spec set.
func tileFocusedWindows(alive []windowTarget) {
	if len(alive) < 2 {
		return // nothing to tile — a single window would just be maximised
	}
	enabled, opts := tileConfigForFocus()
	if !enabled {
		return
	}
	sorted := append([]windowTarget(nil), alive...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].convID < sorted[j].convID })
	specs := make([]session.TileSpec, 0, len(sorted))
	for _, t := range sorted {
		specs = append(specs, session.TileSpec{TmuxSession: t.sess.TmuxSession, SessionID: t.sess.ID})
	}
	waitForFocusedWindows(sorted)
	tileAgentWindows(specs, opts)
}

// handleAgentWindows is the cookie-auth endpoint behind the
// dashboard's group-level and whole-dashboard window focus/unfocus
// triggers. Body:
//
//	POST /api/agent-windows
//	  {"direction":"focus"|"unfocus",
//	   "scope":"group","group":"<name>"}   — one group's agents
//	  {"direction":"focus"|"unfocus","scope":"all"} — every active agent
//	  optional: "convs": ["<conv-id>", …]  — the modal's explicit
//	                                         selection; absent → all in
//	                                         scope (select-all default)
//
// Window-only: it never stops an agent process. See the file comment.
func handleAgentWindows(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Direction string   `json:"direction"`
		Scope     string   `json:"scope"`
		Group     string   `json:"group"`
		Convs     []string `json:"convs"`
	}
	// Cap the body: selectWindowTargets now resolves each "convs" entry
	// through resolveCleanupConv — a DB lookup, and a ~/.claude/projects
	// rescan on a non-agt_ miss — so an unbounded selector list would
	// amplify one POST into many filesystem walks. 64 KiB matches the
	// group-retire route's cap; a realistic selection is tiny.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}

	direction := strings.TrimSpace(body.Direction)
	switch direction {
	case "focus", "unfocus":
	default:
		http.Error(w, "invalid direction "+strconv.Quote(direction)+
			` (expected "focus" or "unfocus")`, http.StatusBadRequest)
		return
	}

	scope := strings.TrimSpace(body.Scope)
	groupName := ""
	var universe []string
	switch scope {
	case "group":
		groupName = strings.TrimSpace(body.Group)
		if groupName == "" {
			http.Error(w, `scope "group" requires a non-empty "group" name`, http.StatusBadRequest)
			return
		}
		g, err := db.GetAgentGroupByName(groupName)
		if err != nil {
			http.Error(w, "group lookup: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if g == nil {
			http.Error(w, "no such group "+groupName, http.StatusNotFound)
			return
		}
		members, err := db.ListAgentGroupMembers(g.ID)
		if err != nil {
			http.Error(w, "list members: "+err.Error(), http.StatusInternalServerError)
			return
		}
		for _, m := range members {
			universe = append(universe, m.ConvID)
		}
	case "all":
		agents, err := db.ListActiveAgents()
		if err != nil {
			http.Error(w, "list agents: "+err.Error(), http.StatusInternalServerError)
			return
		}
		for _, a := range agents {
			universe = append(universe, a.CurrentConvID)
		}
	default:
		http.Error(w, "invalid scope "+strconv.Quote(scope)+
			` (expected "group" or "all")`, http.StatusBadRequest)
		return
	}

	resp := runWindowOp(direction, scope, groupName, universe, body.Convs)
	writeJSON(w, http.StatusOK, resp)
}

// runWindowOp applies one window direction (focus|unfocus) to the agents
// in `universe`, narrowed by the modal's explicit `convs` selection
// (empty → the whole universe). It resolves each selected conv to its
// live tmux session, dispatches the per-agent op in parallel, and folds
// the per-agent outcomes into the summary the dashboard renders.
//
// Pure over its inputs and the two per-agent seams. The dashboard HTTP
// handler calls it after parsing/validating the request; the tray's
// "Unfocus all agents" item calls it via unfocusAllAgentWindows without
// an HTTP round-trip, since the tray runs inside agentd.
func runWindowOp(direction, scope, group string, universe, convs []string) agentWindowsResp {
	// Narrow the scope to the modal's explicit selection when one is
	// provided; an entry outside the resolved universe is dropped.
	targets := selectWindowTargets(universe, convs)

	// Resolve each selected conv to its live tmux session. Offline
	// agents have neither a session to focus nor a window to detach, so
	// they drop out here with no outcome row — same collection rule as
	// the shutdown buttons.
	var alive []windowTarget
	for _, convID := range targets {
		if sess := pickAliveSession(convID); sess != nil {
			alive = append(alive, windowTarget{convID: convID, sess: sess})
		}
	}

	// Apply the op to every agent in PARALLEL so one slow tmux call
	// can't delay the rest — the shared bulk fan-out every other
	// multi-agent op goes through. Unbounded (limit = the cohort) because a
	// window op is a single short tmux call per agent, and the whole point
	// is that the human's focus/unfocus lands at once.
	outcomes := make([]agentWindowOutcome, len(alive))
	forEachAgentConcurrently(alive, len(alive), func(i int, t windowTarget) {
		outcomes[i] = applyWindowOp(direction, t.convID, t.sess)
	})

	// Follow a bulk focus with the opt-in auto-tiling pass (no-op when
	// disabled or when only one window was focused). It runs in the
	// BACKGROUND: the pass polls until the focused windows have come up
	// and then reads + moves them (window scripting), none of which the
	// focus response needs to wait on. unfocus never tiles. Drained by
	// WaitForBackgroundForTest so flow tests observe it.
	if direction == "focus" {
		goBackground(func() { tileFocusedWindows(alive) })
	}

	// Deterministic order so the dashboard list (and the flow test)
	// don't depend on goroutine scheduling.
	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].ConvID < outcomes[j].ConvID })

	resp := agentWindowsResp{
		Direction: direction,
		Scope:     scope,
		Group:     group,
		Targeted:  len(outcomes),
		Agents:    outcomes,
	}
	for _, o := range outcomes {
		switch o.Outcome {
		case windowFocused:
			resp.Focused++
		case windowDetached:
			resp.Detached++
		case windowNoWindow:
			resp.NoWindow++
		default:
			resp.Failed++
		}
	}
	return resp
}

// unfocusAllAgentWindows detaches the terminal windows of every active
// agent on the dashboard roster — the in-process twin of POST
// /api/agent-windows with {"direction":"unfocus","scope":"all"}. The
// tray's "Unfocus all agents" item calls it directly: the tray runs
// inside agentd, so it needs no socket round-trip. Window-only — no
// agent process is stopped, and every detached window can be brought
// back with focus. Returns the per-agent outcome summary, or an error
// when the active-agent roster can't be read.
func unfocusAllAgentWindows() (agentWindowsResp, error) {
	agents, err := db.ListActiveAgents()
	if err != nil {
		return agentWindowsResp{}, err
	}
	universe := make([]string, 0, len(agents))
	for _, a := range agents {
		universe = append(universe, a.CurrentConvID)
	}
	return runWindowOp("unfocus", "all", "", universe, nil), nil
}

// selectWindowTargets resolves the set of conv-ids the bulk op acts
// on: the scope `universe`, optionally narrowed to `convs`. An empty
// `convs` returns the whole universe (the select-all default).
// Otherwise the result is the intersection — a `convs` entry outside
// the universe is ignored, so the group modal cannot be used to reach
// an agent outside its group. Always de-duplicated.
//
// Each `convs` selector is canonicalised through resolveCleanupConv
// first: the dashboard now submits agent_ids (the conv_id phase-out),
// and resolveCleanupConv maps an agt_ id (or a conv-id) to the conv-id
// the universe is keyed on — with a UUID-shape fallback so a raw
// conv/UUID id still works when nothing resolves it (the same
// defensive posture the cleanup + retire bulk paths use). The
// universe-membership check below still bounds the result to the scope,
// so accepting agent_ids never widens reach beyond the group.
func selectWindowTargets(universe, convs []string) []string {
	inUniverse := make(map[string]bool, len(universe))
	for _, id := range universe {
		if id != "" {
			inUniverse[id] = true
		}
	}
	seen := make(map[string]bool, len(universe))
	out := []string{}
	keep := func(id string) {
		if id == "" || seen[id] || !inUniverse[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(convs) == 0 {
		for _, id := range universe {
			keep(id)
		}
		return out
	}
	for _, id := range convs {
		if convID, ok := resolveCleanupConv(id); ok {
			keep(convID)
		}
	}
	return out
}

// applyWindowOp runs one direction's per-agent window op and maps it
// to an outcome. focus is best-effort (TryFocusAttachedSession logs
// but never errors, exactly like the per-agent jump endpoint);
// unfocus reports how many windows it dismissed.
func applyWindowOp(direction, convID string, sess *db.SessionRow) agentWindowOutcome {
	out := agentWindowOutcome{AgentID: peerAgentID(convID), ConvID: convID, Title: agentwire.FreshTitle(convID)}
	if direction == "focus" {
		focusAgentWindow(sess)
		out.Outcome = windowFocused
		return out
	}
	// unfocus — detach every tmux client; the agent process is untouched.
	n, err := detachAgentWindows(sess)
	switch {
	case err != nil:
		out.Outcome = windowFailed
		out.Detail = "detach failed: " + err.Error()
	case n == 0:
		out.Outcome = windowNoWindow
		out.Detail = "no window was open"
	case n == 1:
		out.Outcome = windowDetached
		out.Detail = "1 window detached"
	default:
		out.Outcome = windowDetached
		out.Detail = strconv.Itoa(n) + " windows detached"
	}
	return out
}
