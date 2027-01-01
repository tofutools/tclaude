package agentwire

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/conv"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrAmbiguous is returned by ResolveSelector when the selector matches
// more than one conversation. The caller should surface candidates.
var ErrAmbiguous = errors.New("selector matches multiple conversations")

// ErrNoAgentMatch tags the miss of an `agt_`-tagged selector. It is
// terminal: unlike a conv-id / title miss, refreshing the conv index can
// never make an agent appear (agents live in the agents table, not in conv
// .jsonl files), so ResolveSelector returns it straight through instead of
// paying for a full ~/.claude/projects rescan-and-retry.
var ErrNoAgentMatch = errors.New("no agent matches")

// errNoConvMatch tags a selector that matched no conversation at all.
var errNoConvMatch = errors.New("no conversation matches")

// IsNoMatch reports whether a ResolveSelector error says nothing matches the
// selector, as opposed to an ambiguous selector or a lookup that failed.
func IsNoMatch(err error) bool {
	return errors.Is(err, ErrNoAgentMatch) || errors.Is(err, errNoConvMatch)
}

// Resolved is a minimal handle to a conversation reachable by a selector.
// Exported so the daemon (pkg/claude/agentd) can reuse the resolver.
type Resolved struct {
	// AgentID is the stable actor key behind ConvID — the canonical ID the
	// CLI leads with when naming WHO it resolved; ConvID is the live
	// generation behind it (kept as the snapshot/hover). "" when the conv
	// is not (yet) a known agent. Stamped at the resolver chokepoint
	// (ResolveSelector) so every consumer gets it without a second lookup.
	AgentID string
	ConvID  string
	Row     *db.ConvIndexRow // may be nil if conv not yet indexed
}

// ResolveSelector turns a free-form string (UUID, prefix, or current title)
// into a single conv-id. Search is global (any project) by default — agent
// groups are project-agnostic.
//
// `.` and `-` resolve to the current session via $TCLAUDE_SESSION_ID, with
// the parent CC pid file as fallback.
//
// On a miss, we do a global rescan of `~/.claude/projects/*` and try once
// more so brand-new convs (or convs that were just renamed) get picked up
// without requiring a manual `tclaude conv ls -g` first.
//
// Succession redirect: after a successful resolve, if the conv-id has a
// recorded successor (because the original was reincarnated), the
// resolver returns the latest conv in the chain. This lets stale
// references from CLI / cron / handlers transparently target the live
// conv without callers having to thread `db.ResolveLatestConv` through
// every code path.
func ResolveSelector(selector string) (*Resolved, []*Resolved, error) {
	if selector == "" {
		return nil, nil, fmt.Errorf("selector is required")
	}

	if selector == "." || selector == "-" {
		id, err := CurrentConvID()
		if err != nil {
			return nil, nil, err
		}
		selector = id
	}

	if r, matches, err := TryResolve(selector); err == nil || errors.Is(err, ErrAmbiguous) || errors.Is(err, ErrNoAgentMatch) {
		return stampAgentID(redirectResolvedToLatest(r)), stampAgentIDs(matches), err
	}

	// Cache miss. Refresh the index across all projects and try again.
	RefreshAllProjects()
	r, matches, err := TryResolve(selector)
	return stampAgentID(redirectResolvedToLatest(r)), stampAgentIDs(matches), err
}

// stampAgentID fills in the resolved conv's stable agent_id (the canonical
// actor key) so consumers can name WHO without a second db.AgentIDForConv
// lookup. Resolved AFTER redirectResolvedToLatest so the agent_id matches
// the live generation we hand back, not a stale pre-redirect conv. A
// non-agent conv (or an unindexed/unknown one) leaves AgentID "". Returns r
// unchanged (nil-safe) so it can wrap the return expression inline.
func stampAgentID(r *Resolved) *Resolved {
	if r == nil {
		return nil
	}
	r.AgentID, _ = db.AgentIDForConv(r.ConvID)
	return r
}

