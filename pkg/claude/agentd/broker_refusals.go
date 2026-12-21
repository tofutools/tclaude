package agentd

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// --- brokered-request refusals, recorded for the dashboard (TCL-761) ---
//
// A `tclaude-layer` agent reaches the conversation database only through
// the brokered endpoints. When the daemon refuses one of those requests
// the agent loses that telemetry — and in the pathological case it loses
// ALL of it, for its whole life, silently: status, ledgers, directory
// tracking and the context snapshot never update. The shipped mitigation
// was an ERROR in the agent's own log, which is detection for somebody
// already reading logs, not surfacing.
//
// This records refusals so the dashboard can show the condition. Two
// properties are load-bearing, both operator rulings:
//
//  1. NO ROW IS BADGED FROM A CALLER'S ASSERTION. A refused request
//     carries a claimed_session_id, and it is tempting to attribute the
//     refusal to the row it names — that IS the starved agent. It is also
//     a string the caller chose, and the entire reason the request was
//     refused is that we do not trust it. Badging from it would let any
//     wrapped agent paint a warning on a PEER's row. The dashboard is how
//     the operator decides where to look, so a false signal there is not
//     merely cosmetic.
//
//     The two refusal cases are therefore asymmetric:
//     - CLAIM MISMATCH: identity DID resolve. The row is the daemon's own
//     conclusion, so the refusal is attributed to it: the row is badged
//     and the notice names the agent. This is also the common
//     misconfiguration, so making it directly visible is the point.
//     - UNPLACEABLE: no row resolved, so there is nothing trustworthy to
//     attribute to. No row is badged.
//
//     Operator ruling, Dec 2026 (revising the original "counted only" for
//     unplaceable refusals): the machine-level notice MAY name the agent a
//     refusal CLAIMED, labelled "(claimed, unverified)", with the daemon's
//     own reason. A count alone left the operator with only a pid to chase
//     for the one case that is real lost telemetry — a harness running
//     outside its tclaude pane, whose only link to an agent is its claim.
//     A forger can therefore put a name in the notice text, but only
//     labelled unverified, and still never badge a peer's row
//     (brokerRefusalSubject).
//
//  2. A refusal stops counting once the agent that made it is gone. The
//     recorder notes the tmux session that owns the refusal and counts it
//     only while tmux still lists that session with a live pane. When an
//     agent is retired or deleted its session goes away and nothing is
//     being lost any more; keeping the warning up for the rest of the
//     window would send the operator looking for an agent that no longer
//     exists. A refusal whose owner could not be determined keeps counting
//     for the window. See brokerCallerOwner for how the owner is found —
//     deliberately without matching process names, which differ per
//     harness and change with every harness version.
//
//  3. State is in memory and resets with the daemon, like the rate
//     limiter's. These are operator hints, not an audit trail; persisting
//     them would put database writes on the failure path of the very
//     mechanism that exists because the database is unreachable.

// brokerRefusalWindow is how long a refusal keeps counting towards the
// visible condition. Long enough to survive an idle agent's quiet
// stretch, short enough that a condition an operator has fixed stops
// being shown without needing a daemon restart.
//
// The dashboard notice names this figure in prose ("in the last 15
// minutes", groups-island.js) because a count with no window is not
// interpretable. Change one, change the other.
const brokerRefusalWindow = 15 * time.Minute

// brokerRefusalPruneEvery bounds how often the recorder sweeps expired
// entries. Refusals are rare by construction, so this only guards
// against a pathological caller growing the map without bound.
const brokerRefusalPruneEvery = 256

// brokerRefusalLogInterval throttles the log line a refusal produces. A
// statusline renders several times a second, so an agent whose every
// callback is refused would otherwise write a WARN per render for the rest
// of its life — the same reasoning as brokerLimitLogInterval. The first
// refusal of a run is always logged; later ones within the interval are
// counted and reported as `suppressed` on the next line.
const brokerRefusalLogInterval = 10 * time.Second

type brokerRefusal struct {
	Count  int
	First  time.Time
	Last   time.Time
	Reason string
	// lastLogAt and suppressed drive the per-run log throttle. They are not
	// exposed on the dashboard; the copy forSession hands out carries them
	// only because it is a whole-struct copy.
	lastLogAt  time.Time
	suppressed int
	// owners counts this entry's refusals per owning tmux session ("" when
	// no owner could be determined). Only refusals whose owner is still
	// live are shown; see liveCount.
	owners map[string]int
}

// brokerRefusalCause classifies why a refused caller failed its proof, so
// the dashboard can say it in words. It is the daemon's own observation.
type brokerRefusalCause string