// stampAgentIDs stamps every ambiguity candidate the same way as the primary
// result, so a consumer reading .AgentID off a candidate (e.g. the daemon's
// peerEntriesFromResolved) gets the stable id without its own lookup.
// Candidates aren't succession-redirected (they're alternatives, not the
// chosen head), so each is stamped from its own conv-id. Returns the slice
// for inline use.
func stampAgentIDs(matches []*Resolved) []*Resolved {
	for _, m := range matches {
		stampAgentID(m)
	}
	return matches
}

// minConvIDPrefix is the shortest start of a conversation ID that the command
// line documents as a selector.
const minConvIDPrefix = 8

// ResolveAddress is ResolveSelector for whom a message goes to. With fewer
// characters than an ID's start is meant to have, an exact name is tried first:
// a message to the agent called "b" must not go to one whose ID happens to
// start with b. Only an address is read this way. Agents choose their names, so
// what gives rights or decides who somebody is keeps to ResolveSelector.
func ResolveAddress(selector string) (*Resolved, []*Resolved, error) {
	if r, matches, err := resolveShortName(selector); r != nil || err != nil {
		return r, matches, err
	}
	return ResolveSelector(selector)
}

// ResolveAddressCached is ResolveAddress without the refresh on a miss, see
// ResolveSelectorCached.
func ResolveAddressCached(selector string) (*Resolved, []*Resolved, error) {
	if r, matches, err := resolveShortName(selector); r != nil || err != nil {
		return r, matches, err
	}
	return ResolveSelectorCached(selector)
}

func resolveShortName(selector string) (*Resolved, []*Resolved, error) {
	if selector == "" || selector == "." || selector == "-" || len(selector) >= minConvIDPrefix ||
		strings.HasPrefix(selector, db.AgentIDPrefix) {
		return nil, nil, nil
	}
	if head, err := db.ResolveHeadAlias(selector); err == nil && head != "" {
		return nil, nil, nil
	}
	r, matches, err := resolveTitle(selector)
	return stampAgentID(redirectResolvedToLatest(r)), stampAgentIDs(matches), err
}

// redirectResolvedToLatest follows the agent_conv_succession chain
// from r.ConvID forward and returns a resolved pointing at the live
// conv. Returns r unchanged when there's no chain edge (the common
// case) or when the chain head is the same conv-id we already have.
//
// On a successful redirect we re-fetch the conv_index row for the new
// conv so display titles / metadata reflect the live conv. If that
// fetch fails (e.g. the new conv isn't indexed yet), we keep the old
// row but stamp the new ConvID — the caller can still send messages /
// look up sessions; only the title might be momentarily stale.
func redirectResolvedToLatest(r *Resolved) *Resolved {
	if r == nil {
		return nil
	}
	latest := db.ResolveLatestConv(r.ConvID)
	if latest == r.ConvID {
		return r
	}
	out := &Resolved{ConvID: latest, Row: r.Row}
	if newRow, err := db.GetConvIndex(latest); err == nil && newRow != nil {
		out.Row = newRow
	}
	return out
}

// TryResolve runs the cached lookup chain (UUID → prefix → title →
// group-member conv-id/prefix) without touching disk beyond the SQLite
// cache.
func TryResolve(selector string) (*Resolved, []*Resolved, error) {
	// 0) global head-alias lookup. A handle (e.g. "po", "ceo")
	//    resolves to the current head of its conv chain — survives
	//    arbitrary reincarnation depth via ResolveLatestConv. Handles
	//    are validated to never shadow UUIDs / "group:" / "."/"-", so
	//    this branch can take precedence without ambiguity.
	if head, err := db.ResolveHeadAlias(selector); err == nil && head != "" {
		row, _ := db.GetConvIndex(head)
		return &Resolved{ConvID: head, Row: row}, nil, nil
	}

	// 0.5) stable agent_id — the canonical, rotation-immune handle. A
	//      selector tagged `agt_` is taken as an explicit agent_id and
	//      resolved straight to the actor's current generation
	//      (agents.current_conv_id), regardless of how many times the
	//      agent has reincarnated. Retired actors resolve too (to their
	//      last generation) so a stable id can still reference them.
	//      Full id or unique prefix resolves; several matches surface as
	//      an ambiguity; zero is reported against the agent layer rather
	//      than falling through — the `agt_` tag is an explicit "this is
	//      an agent id", so a mistyped id gets a precise error instead of
	//      a generic miss. (The corner of a conversation deliberately
	//      titled `agt_…` is therefore not reachable by that title; an
	//      acceptable trade for the precise error on the common path.)
	if strings.HasPrefix(selector, db.AgentIDPrefix) {
		matches, err := db.FindAgentsByIDPrefix(selector)
		if err != nil {
			return nil, nil, err
		}
		switch len(matches) {
		case 1:
			conv := matches[0].CurrentConvID
			row, _ := db.GetConvIndex(conv)
			return &Resolved{ConvID: conv, Row: row}, nil, nil
		case 0:
			return nil, nil, fmt.Errorf("%w %q", ErrNoAgentMatch, selector)
		default:
			cands := make([]*Resolved, 0, len(matches))
			for _, a := range matches {
				row, _ := db.GetConvIndex(a.CurrentConvID)
				cands = append(cands, &Resolved{ConvID: a.CurrentConvID, Row: row})
			}
			return nil, cands, ErrAmbiguous
		}
	}

	// 1) full UUID match
	if row, err := db.GetConvIndex(selector); err == nil && row != nil {
		return &Resolved{ConvID: row.ConvID, Row: row}, nil, nil
	}

	// 2) prefix match (uniqueness enforced by db.FindConvIndexByPrefix)
	if row, err := db.FindConvIndexByPrefix(selector); err == nil && row != nil {
		return &Resolved{ConvID: row.ConvID, Row: row}, nil, nil
	}

	// 3) the current display title
	if r, matches, err := resolveTitle(selector); r != nil || err != nil {
		return r, matches, err
	}

	// 4) fallback to agent_group_members so a freshly-spawned conv is
	//    findable by conv-id / prefix before its .jsonl gets scanned
	//    into conv_index (spawn writes the membership row immediately,
	//    but the title only lands once the /rename injection is
	//    processed and the file is scanned).
	//
	//    Distinct by conv_id: an agent can be a member of multiple
	//    groups, but it's still one conv.
	if mem, err := db.FindAgentMembersBySelector(selector); err == nil && len(mem) > 0 {
		seen := map[string]bool{}
		var unique []*Resolved
		for _, m := range mem {
			if seen[m.ConvID] {
				continue
			}
			seen[m.ConvID] = true
			// Prefer to attach the conv-index row when it exists so
			// downstream renderers can show titles.
			row, _ := db.GetConvIndex(m.ConvID)
			unique = append(unique, &Resolved{ConvID: m.ConvID, Row: row})
		}
		if len(unique) == 1 {
			return unique[0], nil, nil
		}
		if len(unique) > 1 {
			return nil, unique, ErrAmbiguous
		}
	}

	// 5) succession-chain fallback: a raw conv-id that's been pruned
	//    from conv_index and isn't a member of any group can still be
	//    resolvable if it has a recorded successor. Walking the chain
	//    forward from the input picks up "Bob's old UUID got reincarnated
	//    into Bob-r-1 which IS indexed" cases. The chain row alone is
	//    enough to declare the input a known historical id; we accept
	//    the walked head as the resolution result.
	if walked := db.ResolveLatestConv(selector); walked != selector {
		row, _ := db.GetConvIndex(walked)
		return &Resolved{ConvID: walked, Row: row}, nil, nil
	}

	return nil, nil, fmt.Errorf("%w %q", errNoConvMatch, selector)
}