const (
	// refusalCauseOutsidePane: the caller lives, but its ancestry never
	// meets the claimed agent's pane: the harness runs somewhere else, e.g.
	// a conversation resumed in a plain terminal.
	refusalCauseOutsidePane brokerRefusalCause = "outside_pane"
	// refusalCausePaneGone: the claimed agent's pane is gone or dead.
	refusalCausePaneGone brokerRefusalCause = "pane_gone"
	// refusalCauseStaleLaunch: the pane belongs to a newer launch than the
	// caller's session row.
	refusalCauseStaleLaunch brokerRefusalCause = "stale_launch"
	// refusalCauseClaimMismatch: identity resolved, to a different row than
	// the one the caller claimed.
	refusalCauseClaimMismatch brokerRefusalCause = "claim_mismatch"
	// refusalCauseOmittedClaim: a layer caller sent no session claim.
	refusalCauseOmittedClaim brokerRefusalCause = "omitted_claim"
	// refusalCauseUnplaced: nothing placed the caller on any row.
	refusalCauseUnplaced brokerRefusalCause = "unplaced"
	// refusalCauseOther: a proof failure with no finer class; the detail
	// says what.
	refusalCauseOther brokerRefusalCause = "other"
)

// brokerRefusalSubject is the agent a refusal is about, as far as it can be
// said. Verified means the DAEMON resolved it (its own ancestry walk);
// otherwise it is the row the caller claimed, which the dashboard shows
// only labelled unverified and never badges (operator ruling, see the
// TCL-761 rationale above).
type brokerRefusalSubject struct {
	Conv     string
	Harness  string
	Verified bool
}

// brokerRefusalRecentMax bounds the recent-refusal list the dashboard
// notice details. Refusals are rare; the list is a pointer, not a log.
const brokerRefusalRecentMax = 20

// brokerRefusalEntry is one counted refusal, for the notice's details.
type brokerRefusalEntry struct {
	At        time.Time
	Endpoint  string
	Event     string
	CallerPID int
	Cause     brokerRefusalCause
	Detail    string
	Subject   brokerRefusalSubject
	owner     string
}

// noteOwnerLocked records one refusal against the session that owns it.
func (e *brokerRefusal) noteOwnerLocked(owner string) {
	if e.owners == nil {
		e.owners = map[string]int{}
	}
	e.owners[owner]++
}

// hasOwnersLocked reports whether any refusal of e has a known owner, i.e.
// whether liveCount needs the pane table at all.
func (e *brokerRefusal) hasOwnersLocked() bool {
	for owner := range e.owners {
		if owner != "" {
			return true
		}
	}
	return false
}

// liveCount is Count minus the refusals whose owning tmux session is gone
// or whose pane is dead in panes. An unknown owner ("") is assumed live, and
// so is every owner when panes is nil (tmux could not be read): a failed
// read must not hide a real condition.
func (e *brokerRefusal) liveCount(panes map[string]brokerPaneEntry) int {
	n := e.Count
	if panes == nil {
		return n
	}
	for owner, c := range e.owners {
		if !brokerOwnerLive(owner, panes) {
			n -= c
		}
	}
	return n
}

// brokerRefusalLogDecision is what a record call tells its caller about
// logging: whether to write a line now, and how many refusals of this run
// went unlogged since the previous line.
type brokerRefusalLogDecision struct {
	Log        bool
	Suppressed int
	// Count is the run's total so far, for the log line.
	Count int
}

// noteLogLocked applies the throttle to one entry and returns the decision.
func (e *brokerRefusal) noteLogLocked(now time.Time) brokerRefusalLogDecision {
	if !e.lastLogAt.IsZero() && now.Sub(e.lastLogAt) < brokerRefusalLogInterval {
		e.suppressed++
		return brokerRefusalLogDecision{Count: e.Count}
	}
	d := brokerRefusalLogDecision{Log: true, Suppressed: e.suppressed, Count: e.Count}
	e.lastLogAt = now
	e.suppressed = 0
	return d
}

type brokerRefusalRecorder struct {
	mu sync.Mutex
	// bySession is keyed by the DAEMON-RESOLVED session row id. Never by
	// anything the caller sent.
	bySession map[string]*brokerRefusal
	// unplaceable counts refusals with no row to attribute to. It is the
	// daemon-wide figure the dashboard counter shows.
	unplaceable brokerRefusal
	// recent is the last brokerRefusalRecentMax counted refusals, oldest
	// first, for the notice's agent name, reason and details.
	recent []brokerRefusalEntry
	// unplaceableByCaller drives the LOG throttle for unplaceable refusals,
	// keyed by the socket peer's pid — a kernel fact, not a caller string.
	// One shared bucket would let a chatty orphan's renders swallow the
	// first (and only) refusal of a different caller, and would make the
	// suppressed count on a line name one caller while counting another.
	// The pid is a log key only; it never contributes to attribution.
	unplaceableByCaller map[int]*brokerRefusal
	writes              int
	now                 func() time.Time
	// panes reads tmux's pane table for owner liveness. nil means the
	// shared broker pane cache (cachedBrokerPanes): one `list-panes -a` per
	// brokerPaneCacheTTL daemon-wide, shared with the identity proof.
	panes func() map[string]brokerPaneEntry
	// panesFailedAt backs off pane-table reads after a failed one, for
	// brokerPaneCacheTTL. The shared cache keeps no record of a failure, so
	// without this a wedged tmux would cost every refusal and every
	// dashboard poll a fresh list-panes of up to the tmux timeout.
	// panesLoading/panesDone single-flight the read here too: callers
	// queued behind a hanging read would otherwise each become the next
	// loader of the shared cache once it fails. Guarded by panesMu, never
	// by mu.
	// dismissedAt is when the operator last dismissed the machine-level
	// notice. counts() reports nothing until a refusal newer than it
	// arrives, so a dismissal silences the instance on screen without
	// hiding a later one. Per-row badges are unaffected. Guarded by mu.
	dismissedAt time.Time

	panesMu       sync.Mutex
	panesFailedAt time.Time
	panesLoading  bool
	panesDone     chan struct{}
}

var brokerRefusals = newBrokerRefusalRecorder(nil)

func newBrokerRefusalRecorder(now func() time.Time) *brokerRefusalRecorder {
	return &brokerRefusalRecorder{
		bySession:           map[string]*brokerRefusal{},
		unplaceableByCaller: map[int]*brokerRefusal{},
		now:                 now,
	}
}

func (r *brokerRefusalRecorder) paneTable() map[string]brokerPaneEntry {
	for {
		r.panesMu.Lock()
		if !r.panesFailedAt.IsZero() && time.Since(r.panesFailedAt) < brokerPaneCacheTTL {
			r.panesMu.Unlock()
			return nil
		}
		if r.panesLoading {
			done := r.panesDone
			r.panesMu.Unlock()
			<-done
			// Re-check: a failed read puts every waiter into backoff; a
			// successful one left a fresh shared cache to read cheaply.
			continue
		}
		r.panesLoading = true
		r.panesDone = make(chan struct{})
		done := r.panesDone
		r.panesMu.Unlock()
		return r.loadPaneTable(done)
	}
}

// loadPaneTable runs the single-flighted read and releases its waiters,
// even if the read panics, so no later caller blocks on done forever.
func (r *brokerRefusalRecorder) loadPaneTable(done chan struct{}) (table map[string]brokerPaneEntry) {
	defer func() {
		r.panesMu.Lock()
		if table == nil {
			r.panesFailedAt = time.Now()
		}
		r.panesLoading = false
		close(done)
		r.panesMu.Unlock()
	}()
	read := cachedBrokerPanes
	if r.panes != nil {
		read = r.panes
	}
	return read()
}

// refusalOwner resolves ctx's owner, reading the pane table only when the
// answer can depend on it: with neither a process table to walk nor a
// claim to fall back on, the owner is unknown whatever tmux says. The
// pre-identity rate-limit refusals take that path on purpose — they exist
// to shed a flood cheaply and must not cost a tmux read.
//
// The owner carries the launch generation of the session's pane at record
// time (brokerOwnerKey), so a refusal ends with the LAUNCH that made it: an
// agent restarted under the same tmux session name does not bring back the
// refusals of the launch before. Without it, a stop hid a refusal (session
// gone) and the next start revived it, so the notice appeared on every
// start of an agent that had refused anything at its previous shutdown.
func (r *brokerRefusalRecorder) refusalOwner(ctx brokerRefusalContext) string {
	if ctx.procs == nil && ctx.claimedTmux == "" {
		return ""
	}
	panes := r.paneTable()
	owner := brokerCallerOwner(ctx.procs, panes, ctx.CallerPID, ctx.claimedTmux)
	if owner != "" && owner == ctx.claimedTmux {
		// The proof probed this session directly: trust that over the
		// shared cache, which can be a launch behind right after a restart.
		switch {
		case ctx.claimedPaneGone:
			return owner + "\x1f" + brokerOwnerGoneGeneration
		case ctx.claimedPaneGen != "":
			return owner + "\x1f" + ctx.claimedPaneGen
		}
	}
	return brokerOwnerKey(owner, panes)
}

// brokerOwnerGoneGeneration marks an owner whose session had no live pane
// when the refusal was recorded: that launch is already over, so the
// refusal never counts again, whatever later runs under the same name.
const brokerOwnerGoneGeneration = "\x00gone"

// brokerOwnerKey is an owner tmux session plus the launch generation of its
// pane at record time. An unreadable pane table leaves the generation empty,
// which falls back to the session name alone.
func brokerOwnerKey(owner string, panes map[string]brokerPaneEntry) string {
	if owner == "" || panes == nil {
		return owner
	}
	// Only a pane the (possibly stale) cache shows live stamps a generation;
	// absent or dead there may just be a launch the cache has not seen yet,
	// so that falls back to the session name rather than "gone".
	p, ok := panes[owner]
	if !ok || p.dead || p.generation == "" {
		return owner
	}
	return owner + "\x1f" + p.generation
}