// resolveTitle matches the current display title shown on agent listing surfaces:
// custom > pending name > summary > first prompt. The pending-name
// fallback is load-bearing for a freshly spawned Codex agent: its
// --name is visible in group members / the dashboard before the native
// title-store write has populated conv_index.custom_title, so that same
// visible name must already be a usable selector.
// Without a match all results are nil.
func resolveTitle(selector string) (*Resolved, []*Resolved, error) {
	rows, err := db.ListAllConvIndex()
	if err != nil {
		return nil, nil, err
	}
	pendingByConv, err := db.PendingNamesByConv()
	if err != nil {
		return nil, nil, err
	}
	var matches []*Resolved
	indexed := make(map[string]bool, len(rows))
	for _, r := range rows {
		indexed[r.ConvID] = true
		if displayTitleFromParts(r, pendingByConv[r.ConvID]) == selector {
			matches = append(matches, &Resolved{ConvID: r.ConvID, Row: r})
		}
	}
	// A just-spawned agent can be visible from its actor/group rows before it
	// has any conv_index row at all. Include those pending-only current heads;
	// once an index row exists the loop above owns the precedence decision, so
	// an authoritative custom title never leaves the old pending name as a
	// hidden alias.
	for convID, pending := range pendingByConv {
		if !indexed[convID] && pending == selector {
			matches = append(matches, &Resolved{ConvID: convID})
		}
	}
	// Map iteration above is deliberately unordered. Sort every title match so
	// ambiguity diagnostics and API candidate arrays remain stable.
	sort.Slice(matches, func(i, j int) bool { return matches[i].ConvID < matches[j].ConvID })
	if len(matches) == 1 {
		return matches[0], nil, nil
	}
	if len(matches) > 1 {
		if live := soleLiveAgent(matches); live != nil {
			return live, nil, nil
		}
		return nil, matches, ErrAmbiguous
	}
	return nil, nil, nil
}

// RefreshAllProjects walks ~/.claude/projects/* and runs the same
// LoadSessionsIndex pass that `conv ls -g` does, picking up new convs
// and applying the per-file mtime check to refresh stale ones. Errors
// are intentionally swallowed — the caller will surface a clearer
// "no conversation matches" if the second TryResolve still fails.
//
// Indirected through a var so tests can assert whether the rescan-and-retry
// path fired: an `agt_` miss must skip it (terminal ErrNoAgentMatch), while
// a conv-id / title miss must still trigger it.
var RefreshAllProjects = func() {
	projectsDir := conv.ClaudeProjectsDir()
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		_, _ = conv.LoadSessionsIndex(filepath.Join(projectsDir, e.Name()))
	}
}

// ResolveSelectorCached is ResolveSelector without the global project refresh
// on a cache miss. Use it when the existence of a caller-controlled selector
// is authorization-sensitive: a miss must stay bounded to SQLite lookups
// instead of revealing itself through a filesystem walk
// and cache writes. Callers that are entitled to discovery diagnostics should
// keep using ResolveSelector.
func ResolveSelectorCached(selector string) (*Resolved, []*Resolved, error) {
	if selector == "" {
		return nil, nil, fmt.Errorf("selector is required")
	}
	if selector == "." || selector == "-" {
		id, err := CurrentConvID()
		if err != nil {
			return nil, nil, err
		}
		selector = id
	}
	r, matches, err := TryResolve(selector)
	return stampAgentID(redirectResolvedToLatest(r)), stampAgentIDs(matches), err
}

// soleLiveAgent picks, among several conversations sharing a title, the one
// that is a live agent's current generation, or nil when none or more than
// one is. A name is reused: a worker spawned as "codec" after an earlier
// "codec" was retired shares its title with the retired one's conversation.
// That is history, and a name means the agent that answers to it now. Only a
// match that is itself the current generation counts: an earlier generation
// keeps the title its agent had then, and an agent renamed since must not
// still answer to its old name through it. Two live agents with one name
// stay ambiguous: only an agent id tells them apart.
func soleLiveAgent(matches []*Resolved) *Resolved {
	live := ""
	for _, m := range matches {
		if ok, err := db.IsLiveAgentConv(m.ConvID); err != nil || !ok {
			continue
		}
		if live != "" && live != m.ConvID {
			return nil
		}
		live = m.ConvID
	}
	if live == "" {
		return nil
	}
	row, _ := db.GetConvIndex(live)
	return &Resolved{ConvID: live, Row: row}
}