// brokerOwnerLive reports whether the owner a refusal was recorded against is
// still the live launch: an unknown owner, or an unreadable pane table, is
// assumed live (a failed read must not hide a real condition).
func brokerOwnerLive(key string, panes map[string]brokerPaneEntry) bool {
	if key == "" || panes == nil {
		return true
	}
	name, gen, hasGen := strings.Cut(key, "\x1f")
	p, ok := panes[name]
	if !ok || p.dead {
		return false
	}
	return !hasGen || gen == p.generation
}

func (r *brokerRefusalRecorder) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// recordClaimMismatch attributes a refusal to the row the daemon itself
// resolved for the caller. sessionID must come from the ancestry walk.
func (r *brokerRefusalRecorder) recordClaimMismatch(sessionID, reason string) brokerRefusalLogDecision {
	return r.recordClaimMismatchOwned(sessionID, "", reason)
}

// recordClaimMismatchOwned is recordClaimMismatch with the tmux session
// that owns the refusal ("" when unknown); see brokerCallerOwner.
func (r *brokerRefusalRecorder) recordClaimMismatchOwned(sessionID, owner, reason string) brokerRefusalLogDecision {
	if sessionID == "" {
		return r.recordUnplaceableOwned(0, owner, reason)
	}
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()

	e := r.bySession[sessionID]
	if e == nil || now.Sub(e.Last) > brokerRefusalWindow {
		e = &brokerRefusal{First: now}
		r.bySession[sessionID] = e
	}
	e.Count++
	e.Last = now
	e.Reason = reason
	e.noteOwnerLocked(owner)

	r.writes++
	if r.writes%brokerRefusalPruneEvery == 0 {
		r.pruneLocked(now)
	}
	return e.noteLogLocked(now)
}

func (r *brokerRefusalRecorder) recordUnplaceable(reason string) brokerRefusalLogDecision {
	return r.recordUnplaceableFor(0, reason)
}

func (r *brokerRefusalRecorder) recordUnplaceableFor(callerPID int, reason string) brokerRefusalLogDecision {
	return r.recordUnplaceableOwned(callerPID, "", reason)
}

// recordUnplaceableOwned is recordUnplaceable with the caller pid the log
// throttle is keyed by, and the owning tmux session ("" when unknown). The
// dashboard counter stays daemon-wide; only the decision about writing a
// log line, and the counts that line carries, are per caller. callerPID 0
// (unknown) shares one bucket.
func (r *brokerRefusalRecorder) recordUnplaceableOwned(callerPID int, owner, reason string) brokerRefusalLogDecision {
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unplaceable.Count == 0 || now.Sub(r.unplaceable.Last) > brokerRefusalWindow {
		r.unplaceable = brokerRefusal{First: now}
	}
	r.unplaceable.Count++
	r.unplaceable.Last = now
	r.unplaceable.Reason = reason
	r.unplaceable.noteOwnerLocked(owner)

	if r.unplaceableByCaller == nil {
		r.unplaceableByCaller = map[int]*brokerRefusal{}
	}
	e := r.unplaceableByCaller[callerPID]
	if e == nil || now.Sub(e.Last) > brokerRefusalWindow {
		e = &brokerRefusal{First: now}
		r.unplaceableByCaller[callerPID] = e
	}
	e.Count++
	e.Last = now
	e.Reason = reason

	r.writes++
	if r.writes%brokerRefusalPruneEvery == 0 {
		r.pruneLocked(now)
	}
	return e.noteLogLocked(now)
}

// brokerClaimReason picks the reason for a refusal that fell through to a
// "no claim" branch. When the caller DID send a claim but the proof could
// not even load the claimed row (proofDetail set with layerClaim false —
// a database error, typically SQLITE_BUSY), saying the caller "omitted"
// its claim would send the operator to the wrong place: the badge text on
// the dashboard is this same string. The endpoint prefix is kept.
func brokerClaimReason(fallback, claimed, proofDetail string) string {
	if claimed == "" || proofDetail == "" {
		return fallback
	}
	prefix := fallback
	if i := strings.Index(fallback, ":"); i >= 0 {
		prefix = fallback[:i]
	}
	return prefix + ": claimed session could not be loaded to check the claim"
}

// brokerCallerGoneKey namespaces the caller-gone log throttle in the broker
// limiter's bucket map; the NUL prefix cannot collide with a session id.
const brokerCallerGoneKey = "\x00caller-gone"

// brokerClientTimeouts mirrors how long each brokered endpoint's client
// waits for the daemon: renderBrokerTimeout (pkg/claude/statusbar) and
// hookBrokerTimeout (pkg/claude/session). Change one, change the other.
var brokerClientTimeouts = map[string]time.Duration{
	"/v1/whoami/statusline": 3 * time.Second,
	"/v1/whoami/hook":       20 * time.Second,
}

// noteCallerGone logs a brokered request whose caller process had already
// exited, and deliberately records NO refusal: the badge and counter mean an
// agent's telemetry is stuck, and a lost callback the harness replaces with
// the next one is not that.
//
// Two things end a caller early, and the request's age tells them apart:
//
//   - The harness dropped it. Claude Code starts a statusline process per
//     redraw and abandons one still in flight when a newer redraw starts;
//     an agent exiting takes its last callbacks with it. The process is
//     gone within milliseconds of connecting, the daemon is not at fault,
//     and this is the common case — logged at INFO.
//   - The client timed out waiting for a slow daemon. The age is then at
//     least half the client's timeout, and that is worth a WARN
//     (alongside the slow-request WARN from brokerTiming).
//
// The age is measured from the connection's accept when known (it covers
// the identity middleware too), else from the handler's start. Throttled per
// resolved row (one bucket for unplaced callers) like the refusal line, and
// separately per level so frequent INFO lines cannot swallow a WARN.
func (r *brokerRefusalRecorder) noteCallerGone(ctx brokerRefusalContext) {
	now := r.clock()
	var ageAttrs []any
	var age time.Duration
	if !ctx.requestStartedAt.IsZero() {
		age = now.Sub(ctx.requestStartedAt)
		ageAttrs = append(ageAttrs, "request_age_ms", age.Milliseconds())
	}
	if !ctx.connAcceptedAt.IsZero() {
		age = now.Sub(ctx.connAcceptedAt)
		ageAttrs = append(ageAttrs, "conn_age_ms", age.Milliseconds())
	}
	timeout, ok := brokerClientTimeouts[ctx.Endpoint]
	warn := ok && age >= timeout/2

	key := brokerCallerGoneKey
	if warn {
		key += ":warn"
	}
	if ctx.Resolved != "" {
		key += ":row:" + ctx.Resolved
	}
	defaultBrokerLimiter.observe(key, 0)
	log, suppressed := defaultBrokerLimiter.shouldLogExcess(key)
	if !log {
		return
	}
	attrs := []any{
		"endpoint", ctx.Endpoint,
		"caller_pid", ctx.CallerPID,
		"resolved_session", ctx.Resolved,
		"claimed_session", auditClip(ctx.Claimed, brokerRefusalLogClip),
		"suppressed_since_last_log", suppressed - 1,
	}
	attrs = append(attrs, ageAttrs...)
	if ctx.Detail != "" {
		attrs = append(attrs, "detail", ctx.Detail)
	}
	if ctx.Event != "" {
		attrs = append(attrs, "event", auditClip(ctx.Event, brokerRefusalLogClip))
	}
	attrs = append(attrs, "module", "hooks")
	if warn {
		slog.Warn("broker: caller exited before the daemon handled its callback, after waiting at least half "+
			"its timeout; the daemon may be too slow. The client retries, so nothing is badged", attrs...)
		return
	}
	slog.Info("broker: caller exited before the daemon handled its callback "+
		"(typically a render superseded by the harness, or the agent exiting); "+
		"a later callback replaces it, so nothing is badged", attrs...)
}

// noteAbandonedStatusline logs, at info and without recording a refusal, a
// status-line command with no harness anywhere above it: the harness
// abandoned the render (Claude Code drops one in flight when a newer one is
// due) and the command lives on under init. The next render replaces it, so
// nothing the agent needs is lost.
func (r *brokerRefusalRecorder) noteAbandonedStatusline(ctx brokerRefusalContext) {
	slog.Info("broker: ignored a status-line render its harness had abandoned",
		"endpoint", ctx.Endpoint,
		"caller_pid", ctx.CallerPID,
		"claimed_session", auditClip(ctx.Claimed, brokerRefusalLogClip),
		"detail", ctx.Detail,
		"module", "hooks")
}

// noteOrphanedSessionEnd logs, at info and without recording a refusal, a
// SessionEnd hook whose caller had been orphaned out of its pane: the
// harness exited without waiting for its last hook. That happens on every
// soft exit (retire, stop), and the exit itself is recorded by the pane
// exit observer, so it is neither a starved agent nor worth a WARN.
func (r *brokerRefusalRecorder) noteOrphanedSessionEnd(ctx brokerRefusalContext) {
	slog.Info("broker: ignored a SessionEnd hook that arrived after its harness exited",
		"endpoint", ctx.Endpoint,
		"caller_pid", ctx.CallerPID,
		"claimed_session", auditClip(ctx.Claimed, brokerRefusalLogClip),
		"detail", ctx.Detail,
		"module", "hooks")
}