// DisplayTitle lets every package
// render an agent's bare *name* consistently (custom title, else
// summary, else first prompt). This is the agent-name concept — used
// for identity, group rosters and reincarnate/clone name prefixes. For
// the "[title]: prompt" rendering that conversation-listing surfaces
// show (`conv ls`, the dashboard's plain-conversation list), use
// convindex.FormatConvTitle instead.
func DisplayTitle(r *db.ConvIndexRow) string {
	return db.AgentDisplayTitle(r, "")
}

// FreshConvRowAt is FreshConvRow with a cwd hint. When the conv has no
// conv_index row yet (freshly-spawned by reincarnate / clone, never
// touched by `tclaude conv ls` or the watch model), we derive the
// .jsonl path from cwd + convID and scan it directly so callers can
// still read CustomTitle. Returns nil if neither the cache nor the
// derived path produced data.
//
// Why this exists: reincarnate's prevTitle lookup used to call
// FreshConvRow on the parent and silently get nil when the parent's
// conv-id had never been indexed — producing names like `reincarnate-1`
// instead of `<parent-name>-reincarnate-N`. The cwd from the parent's
// session row is the missing piece.
func FreshConvRowAt(convID, cwd string) *db.ConvIndexRow {
	if row := FreshConvRow(convID); row != nil {
		return row
	}
	if cwd == "" {
		return nil
	}
	projectPath := conv.GetClaudeProjectPath(cwd)
	if projectPath == "" {
		return nil
	}
	name := convID + ".jsonl"
	if !filepath.IsLocal(name) {
		return nil
	}
	conv.FollowAndUpsertFile(filepath.Join(projectPath, name))
	return FreshConvRow(convID)
}

// FreshConvRowResolved is FreshConvRow with the cwd hint sourced
// automatically from the most-recent session row for this conv. It's
// the right choice for callers that want the .jsonl-scan fallback but
// don't already have a cwd in scope (the dashboard is the prototypical
// example).
//
// Without this fallback, fresh-spawned reincarnations / clones display
// as "(unknown)" in the dashboard until the first `tclaude conv ls`
// indexes them — same root cause as the prevTitle="" reincarnate-prefix
// bug, just visible in a different surface.
func FreshConvRowResolved(convID string) *db.ConvIndexRow {
	if row := FreshConvRow(convID); row != nil {
		return row
	}
	rows, err := db.FindSessionsByConvID(convID)
	if err != nil || len(rows) == 0 {
		return nil
	}
	return FreshConvRowAt(convID, rows[0].Cwd)
}

// UnknownTitle is the placeholder a listing surface shows for a conv
// whose display name can't be resolved at all (no conv_index row, no
// session row to derive a cwd from, deleted .jsonl).
const UnknownTitle = "(unknown)"

// FreshTitle resolves convID to the display name shown on listing
// surfaces (`agent ls`, `groups members`, the dashboard). It refreshes
// the conv_index row from the underlying .jsonl first via
// FreshConvRowResolved, so a conv that was renamed or freshly spawned
// since the last index pass shows its real name rather than a stale
// title.
//
// Resolution priority: custom title > pending name > summary > first
// prompt > "(unknown)".
//
//   - A custom title (the agent's own /rename, or the /rename the
//     daemon injects just after spawn) is the authoritative name.
//   - When none exists yet — a freshly-spawned agent in the gap before
//     its /rename lands — the pending name recorded at spawn time
//     (agents.pending_name, the `--name` argument) stands in,
//     so the dashboard shows the intended name rather than "(unknown)".
//     It deliberately outranks summary / first-prompt: the human-given
//     --name is a stronger identity signal than an auto-summary or an
//     uncleaned first prompt (often the spawn welcome line).
//
// This is the common "name an agent for display" helper — prefer it
// over a bare db.GetConvIndex in any handler that renders agent names,
// so every surface picks up source changes uniformly.
func FreshTitle(convID string) string {
	row := FreshConvRowResolved(convID)
	if title := db.AgentDisplayTitle(row, pendingName(convID)); title != "" {
		return title
	}
	return UnknownTitle
}

// CachedTitle resolves convID to its display name from the conv_index
// cache ONLY. It is FreshTitle's cache-only twin — identical resolution
// priority (custom title > pending name > summary > first prompt >
// UnknownTitle) — but it trusts the cached row instead of refreshing it
// from the .jsonl.
//
// Use it on the agentd dashboard poll and similar hot paths: the
// fsnotify monitor (agentd/fsnotify.go) keeps conv_index fresh, so a
// per-row rescan is pure waste. The pending-name fallback still names a
// just-spawned agent in the brief gap before its first index event
// lands. Off that hot path, or where the monitor may not be running
// (the CLI), use FreshTitle.
func CachedTitle(convID string) string {
	if db.ImportedSender(convID) {
		return convID
	}
	row, _ := db.GetConvIndex(convID)
	return CachedTitleFromParts(row, pendingName(convID))
}

// CachedTitleFromParts is CachedTitle's preloaded-parts twin: it applies the
// identical resolution priority (custom title > pending name > summary > first
// prompt > UnknownTitle) to a conv_index row and actor pending-name the caller
// already has in hand, reading nothing itself. The dashboard snapshot's
// per-request batch loader uses it so a member/agent/owner row resolves its
// title with zero point queries (TCL-368). Pass a nil row / empty pendingName
// for a conv with no cached index / non-agent — the result degrades to
// UnknownTitle exactly as CachedTitle would.
func CachedTitleFromParts(row *db.ConvIndexRow, pendingName string) string {
	if title := displayTitleFromParts(row, pendingName); title != "" {
		return title
	}
	return UnknownTitle
}

// displayTitleFromParts applies the shared agent-name precedence without an
// unknown placeholder: a native/custom title is authoritative; the actor's
// spawn-time pending name fills the pre-rename gap; conversation-derived
// summary / first prompt are the final fallback. Selector matching and terse
// decorations use the empty result to mean "no name", while CachedTitle adds
// UnknownTitle for listing surfaces.
func displayTitleFromParts(row *db.ConvIndexRow, pendingName string) string {
	return db.AgentDisplayTitle(row, pendingName)
}

// FreshCreated returns convID's conversation creation timestamp
// (RFC3339), refreshing the conv_index row from the underlying .jsonl
// first (FreshConvRowResolved) so a freshly-spawned, not-yet-indexed
// conv still reports a creation time. Use it off the hot path — the CLI
// `groups members` listing — exactly where FreshTitle is used.
func FreshCreated(convID string) string {
	if row := FreshConvRowResolved(convID); row != nil {
		return row.Created
	}
	return ""
}

// MemberCreated returns convID's Age timestamp for a group-member listing.
//
// It returns the earliest valid instant from the actor's immutable birth time
// (agents.created_at) and the conversation's first-.jsonl-event time. Actor birth
// normally wins and is available before the harness writes its first event, so
// freshly-spawned agents have an Age immediately and keep it across rotations.
// Conversation creation wins only for legacy/backfilled actors whose row was
// stamped after they already existed. The UTC RFC3339Nano result is
// byte-identical to the dashboard snapshot's createdFor.
func MemberCreated(convID string) string {
	actorCreated := ""
	if a, _ := db.GetAgentByConv(convID); a != nil && !a.CreatedAt.IsZero() {
		actorCreated = db.CanonicalAgeTimestampFromTime(a.CreatedAt)
	}
	return db.EarliestAgeTimestamp(actorCreated, FreshCreated(convID))
}

// pendingName returns the intended display name recorded for convID's actor at
// spawn time (agents.pending_name), or "" when the conv was not spawned with a
// name or is not an agent. Errors are swallowed — a pending name is a
// best-effort display fallback, never load-bearing.
func pendingName(convID string) string {
	a, err := db.GetAgentByConv(convID)
	if err != nil || a == nil {
		return ""
	}
	return a.PendingName
}