// brokerRefusalContext is what a refusal log line needs beyond the
// recorder's own decision. Every field is daemon-derived except Claimed,
// which is the caller's own string and labelled as such in the log.
type brokerRefusalContext struct {
	Endpoint  string
	CallerPID int
	// Resolved is the row the daemon's ancestry walk concluded, or "" when
	// nothing resolved. It is also the row the refusal was attributed to.
	Resolved string
	// Claimed is the session id the caller sent. Logged for correlation
	// only; it never selects the row the refusal is recorded against.
	Claimed string
	// Detail is the proof's own account of what was missing
	// (proveTclaudeLayerCallerDetailed), or "" when there is none.
	Detail string
	// Event is the hook event name, or "" for the statusline endpoint.
	Event string
	// Cause classifies the refusal and Subject names the agent it is
	// about, for the dashboard notice; see brokerRefusalSubject.
	Cause   brokerRefusalCause
	Subject brokerRefusalSubject
	// procs is the request's process-table view, used to find the pane
	// that owns the refusal. nil leaves the owner to the claim alone.
	procs *brokerProcTable
	// claimedTmux is the tmux session recorded on the CLAIMED row, or ""
	// when the claim loaded no row. Like Claimed it is caller-selected, so
	// it is only ever an owner for liveness; see brokerCallerOwner.
	claimedTmux string
	// connAcceptedAt is when the daemon accepted the caller's connection
	// and requestStartedAt when the handler began; zero when unknown. They
	// date a caller that vanished; see noteCallerGone.
	connAcceptedAt   time.Time
	requestStartedAt time.Time
	// claimedPaneGen and claimedPaneGone are what the identity proof's own
	// pane probe saw of the claimed session (fresh where the shared cache
	// may be up to brokerPaneCacheTTL stale). The owner is stamped from
	// them when the owner is that session; see refusalOwner.
	claimedPaneGen  string
	claimedPaneGone bool
	// rateLimited marks a refusal shed before identity was checked. It
	// counts, but has nothing to say about who or why, so it is kept out of
	// the notice's details rather than let a flood push named ones out.
	rateLimited bool
}

// brokerCallerOwnerMaxDepth bounds the ancestry walk in brokerCallerOwner.
const brokerCallerOwnerMaxDepth = 64

// brokerCallerOwner names the tmux session whose lifetime bounds a refusal:
// once tmux no longer lists it with a live pane, the agent behind the
// refusal is gone and the refusal stops counting. "" means unknown, which
// keeps counting for the window.
//
// Nothing here matches process names. A sandboxed Claude Code runs as its
// version string (e.g. "2.1.295"), every harness names itself differently,
// and versions change constantly; the identity proof stopped relying on
// names for the same reason. The facts used instead:
//
//  1. The nearest ancestor of the caller that tmux reports as a pane pid.
//     That is the agent's own pane, whatever runs inside it.
//  2. Failing that, the tmux session of the row the caller CLAIMED. This
//     is the teardown case: a retired agent's last SessionEnd hook arrives
//     after its tmux session was killed, so no live pane is in its
//     ancestry. The claim is caller-chosen, but here it can only decide
//     whether the caller's OWN refusal keeps counting — never which row is
//     badged — and a caller that wanted to hide could simply stay silent.
//     A live agent whose claim names a live session still counts.
//
// When tmux's pane table cannot be read, the walk has nothing to match and
// the claim alone decides. Returning "" there instead would make the owner
// unknown for good — the owner is fixed at record time, so a refusal noted
// during one failed list-panes would keep counting for the whole window even
// after tmux recovers and plainly no longer lists the claimed session. That
// is exactly the retire case: the last SessionEnd hook lands while the pane is
// being torn down. A nil table at count time still counts everything
// (liveCount), so this hides nothing while tmux stays unreadable.
//
// Cost: the walk reads the request's own process table, which the identity
// walk has already filled for these pids (on macOS from the shared ps
// snapshot), and the pane table is the shared list-panes cache the proof
// itself reads. It runs only on a refusal.
func brokerCallerOwner(t *brokerProcTable, panes map[string]brokerPaneEntry, callerPID int, claimedTmux string) string {
	if t != nil && panes != nil {
		byPID := make(map[int]string, len(panes))
		for name, p := range panes {
			if p.panePID > 1 {
				byPID[p.panePID] = name
			}
		}
		cur := callerPID
		for i := 0; cur > 1 && i < brokerCallerOwnerMaxDepth; i++ {
			if name, ok := byPID[cur]; ok {
				return name
			}
			cur = t.parent(cur)
		}
	}
	return claimedTmux
}

// refuseAttributed records a refusal against the daemon-resolved row AND
// writes the log line the dashboard notice promises ("the daemon log has
// the caller pid"). The record and the log are one call on purpose: every
// refusal branch used to record for the dashboard and then return silently,
// so the badge said something was wrong and nothing said what.
func (r *brokerRefusalRecorder) refuseAttributed(reason string, ctx brokerRefusalContext) {
	owner := r.refusalOwner(ctx)
	r.noteRecent(ctx, owner)
	r.logRefusal(r.recordClaimMismatchOwned(ctx.Resolved, owner, reason), reason, owner, ctx)
}