// FreshConvRow returns the conv_index row for convID, rescanning the
// underlying .jsonl when its mtime is newer than the cached row. The actual
// freshness check lives in conv.RefreshConvIndexEntry — same pattern that
// LoadSessionsIndex uses on every `conv ls`.
func FreshConvRow(convID string) *db.ConvIndexRow {
	return conv.RefreshConvIndexEntry(convID)
}

// CurrentConvID returns the conv-id of the conversation invoking us. It
// prefers Claude Code's per-pid session file (tracks `/clear` and `/resume`),
// then agentd's peer-credential identity, and finally the environment value
// tclaude sets at session launch.
//
// $TCLAUDE_SESSION_ID is sometimes set to the 8-char prefix rather than
// the full UUID, so we expand prefixes via the DB before returning, so
// downstream callers can rely on getting the canonical full ID.
//
// TCLAUDE_SESSION_ID is caller-controlled and therefore only a compatibility
// fallback for local routing/display. It must never establish or override
// daemon caller identity. The daemon resolves /v1/whoami from the Unix
// socket's peer credentials (host PID), which also works when a sandbox PID
// namespace hides our local process tree.
func CurrentConvID() (string, error) {
	if id := readCCSessionID(); id != "" {
		return id, nil
	}
	if id := WhoamiViaDaemon(); id != "" {
		return id, nil
	}
	if id := os.Getenv("TCLAUDE_SESSION_ID"); id != "" {
		// Already a full UUID? Take it.
		if len(id) == 36 {
			return id, nil
		}
		// Prefix → full UUID via the DB.
		if row, err := db.FindConvIndexByPrefix(id); err == nil && row != nil {
			return row.ConvID, nil
		}
		return id, nil
	}
	return "", fmt.Errorf("could not detect current conversation; pass an explicit conv ID")
}

const whoamiLookupTimeout = 250 * time.Millisecond

type daemonWhoamiResp struct {
	IsHuman bool   `json:"is_human"`
	ConvID  string `json:"conv_id"`
}

// WhoamiViaDaemon asks the running agentd "who am I?" via peer-cred.
// Returns "" if the daemon isn't running, or the caller is a human
// (no Claude ancestor from the daemon's view), or any other failure.
// The lookup has a small, no-retry budget because CurrentConvID also backs
// shell completion. A miss immediately falls through to TCLAUDE_SESSION_ID;
// successful results are deliberately not cached so `/clear` and resume
// rotations are observed on the next invocation.
func currentConvIDViaDaemon() string {
	if SocketPath() == "" {
		return ""
	}
	var resp daemonWhoamiResp
	if err := DaemonRequest(
		http.MethodGet, "/v1/whoami", nil, &resp,
		DaemonOpts{Timeout: whoamiLookupTimeout, RetryOutput: io.Discard, NoRetry: true},
	); err != nil {
		return ""
	}
	if resp.IsHuman {
		return ""
	}
	return resp.ConvID
}

// Indirected through a variable so CurrentConvID tests can stub it (the test
// runner itself shouldn't reach a real daemon).
var WhoamiViaDaemon = currentConvIDViaDaemon

// readCCSessionID walks up to the parent CC pid and reads
// ~/.claude/sessions/<pid>.json for its `sessionId`.
//
// Inert under `tclaude-layer`, deliberately: ~/.claude/sessions is a
// protected root the wrapper hides behind an empty tmpfs, so Claude Code
// writes its pid file where only the wrapped process can see it and this
// read finds nothing. That costs nothing — the daemon resolves identity
// server-side from host pids it recorded itself (agentd's convIDForPID),
// which is both authoritative and unaffected by the wall, and it is why
// `tclaude agent whoami` works from inside the wrapper.
//
// So: do NOT "fix" this by reopening ~/.claude/sessions to the sandbox or
// by teaching the caller to assert its own session id. The first
// re-exposes protected state to break a fallback nothing depends on; the
// second replaces a daemon-verified fact with a caller-controlled claim.
func readCCSessionID() string {
	pid := session.FindClaudePID()
	if pid == 0 {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, ".claude", "sessions", fmt.Sprintf("%d.json", pid))
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return ""
	}
	id, _ := m["sessionId"].(string)
	return id
}