// refuseUnplaceable is refuseAttributed for a caller no row resolved for.
func (r *brokerRefusalRecorder) refuseUnplaceable(reason string, ctx brokerRefusalContext) {
	ctx.Resolved = ""
	owner := r.refusalOwner(ctx)
	r.noteRecent(ctx, owner)
	r.logRefusal(r.recordUnplaceableOwned(ctx.CallerPID, owner, reason), reason, owner, ctx)
}

// noteRecent appends one counted refusal to the recent list.
func (r *brokerRefusalRecorder) noteRecent(ctx brokerRefusalContext, owner string) {
	if ctx.rateLimited {
		return
	}
	cause := ctx.Cause
	if cause == "" {
		cause = refusalCauseOther
	}
	e := brokerRefusalEntry{
		At: r.clock(), Endpoint: ctx.Endpoint, Event: auditClip(ctx.Event, brokerRefusalLogClip),
		CallerPID: ctx.CallerPID, Cause: cause, Detail: ctx.Detail, Subject: ctx.Subject, owner: owner,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recent = append(r.recent, e)
	if over := len(r.recent) - brokerRefusalRecentMax; over > 0 {
		r.recent = append(r.recent[:0:0], r.recent[over:]...)
	}
}

// recentRefusals is the recent list as counts() would count it: inside the
// window, owner still live, newer than a dismissal. Newest first.
func (r *brokerRefusalRecorder) recentRefusals() []brokerRefusalEntry {
	now := r.clock()
	r.mu.Lock()
	needPanes := false
	for _, e := range r.recent {
		if e.owner != "" && now.Sub(e.At) <= brokerRefusalWindow {
			needPanes = true
			break
		}
	}
	r.mu.Unlock()
	var panes map[string]brokerPaneEntry
	if needPanes {
		panes = r.paneTable()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []brokerRefusalEntry{}
	for i := len(r.recent) - 1; i >= 0; i-- {
		e := r.recent[i]
		if now.Sub(e.At) > brokerRefusalWindow || (!r.dismissedAt.IsZero() && !e.At.After(r.dismissedAt)) {
			continue
		}
		if !brokerOwnerLive(e.owner, panes) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// brokerRefusalWords says a cause in plain words for the dashboard notice:
// the reason, with harness naming the agent's harness ("Claude Code"), and
// a hint at the fix.
func brokerRefusalWords(cause brokerRefusalCause, harness string) (reason, hint string) {
	switch cause {
	case refusalCauseOutsidePane:
		return "its " + harness + " is running outside its tclaude pane",
			"restart the agent from tclaude, or close the stray terminal"
	case refusalCausePaneGone:
		return "its tclaude pane is gone, but its " + harness + " is still sending",
			"stop the leftover " + harness + " process, or restart the agent"
	case refusalCauseStaleLaunch:
		return "its " + harness + " belongs to an earlier launch than its pane",
			"stop the leftover " + harness + " process"
	case refusalCauseClaimMismatch:
		return "its callbacks claim a different session than the one it runs in",
			"restart the agent from tclaude"
	case refusalCauseOmittedClaim:
		return "its callbacks carry no session claim",
			"restart the agent from tclaude"
	case refusalCauseUnplaced:
		return "agentd could not match its process to any agent",
			"the daemon log has the caller pid"
	}
	return "its callbacks failed agentd's identity check", "the daemon log has the caller pid and the detail"
}

func (r *brokerRefusalRecorder) logRefusal(d brokerRefusalLogDecision, reason, owner string, ctx brokerRefusalContext) {
	if !d.Log {
		return
	}
	attrs := []any{
		"endpoint", ctx.Endpoint,
		"caller_pid", ctx.CallerPID,
		"owner_tmux_session", owner,
		"reason", reason,
		"resolved_session", ctx.Resolved,
		"claimed_session", auditClip(ctx.Claimed, brokerRefusalLogClip),
		"refusals_in_window", d.Count,
		"suppressed_since_last_log", d.Suppressed,
		"window", brokerRefusalWindow.String(),
	}
	if ctx.Detail != "" {
		attrs = append(attrs, "detail", ctx.Detail)
	}
	if ctx.Event != "" {
		// Also caller-supplied (it is a field of the hook payload).
		attrs = append(attrs, "event", auditClip(ctx.Event, brokerRefusalLogClip))
	}
	attrs = append(attrs, "module", "hooks")
	slog.Warn("broker: refused a brokered callback; the caller's telemetry for this request is lost", attrs...)
}

func (r *brokerRefusalRecorder) pruneLocked(now time.Time) {
	for k, e := range r.bySession {
		if now.Sub(e.Last) > brokerRefusalWindow {
			delete(r.bySession, k)
		}
	}
	for k, e := range r.unplaceableByCaller {
		if now.Sub(e.Last) > brokerRefusalWindow {
			delete(r.unplaceableByCaller, k)
		}
	}
}

// forSession reports the live refusal record for a resolved session row,
// or nil when there is none inside the window. Count is the live count:
// refusals whose owning agent is gone are left out.
func (r *brokerRefusalRecorder) forSession(sessionID string) *brokerRefusal {
	if sessionID == "" {
		return nil
	}
	now := r.clock()
	r.mu.Lock()
	e := r.bySession[sessionID]
	if e == nil || now.Sub(e.Last) > brokerRefusalWindow {
		r.mu.Unlock()
		return nil
	}
	cp := *e
	cp.owners = make(map[string]int, len(e.owners))
	for k, v := range e.owners {
		cp.owners[k] = v
	}
	needPanes := e.hasOwnersLocked()
	r.mu.Unlock()

	// The pane table is read outside the lock: a refresh is a tmux call,
	// and refusal recording must never wait behind one.
	var panes map[string]brokerPaneEntry
	if needPanes {
		panes = r.paneTable()
	}
	cp.Count = cp.liveCount(panes)
	cp.owners = nil
	if cp.Count <= 0 {
		return nil
	}
	return &cp
}

// counts reports every refusal inside the window whose owning harness is
// still running, and the unplaceable subset of it. The snapshot handler wants only these two numbers, and it
// runs on the dashboard's 2s poll — no reason to copy the per-session map
// every tick.
//
// total exists because a per-agent badge can be recorded and then rendered
// nowhere: the row a refusal is attributed to is by construction sometimes
// a dead one, and an operator who hides offline agents (or whose conv was
// never grouped) would see no badge and no counter, i.e. exactly the
// silence this feature exists to break. A machine-level total cannot say
// WHICH agent — that would need the attribution the rulings forbid — but
// it can say the condition is happening, which is enough to go looking.
//
// The pane table is only read when a refusal with a known owner is inside
// the window, so a quiet daemon's poll costs no tmux call; when one is, it
// is the shared cache (at most one list-panes per brokerPaneCacheTTL), read
// outside the lock.
func (r *brokerRefusalRecorder) counts() (total, unplaceable int) {
	now := r.clock()
	inWindow := func(e *brokerRefusal) bool {
		return e.Count > 0 && now.Sub(e.Last) <= brokerRefusalWindow
	}
	r.mu.Lock()
	needPanes := inWindow(&r.unplaceable) && r.unplaceable.hasOwnersLocked()
	for _, e := range r.bySession {
		if needPanes {
			break
		}
		needPanes = inWindow(e) && e.hasOwnersLocked()
	}
	r.mu.Unlock()

	var panes map[string]brokerPaneEntry
	if needPanes {
		panes = r.paneTable()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	var latest time.Time
	for _, e := range r.bySession {
		if inWindow(e) {
			if n := e.liveCount(panes); n > 0 {
				total += n
				if e.Last.After(latest) {
					latest = e.Last
				}
			}
		}
	}
	if inWindow(&r.unplaceable) {
		unplaceable = r.unplaceable.liveCount(panes)
		total += unplaceable
		if unplaceable > 0 && r.unplaceable.Last.After(latest) {
			latest = r.unplaceable.Last
		}
	}
	if !r.dismissedAt.IsZero() && !latest.After(r.dismissedAt) {
		return 0, 0
	}
	return total, unplaceable
}

// dismiss silences the machine-level notice currently on screen. It comes
// back with the next refusal recorded after this moment.
func (r *brokerRefusalRecorder) dismiss() {
	now := r.clock()
	r.mu.Lock()
	r.dismissedAt = now
	r.mu.Unlock()
}

// handleDashboardBrokerRefusalsDismiss is the notice's dismiss button. Like
// every dashboard mutation it enforces the dashboard's cookie + Origin gate
// itself: a bodyless POST is a CORS simple request, so without it any page
// the operator visits could silence the warning.
func handleDashboardBrokerRefusalsDismiss(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	brokerRefusals.dismiss()
	w.WriteHeader(http.StatusNoContent)
}

// resetForTest clears recorded refusals. The recorder is process-wide
// (one daemon, one view of the condition), so a test that drives a
// refusal has to start from a clean slate.
func (r *brokerRefusalRecorder) resetForTest() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bySession = map[string]*brokerRefusal{}
	r.unplaceable = brokerRefusal{}
	r.unplaceableByCaller = map[int]*brokerRefusal{}
	r.writes = 0
	r.recent = nil
	r.dismissedAt = time.Time{}
	r.panesMu.Lock()
	r.panesFailedAt = time.Time{}
	r.panesMu.Unlock()
}

// brokerRefusalLogClip bounds caller-controlled strings in a refusal log
// line. The claimed id is bounded only by the request body cap, and a
// caller must not be able to turn one WARN per ten seconds into a
// multi-megabyte one. Same figure the audit log uses for such fields.
const brokerRefusalLogClip = 120
