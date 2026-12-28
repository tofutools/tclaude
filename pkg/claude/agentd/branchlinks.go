package agentd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/common/executil"
)

// branchlinks.go enriches the dashboard's Branch column with clickable
// web links: a GitHub URL for the branch itself (a compare view for a
// feature branch, a tree view for the default branch) and, when one
// exists, the branch's open pull request.
//
// The data behind a link — the repo's GitHub URL, its default branch,
// and the branch's PR — comes from `git` and `gh`. Those are
// subprocess + network calls, and ResolveLocation deliberately stays a
// pure DB read (the v28 "no-git-per-refresh" goal). So the snapshot
// path NEVER shells out: lookupBranchLink reads a DB-backed cache
// (the shared git_cache table) and, on a stale/missing entry, kicks an
// async background refresh. The snapshot serves whatever the cache
// holds — empty on the first miss, populated a refresh later.
//
// `gitInfoResolver` is the subprocess seam, mirroring the
// clcommon.Default / agentd.Spawn / openTerminal boundary handles:
// production shells out to git + gh, flow tests swap in a fake.

// branchLinkCmdTimeout caps each git/gh subprocess. `gh pr view` hits
// the network, so a hung call would otherwise leak the refresh
// goroutine and pin its single-flight key forever — the cap guarantees
// the goroutine always returns and the key is released.
const branchLinkCmdTimeout = 12 * time.Second

// repoLinksView is the per-row link block embedded in the dashboard's
// dashboardAgent / dashboardMember wire shapes alongside
// agentLocationView. Dashboard-only — it never rides the agent-facing
// /v1/peers surface, which must not pay a git/gh cost. All fields are
// omitempty: an agent outside a GitHub repo, or one whose links
// haven't resolved yet, simply renders the branch as plain text.
type repoLinksView struct {
	BranchURL        string            `json:"branch_url,omitempty"`         // web link for the current branch
	BranchPRNumber   int               `json:"branch_pr_number,omitempty"`   // PR # for the current branch; 0 = none
	BranchPRURL      string            `json:"branch_pr_url,omitempty"`      // web link to that PR
	BranchPRState    string            `json:"branch_pr_state,omitempty"`    // open|draft|merged|closed for the current branch's PR
	StartupBranchURL string            `json:"startup_branch_url,omitempty"` // web link for the startup branch
	StartupPRNumber  int               `json:"startup_pr_number,omitempty"`  // PR # for the startup branch; 0 = none
	StartupPRURL     string            `json:"startup_pr_url,omitempty"`     // web link to that PR
	StartupPRState   string            `json:"startup_pr_state,omitempty"`   // open|draft|merged|closed for the startup branch's PR
	BranchPRTitle    string            `json:"branch_pr_title,omitempty"`    // the current branch's PR title, when known
	StartupPRTitle   string            `json:"startup_pr_title,omitempty"`   // the startup branch's PR title, when known
	PresentedPRs     []presentedPRView `json:"presented_prs,omitempty"`      // agent-authored PRs shown alongside branch PRs
	// CI check summaries for the branch/startup PR badges. Counts only —
	// the per-check list is served on demand by /api/pr-checks so the 2s
	// snapshot never carries it. nil when the PR's checks are unresolved
	// (or the PR has none), which renders as no indicator at all.
	BranchChecks  *prChecksSummary `json:"branch_checks,omitempty"`
	StartupChecks *prChecksSummary `json:"startup_checks,omitempty"`
	// Review status for the same badges; see prreviews.go. nil when unknown.
	BranchReviews    *core.PrReviewSummary `json:"branch_reviews,omitempty"`
	StartupReviews   *core.PrReviewSummary `json:"startup_reviews,omitempty"`
	branchPRUpdated  time.Time
	startupPRUpdated time.Time
	// statuslinePR is the statusbar's live PR (agent_workspace) when it could
	// not be placed in the branch or startup slot; withPresentedPRs surfaces it
	// alongside the presented PRs so it is never silently dropped.
	statuslinePR presentedPRView
}

// repoBranchInfo is the cached git/gh resolution for one
// (repoDir, branch) pair, stored as a JSON blob in the git_cache
// table. An entry with an empty RepoURL is a *negative* cache result —
// "resolved, no GitHub links" — which stops a non-GitHub repo from
// re-triggering a refresh on every 2s snapshot.
type repoBranchInfo struct {
	RepoURL       string    `json:"repo_url"`       // https://github.com/owner/repo, or "" for non-GitHub
	DefaultBranch string    `json:"default_branch"` // the repo's default branch (main/master/...)
	Branch        string    `json:"branch"`         // the branch this entry resolved
	PRNumber      int       `json:"pr_number"`      // PR number for Branch; 0 = none
	PRURL         string    `json:"pr_url"`         // web link to that PR
	PRState       string    `json:"pr_state"`       // open|draft|merged|closed; "" = no PR
	FetchedAt     time.Time `json:"fetched_at"`     // resolution time — drives the TTL check
	// Checks rides the same `gh pr view` call the PR fields come from, but
	// is deliberately NOT persisted here: check state is cached per PR
	// identity (prc_ keys, see prchecks.go) so branch, startup and presented
	// badges for one PR share a single answer. This field is only the
	// resolver's out-channel to refreshBranchLink.
	Checks *prChecksInfo `json:"-"`
	// Reviews is the same kind of out-channel for the review fields, cached
	// per PR identity under prr_ keys (prreviews.go).
	Reviews *prReviewObservation `json:"-"`
	// PRTitle is the out-channel for the PR's title, cached per PR identity
	// in the presented-PR cache so every link to the PR can show it.
	PRTitle string `json:"-"`
}

// gitInfoResolver is the subprocess boundary for branch-link
// resolution. Production shells out to git + gh (liveGitInfoResolver);
// flow tests swap in a deterministic fake via SetGitInfoResolverForTest.
// It returns ok=false when the dir isn't a GitHub repo (or git failed)
// — the caller then writes a negative cache entry.
var gitInfoResolver = liveGitInfoResolver

// branchHistoryPREnrichment gates whether refreshBranchLink stamps the
// resolved PR onto the conv_branch_history table. Off by default: v1
// of the branch-history feature records the branches an agent worked
// on and leaves the PR columns empty until a branch→PR caching
// strategy is designed. The daemon flips it on at startup from
// config.Agent.BranchHistoryPREnrichment (see serve.go); flow tests
// flip it via SetBranchHistoryPREnrichmentForTest.
//
// Note this gates only the *stamp*: the branch re-scan and the
// PostToolUse hook append never resolve PRs or shell out to gh, so
// they run identically whether this is on or off. When on, the stamp
// adds zero gh calls — it reuses the resolution refreshBranchLink
// already performed for the dashboard's own Branch column.
var branchHistoryPREnrichment bool

// branchLinkInflight single-flights background refreshes: a key is
// present while its refresh goroutine runs, so the 2s snapshot poll
// can't stack a fresh refresh on top of an in-progress one.
var branchLinkInflight sync.Map

// branchLinksForRow resolves the link block for one agent from preloaded parts
// — the dashboard snapshot's hot path (TCL-368). The caller supplies the
// agent_workspace row it already batch-loaded plus a git_cache map keyed by
// branch-link cache key, so every slot resolves from memory instead of a
// per-slot db.LoadGitCache.
//
// The current branch always gets a lookup; the startup branch reuses that
// result when it's the same branch in the same dir (the common case — the agent
// never moved), and only gets its own lookup when it diverges. When the
// statusbar has published a live agent_workspace snapshot for convID whose
// branch matches a slot, that snapshot's repo/PR wins over the bl_ cache: the
// statusbar already paid for `git` + `gh` and stamped its result on CC's render
// cadence, bridging the gap between a branch flip and the next async bl_ refresh
// (5–90s otherwise). The override only applies to the launch dir —
// agent_workspace never sees a worktree the agent has Bash'ed into, so a moved
// agent keeps the bl_ lookup for its worktree slot.
//
// The stale/miss background refresh still fires — lookupBranchLinkRow forwards
// to scheduleBranchLinkRefresh — so a cold or aged entry keeps driving the async
// git/gh resolution across the 2s poll.
func branchLinksForRow(convID string, loc agentLocationView, ws db.AgentWorkspace, gitCache map[string]*db.GitCacheRow) repoLinksView {
	return branchLinksForParts(convID, loc, ws, func(repoDir, branch string) (string, int, string, string, time.Time) {
		return lookupBranchLinkRow(gitCache, repoDir, branch)
	})
}

// branchLinksForParts is the shared core of the branch-link resolution: it
// resolves the current + startup link slots through the supplied lookup
// function, then applies the live agent_workspace override. The per-slot link
// source (a preloaded git_cache map, via lookupBranchLinkRow) and the workspace
// row are threaded in as arguments so the resolution + override logic stays a
// single implementation.
func branchLinksForParts(convID string, loc agentLocationView, ws db.AgentWorkspace, lookup func(repoDir, branch string) (string, int, string, string, time.Time)) repoLinksView {
	var v repoLinksView
	v.BranchURL, v.BranchPRNumber, v.BranchPRURL, v.BranchPRState, v.branchPRUpdated = lookup(loc.CurrentDir, loc.Branch)
	if loc.StartupBranch == loc.Branch && loc.StartupDir == loc.CurrentDir {
		v.StartupBranchURL, v.StartupPRNumber, v.StartupPRURL, v.StartupPRState = v.BranchURL, v.BranchPRNumber, v.BranchPRURL, v.BranchPRState
		v.startupPRUpdated = v.branchPRUpdated
	} else {
		v.StartupBranchURL, v.StartupPRNumber, v.StartupPRURL, v.StartupPRState, v.startupPRUpdated = lookup(loc.StartupDir, loc.StartupBranch)
	}

	if convID == "" {
		return v
	}
	if ws.ConvID == "" || ws.RepoURL == "" || ws.Branch == "" {
		return v
	}
	webURL := branchWebURL(ws.RepoURL, ws.DefaultBranch, ws.Branch)
	// Branch slot: only override when the agent is on the launch dir
	// (the dir agent_workspace describes) AND the branch matches.
	if ws.Branch == loc.Branch && ws.Cwd != "" && loc.CurrentDir == ws.Cwd {
		v.BranchURL = webURL
		v.BranchPRNumber, v.BranchPRURL, v.BranchPRState, v.branchPRUpdated = reconcilePRSlot(
			v.BranchPRNumber, v.BranchPRURL, v.BranchPRState, v.branchPRUpdated, ws)
	}
	// Startup slot: workspace's Cwd is by definition the launch dir, so
	// matching ws.Branch to StartupBranch is enough.
	if ws.Branch == loc.StartupBranch && ws.Cwd != "" && loc.StartupDir == ws.Cwd {
		v.StartupBranchURL = webURL
		v.StartupPRNumber, v.StartupPRURL, v.StartupPRState, v.startupPRUpdated = reconcilePRSlot(
			v.StartupPRNumber, v.StartupPRURL, v.StartupPRState, v.startupPRUpdated, ws)
	}
	// The slot overrides above need an exact cwd + branch match, which misses
	// an agent whose Claude Code cwd sits in a subdirectory or another
	// worktree, or whose launch-dir branch moved on since startup. The PR the
	// statusline shows is still this agent's, so keep it rather than drop it.
	if ws.PRURL != "" && !samePRURL(ws.PRURL, v.BranchPRURL) && !samePRURL(ws.PRURL, v.StartupPRURL) {
		v.statuslinePR = presentedPRView{
			URL:       ws.PRURL,
			Number:    ws.PRNumber,
			Summary:   "Pull request shown in the agent's statusline",
			State:     ws.PRState,
			updatedAt: ws.UpdatedAt,
		}
		if v.statuslinePR.Number == 0 {
			v.statuslinePR.Number = deriveGitHubPRNumber(ws.PRURL)
		}
		if !ws.UpdatedAt.IsZero() {
			v.statuslinePR.UpdatedAt = ws.UpdatedAt.Format("2006-01-02T15:04:05Z07:00")
		}
	}
	return v
}

// reconcilePRSlot merges the live agent_workspace snapshot into a resolved link
// slot. It decides WHICH pull request the slot names, not only what state to
// show for it.
//
// Same pull request in both sources: newestPRState reconciles the states, the
// long-standing rule — whichever source looked most recently owns the answer.
//
// Different pull requests is the case the identity has to be decided for, and
// "none at all" is one of the two. It is not hypothetical: the statusbar's
// snapshot and this daemon's own resolution run on independent clocks, so
// between an agent opening a PR and the statusbar's next lookup there is a
// window where one source knows about it and the other does not. Taking the
// workspace row unconditionally — which is what this did — let the source that
// had not looked yet erase the PR the other had already found, and the badge
// vanished from the dashboard for the length of that window.
//
// A PR beats no PR, in either direction, rather than the newer observation
// winning. That is the deliberate asymmetry: neither side can tell "there is
// no pull request" apart from "the lookup failed" — a `gh pr view` that exits
// non-zero because the caller is unauthenticated is indistinguishable from one
// that found nothing, on BOTH paths — so an absence is never evidence strong
// enough to retract a PR somebody actually saw. A pull request that genuinely
// disappears is not a thing GitHub does.
func reconcilePRSlot(number int, url, state string, updated time.Time, ws db.AgentWorkspace) (int, string, string, time.Time) {
	switch {
	case samePRURL(ws.PRURL, url):
		s, at := newestPRState(state, updated, ws.PRState, ws.UpdatedAt)
		return ws.PRNumber, ws.PRURL, s, at
	case ws.PRURL == "" && url != "":
		return number, url, state, updated
	case url == "" && ws.PRURL != "":
		return ws.PRNumber, ws.PRURL, ws.PRState, ws.UpdatedAt
	}
	// Two different pull requests, both real: the newer sighting wins.
	if !updated.IsZero() && updated.After(ws.UpdatedAt) {
		return number, url, state, updated
	}
	return ws.PRNumber, ws.PRURL, ws.PRState, ws.UpdatedAt
}

// withPresentedPRs attaches explicitly presented PRs and reconciles duplicate
// URLs against the branch/startup slots. Link placement and state freshness are
// deliberately independent: whichever source most recently checked a PR owns
// its displayed open/merged/closed state, even when the frontend later hides a
// duplicate presented badge.
//
// A statusline PR that missed both slots is appended unless a presented row
// already names it; a fresh slice keeps the caller's prs untouched.
func (v repoLinksView) withPresentedPRs(prs []presentedPRView) repoLinksView {
	if v.statuslinePR.URL != "" && !containsPRURL(prs, v.statuslinePR.URL) {
		prs = append(append(make([]presentedPRView, 0, len(prs)+1), prs...), v.statuslinePR)
	}
	v.PresentedPRs = prs
	for _, pr := range prs {
		if samePRURL(pr.URL, v.BranchPRURL) {
			v.BranchPRState, v.branchPRUpdated =
				newestPRState(v.BranchPRState, v.branchPRUpdated, pr.State, pr.updatedAt)
		}
		if samePRURL(pr.URL, v.StartupPRURL) {
			v.StartupPRState, v.startupPRUpdated =
				newestPRState(v.StartupPRState, v.startupPRUpdated, pr.State, pr.updatedAt)
		}
	}
	return v
}

func containsPRURL(prs []presentedPRView, rawURL string) bool {
	for _, pr := range prs {
		if samePRURL(pr.URL, rawURL) {
			return true
		}
	}
	return false
}

type prStateObservation struct {
	state     string
	updatedAt time.Time
}

type prStateIndex map[string]prStateObservation

func (idx prStateIndex) add(rawURL, state string, updatedAt time.Time) {
	key := prStateKey(rawURL)
	state = strings.ToLower(strings.TrimSpace(state))
	if key == "" || state == "" {
		return
	}
	current, ok := idx[key]
	if !ok {
		idx[key] = prStateObservation{state: state, updatedAt: updatedAt}
		return
	}
	selected, selectedAt := newestPRState(current.state, current.updatedAt, state, updatedAt)
	idx[key] = prStateObservation{state: selected, updatedAt: selectedAt}
}

func (idx prStateIndex) addRepoLinks(v repoLinksView) {
	idx.add(v.BranchPRURL, v.BranchPRState, v.branchPRUpdated)
	idx.add(v.StartupPRURL, v.StartupPRState, v.startupPRUpdated)
	idx.add(v.statuslinePR.URL, v.statuslinePR.State, v.statuslinePR.updatedAt)
}

// withFreshestPRStates gives every badge for the same PR the same state,
// regardless of whether that badge originated from automatic branch discovery
// or explicit presentation, and regardless of which agent row observed it.
func (v repoLinksView) withFreshestPRStates(idx prStateIndex) repoLinksView {
	if state, ok := idx[prStateKey(v.BranchPRURL)]; ok {
		v.BranchPRState = state.state
		v.branchPRUpdated = state.updatedAt
	}
	if state, ok := idx[prStateKey(v.StartupPRURL)]; ok {
		v.StartupPRState = state.state
		v.startupPRUpdated = state.updatedAt
	}
	for i := range v.PresentedPRs {
		state, ok := idx[prStateKey(v.PresentedPRs[i].URL)]
		if !ok {
			continue
		}
		v.PresentedPRs[i].State = state.state
		v.PresentedPRs[i].updatedAt = state.updatedAt
		if !state.updatedAt.IsZero() {
			v.PresentedPRs[i].UpdatedAt = state.updatedAt.Format("2006-01-02T15:04:05Z07:00")
		}
	}
	return v
}

func newestPRState(current string, currentAt time.Time, candidate string, candidateAt time.Time) (string, time.Time) {
	currentState := strings.TrimSpace(current)
	candidateState := strings.TrimSpace(candidate)
	if candidateState == "" {
		return current, currentAt
	}
	if currentState == "" {
		return candidate, candidateAt
	}
	// A GitHub PR cannot be reopened after it is merged. In particular, a
	// slower gh-pr-view request can return its older "open" observation after
	// the quick merged-PR search has completed. Wall-clock freshness cannot
	// make that lifecycle transition valid, so merged wins in either source
	// position before timestamps are considered.
	currentMerged := strings.EqualFold(currentState, "merged")
	candidateMerged := strings.EqualFold(candidateState, "merged")
	if currentMerged != candidateMerged {
		if currentMerged {
			return current, currentAt
		}
		return candidate, candidateAt
	}
	if candidateAt.IsZero() && !currentAt.IsZero() {
		return current, currentAt
	}
	if currentAt.IsZero() || !candidateAt.Before(currentAt) {
		return candidate, candidateAt
	}
	return current, currentAt
}

func prStateKey(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if ref, ok := githubPRRefFromURL(rawURL); ok {
		return "github:" + ref.key()
	}
	if ref, ok := gitlabMRRefFromURL(rawURL); ok {
		return "gitlab:" + ref.key()
	}
	return "url:" + rawURL
}

func samePRURL(a, b string) bool {
	aKey := prStateKey(a)
	return aKey != "" && aKey == prStateKey(b)
}

// lookupBranchLinkRow returns the web link + PR info for a (repoDir, branch)
// pair from a preloaded git_cache map (the snapshot hot path): it derives the
// cache key, reads the row from the map (nil == miss), and resolves through the
// shared core — which STILL schedules a background refresh on a stale/missing
// entry. A blank repoDir/branch — a detached HEAD, or an agent outside a git
// repo — resolves to no link.
func lookupBranchLinkRow(gitCache map[string]*db.GitCacheRow, repoDir, branch string) (url string, prNumber int, prURL, prState string, fetchedAt time.Time) {
	if repoDir == "" || branch == "" {
		return "", 0, "", "", time.Time{}
	}
	key := branchLinkCacheKey(repoDir, branch)
	return lookupBranchLinkFromCache(repoDir, branch, key, gitCache[key])
}

// lookupBranchLinkFromCache is the shared resolution core for a (repoDir,
// branch) pair given its already-loaded git_cache row (nil == cold miss). It
// NEVER shells out: on a missing or stale entry it schedules the async refresh
// and returns whatever the row held (empty on a cold miss, stale otherwise).
// The refresh side effect is load-bearing — it is what drives PR/branch state
// forward across the 2s poll — so both the singular and the batch caller route
// through here to keep it firing.
func lookupBranchLinkFromCache(repoDir, branch, key string, row *db.GitCacheRow) (url string, prNumber int, prURL, prState string, fetchedAt time.Time) {
	var info repoBranchInfo
	fresh := false
	if row != nil {
		if json.Unmarshal(row.Data, &info) == nil {
			fresh = time.Since(info.FetchedAt) < core.BranchLinkTTL
		}
	}
	if !fresh {
		scheduleBranchLinkRefresh(repoDir, branch, key)
	}
	return branchWebURL(info.RepoURL, info.DefaultBranch, branch),
		info.PRNumber, info.PRURL, info.PRState, info.FetchedAt
}

// scheduleBranchLinkRefresh kicks a single background git/gh
// resolution for a (repoDir, branch) pair, deduplicated by cache key —
// a second caller while one is already running is a no-op. Runs via
// goBackground so flow tests can drain it with WaitForBackgroundForTest.
func scheduleBranchLinkRefresh(repoDir, branch, key string) {
	// The gate goes HERE, above the gitInfoResolver seam, not only down at the
	// argv — so it holds for every resolver including a test fake, nothing
	// hostile ever reaches a subprocess, and a junk branch name cannot mint a
	// git_cache row. See safeBranchForGH for why this input is untrusted
	// despite looking daemon-derived.
	if !safeBranchForGH(repoDir, branch) {
		return
	}
	if _, busy := branchLinkInflight.LoadOrStore(key, struct{}{}); busy {
		return
	}
	goBackground(func() {
		defer branchLinkInflight.Delete(key)
		refreshBranchLink(repoDir, branch, key)
	})
}

// refreshBranchLink resolves a (repoDir, branch) pair through
// gitInfoResolver and writes the result — positive or negative — into
// the git_cache table. A non-GitHub repo (or a git failure) still
// writes an entry with an empty RepoURL so the dir isn't re-resolved
// on every snapshot; the TTL still lets it retry later.
func refreshBranchLink(repoDir, branch, key string) {
	info, ok := gitInfoResolver(repoDir, branch)
	if !ok {
		info = repoBranchInfo{Branch: branch}
	}
	info.FetchedAt = time.Now()
	// The check rollup travels with the PR fields but is cached per PR
	// identity, so every badge for this PR (branch, startup, presented,
	// on any agent row) reads one answer.
	if info.PRURL != "" && info.Checks != nil {
		checks := *info.Checks
		checks.PRState = info.PRState
		checks.FetchedAt = info.FetchedAt
		checks.Summary = resolvedChecksSummary(checks, checks.FetchedAt)
		savePRChecks(info.PRURL, checks)
	}
	if info.PRURL != "" && info.Reviews != nil {
		savePRReviewObservation(info.PRURL, *info.Reviews, info.FetchedAt)
	}
	if info.PRURL != "" && info.PRState != "" {
		savePresentedPRCache(presentedPRCacheKey(info.PRURL), info.PRURL, presentedPRInfo{
			Number: info.PRNumber, URL: info.PRURL, State: info.PRState, Title: info.PRTitle,
			FetchedAt: info.FetchedAt,
		}, info.FetchedAt)
	}
	data, err := json.Marshal(info)
	if err != nil {
		return
	}
	if err := db.SaveGitCache(key, data, info.FetchedAt); err != nil {
		slog.Warn("branchlinks: failed to cache resolution",
			"error", err, "repo", repoDir, "branch", branch, "module", "agentd")
	}
	// Mirror the PR snapshot onto the conv_branch_history rows for this
	// (repoDir, branch). The history table rides the resolution the
	// dashboard already pays for here — for an agent's active and
	// startup branches — rather than shelling out to `gh` itself.
	//
	// Gated off by default (branchHistoryPREnrichment) — v1 ships
	// branch history with empty PR columns. Only stamp when a PR was
	// actually found: `gh` is best-effort and regularly rate-limited,
	// and a failed `gh pr view` is indistinguishable from "no PR" —
	// both yield PRNumber 0. Stamping that zero would wipe a good
	// snapshot off a branch the agent has since moved away from (it
	// gets no further refresh), so a zero is treated as "no new info".
	// A merged or closed PR still reports a non-zero number, so genuine
	// state changes land.
	//
	// KNOWN LIMITATIONS (harmless while the flag is off; worth a look
	// before enabling it):
	//   - repo_dir provenance: a scan row stores the launch cwd while
	//     this resolver and the hook use the git worktree root. They
	//     agree for an agent launched at a repo/worktree root (the
	//     normal case) and CanonicalizeRepoDir collapses symlink/
	//     trailing-slash spellings, but a subdir launch still records
	//     two spellings — see CanonicalizeRepoDir's doc. The stamp then
	//     reaches whichever row's repo_dir matches the resolved dir;
	//     the other (cosmetic-dup) row keeps empty PR columns.
	//   - m4: the PRNumber>0 guard means a genuinely *deleted* PR is
	//     never cleared from a stale snapshot. Distinguishing "gh ran,
	//     found no PR" from "gh failed" (e.g. via `gh pr list` exit
	//     codes) would let only the former clear.
	if branchHistoryPREnrichment && info.PRNumber > 0 {
		if err := db.SetConvBranchHistoryPR(repoDir, branch, info.PRNumber, info.PRURL, info.PRState); err != nil {
			slog.Warn("branchlinks: failed to stamp branch-history PR",
				"error", err, "repo", repoDir, "branch", branch, "module", "agentd")
		}
	}
}

// branchLinkCacheKey derives the git_cache primary key for a
// (repoDir, branch) pair. The `bl_` prefix namespaces these entries
// away from the statusbar's bare repo-hash keys so the two never
// collide in the shared table.
func branchLinkCacheKey(repoDir, branch string) string {
	h := sha256.Sum256([]byte("branchlink\x00" + repoDir + "\x00" + branch))
	return "bl_" + hex.EncodeToString(h[:8])
}

// branchWebURL builds the GitHub web link for a branch: a compare view
// (default...branch — the branch's diff) for a feature branch, or a
// tree view for the default branch, where a compare against itself
// would be empty. Returns "" when the repo isn't on GitHub or the
// branch is unknown.
func branchWebURL(repoURL, defaultBranch, branch string) string {
	if repoURL == "" || branch == "" {
		return ""
	}
	// GitLab keeps its UI routes under `/-/`; everything that is not github.com
	// here came through a configured GitLab instance (resolveBranchLinkRepo),
	// so the host decides the grammar.
	sep := "/"
	if !isGitHubRepoURL(repoURL) {
		sep = "/-/"
	}
	if defaultBranch == "" || branch == defaultBranch {
		return repoURL + sep + "tree/" + escapeBranchPath(branch)
	}
	return repoURL + sep + "compare/" + escapeBranchPath(defaultBranch) + "..." + escapeBranchPath(branch)
}

// escapeBranchPath escapes a branch name for a URL path, segment by segment so
// its slashes stay path separators: a '#' or '?' in a branch name would
// otherwise end the path and send the link somewhere else.
func escapeBranchPath(branch string) string {
	segments := strings.Split(branch, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

// isGitHubRepoURL reports whether a repository web URL is on github.com.
func isGitHubRepoURL(repoURL string) bool {
	u, err := url.Parse(strings.TrimSpace(repoURL))
	return err == nil && strings.EqualFold(u.Host, "github.com")
}

// liveGitInfoResolver is the production gitInfoResolver: it shells out
// to `git` (origin remote, default branch) and `gh` (the branch's PR).
// Every call is best-effort — a missing `gh`, an unauthenticated `gh`,
// or a non-GitHub remote just yields fewer links, never an error.
//
// Which of the two resolutions runs is decided by whether the operator has
// configured the Git proxy (TCL-1169):
//
//   - configured — hardenedGitInfo, which validates the directory the way
//     resolveProxyRepo does, names the repository explicitly to `gh`, and
//     bounds the whole answer by agent.git_proxy.allowed_remotes;
//   - not configured — legacyGitInfo, the long-standing unbounded resolution.
//
// The split exists because the allow-list is the operator's DAEMON-WIDE
// statement about which repositories the daemon's credentials may reach, and
// this surface has no calling agent to read a per-agent one from: the dashboard
// renders every row on the operator's poll. A remote-scoped grant is therefore
// not a substitute here, and an operator who wrote neither has stated nothing —
// bounding them would blank the Branch column rather than protect it. So the
// hardening arrives with the configuration that gives it meaning. See
// branchlinks_repo.go for the gate itself.
func liveGitInfoResolver(repoDir, branch string) (repoBranchInfo, bool) {
	if repoDir == "" || branch == "" {
		return repoBranchInfo{}, false
	}
	// One config read decides both questions — which path to take, and, for the
	// hardened path, the policy it runs under. gitProxyHardeningActive() would
	// answer the first on its own, but it reloads the file, and this is a
	// background refresh that fires per (repoDir, branch) per TTL.
	cfg, err := config.Load()
	if err != nil {
		// Fail closed, the same way gitProxyHardeningActive does: a config that
		// cannot be read must not silently restore the unbounded path. With no
		// policy to run under there is nothing to resolve either, so the answer
		// is no links rather than legacy links.
		slog.Debug("branchlinks: refusing resolution, configuration unreadable",
			"error", err, "module", "agentd")
		return repoBranchInfo{}, false
	}
	if !cfg.GitProxyEnabled() {
		return legacyGitInfo(repoDir, branch)
	}
	return hardenedGitInfo(cfg.ResolvedGitProxy(), repoDir, branch)
}

// hardenedGitInfo resolves a branch's links through the repository gate. The
// directory selects nothing: the work-tree root is proved, the repository is
// read from that root's own remote and checked against the operator's
// allow-list, and `gh` is then told which repository to talk to rather than
// inferring it from a directory the agent controls.
func hardenedGitInfo(policy config.GitProxyConfig, repoDir, branch string) (repoBranchInfo, bool) {
	repo, ok := resolveBranchLinkRepo(context.Background(), policy, repoDir)
	if !ok {
		return repoBranchInfo{}, false
	}
	info := repoBranchInfo{
		RepoURL:       repo.RepoURL,
		Branch:        branch,
		DefaultBranch: repo.DefaultBranch,
	}
	if info.DefaultBranch == "" || branch != info.DefaultBranch {
		if repo.Forge == "gitlab" {
			// The merge request is read through the GitLab API with the proxy's
			// token; the project is the one the gate resolved, never the
			// directory's. See prs_gitlab.go.
			info.PRNumber, info.PRURL, info.PRState, info.PRTitle, info.Checks, info.Reviews = gitlabMRForBranch(policy, repo, branch)
			return info, true
		}
		// An explicit --repo, and a working directory that is not the agent's
		// (see runGH).
		// The guarantee is the flag: it names the repository outright, so gh
		// never runs its base-repo resolution and a repo-local
		// `remote.origin.gh-resolved` has nothing to influence. Same shape as
		// the presented-PR resolvers in prs.go.
		info.PRNumber, info.PRURL, info.PRState, info.PRTitle, info.Checks, info.Reviews = ghPRForBranch(repo.OwnerRepo, "", branch)
	}
	return info, true
}

// legacyGitInfo is the resolution for an operator who has not configured the
// Git proxy, see liveGitInfoResolver for why: the repository is whichever the
// work tree's origin names, with no allow-list. For pull requests see
// pullRequestRepo.
func legacyGitInfo(repoDir, branch string) (repoBranchInfo, bool) {
	repoURL := repoHTTPSFromRemote(gitInDir(repoDir, "remote", "get-url", "origin"))
	if repoURL == "" {
		// Not a GitHub repo (or no remote): nothing to link to.
		return repoBranchInfo{}, false
	}
	info := repoBranchInfo{
		RepoURL:       repoURL,
		Branch:        branch,
		DefaultBranch: gitDefaultBranch(repoDir),
	}
	// A PR lookup only makes sense for a non-default branch — the
	// default branch is the PR *target*, never its head. This also
	// skips the slowest call (`gh` hits the network) for the common
	// case of an agent sitting on main.
	if info.DefaultBranch == "" || branch != info.DefaultBranch {
		ownerRepo, headOwner := pullRequestRepo(repoDir, ownerRepoOf(repoURL), branch)
		info.PRNumber, info.PRURL, info.PRState, info.PRTitle, info.Checks, info.Reviews = ghPRForBranch(ownerRepo, headOwner, branch)
	}
	return info, true
}

// ownerRepoOf is what repoHTTPSFromRemote's address names, or "" when that is
// not exactly an owner and a repository: gh reads a third part as a host.
func ownerRepoOf(repoURL string) string {
	owner, repo, ok := strings.Cut(strings.TrimPrefix(repoURL, "https://github.com/"), "/")
	// A company's managed accounts are called name_company.
	if !ok || !isGitHubOwnerSlug(strings.Replace(owner, "_", "-", 1)) || !isGitHubRepoSlug(repo) {
		return ""
	}
	return owner + "/" + repo
}

// pullRequestRepo is where the pull requests of a work tree are, chosen as gh
// itself does (BaseRepo in its context/context.go): what gh repo set-default
// noted, else the first remote on GitHub in gh's order. When the branch is pushed
// elsewhere, to a fork, headOwner is the owner that a pull request must come from.
func pullRequestRepo(repoDir, origin, branch string) (ownerRepo, headOwner string) {
	if origin == "" {
		return "", ""
	}
	type remote struct{ name, repo string }
	var remotes []remote
	for line := range strings.Lines(gitInDir(repoDir, "remote", "-v")) {
		name, address, _ := strings.Cut(strings.TrimSpace(line), "\t")
		address, _, fetch := strings.Cut(address, " (fetch)")
		if repo := ownerRepoOf(repoHTTPSFromRemote(address)); fetch && repo != "" {
			remotes = append(remotes, remote{name, repo})
		}
	}
	order := []string{"upstream", "github", "origin"}
	slices.SortStableFunc(remotes, func(a, b remote) int {
		rank := func(r remote) uint { return uint(slices.Index(order, strings.ToLower(r.name))) } // others: -1, so last
		return cmp.Compare(rank(a), rank(b))
	})
	chosen := origin
	if len(remotes) > 0 {
		chosen = remotes[0].repo
	}
	for _, r := range remotes {
		noted := gitInDir(repoDir, "config", "--get", "remote."+r.name+".gh-resolved")
		if noted == "" {
			continue
		}
		if chosen = r.repo; noted != "base" {
			chosen = ownerRepoOf("https://github.com/" + noted)
		}
		break
	}
	setting := func(key string) string { return gitInDir(repoDir, "config", "--get", key) }
	pushed := []string{setting("branch." + branch + ".pushRemote"), setting("remote.pushDefault")}
	// A branch started from another one follows that one, and says nothing of
	// where it is pushed itself.
	if setting("branch."+branch+".merge") == "refs/heads/"+branch {
		pushed = append(pushed, setting("branch."+branch+".remote"))
	}
	head := origin
	for _, name := range pushed {
		if i := slices.IndexFunc(remotes, func(r remote) bool { return r.name == name }); i >= 0 {
			head = remotes[i].repo
			break
		}
	}
	if strings.EqualFold(chosen, head) {
		return chosen, ""
	}
	headOwner, _, _ = strings.Cut(head, "/")
	return chosen, headOwner
}

// runGH runs gh under a timeout and returns trimmed stdout, or "" on any
// failure (non-zero exit, timeout, binary missing). There is no folder to give:
// gh runs git where it stands, so it always stands in executil.NeutralDir, and
// what it should know of a repository is among its arguments.
func runGH(args ...string) string {
	out, err := runGHWithError(args...)
	if err != nil {
		return ""
	}
	return out
}

// runGHWithError is runGH's diagnostic form. It retains a short,
// single-line stderr detail so long-lived background pollers can distinguish
// missing binaries, authentication failures, and API/rate-limit errors without
// dumping an unbounded subprocess response into output.log.
func runGHWithError(args ...string) (string, error) {
	return runGHWithTimeout(branchLinkCmdTimeout, args...)
}

// runGHWithTimeout is runGHWithError under a caller-chosen timeout. A
// timeout is reported as "timed out after <timeout>", not the "signal:
// killed" of the context's kill, and a non-JSON error page on stdout is
// summarized into the error (see subprocessError). A gh call that would reach
// GitHub is refused while the shared rate-limit backoff holds (ghbackoff.go),
// and its outcome feeds that backoff.
func runGHWithTimeout(timeout time.Duration, args ...string) (string, error) {
	if err := gitHubBackoffGate(args); err != nil {
		return "", err
	}
	out, err := runWithTimeout(timeout, "gh", args...)
	noteGitHubResult(args, err)
	return out, err
}

func runWithTimeout(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = executil.NeutralDir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", subprocessError(ctx, timeout, err, stderr.String(), out)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitInDir asks git something in the work tree dir, which may be an agent's; see
// repogit.Ask. "" on failure.
func gitInDir(dir string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), branchLinkCmdTimeout)
	defer cancel()
	out, err := repogit.Ask(ctx, dir, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// gitDefaultBranch returns the repo's default branch — origin/HEAD's
// target when known, else whichever of main/master exists. "" when
// neither resolves.
func gitDefaultBranch(dir string) string {
	return gitDefaultBranchWith(func(args ...string) string { return gitInDir(dir, args...) })
}

// gitDefaultBranchWith is gitDefaultBranch over an injected git probe, so the
// hardened path can ask the same questions through the proxy's pinned
// invocation instead of a bare `git -C`. The two callers must keep agreeing on
// what "the default branch" means — the answer decides whether a branch gets a
// compare link or a tree link, and whether it is worth a `gh` call at all.
func gitDefaultBranchWith(probe func(args ...string) string) string {
	if ref := probe("symbolic-ref", "refs/remotes/origin/HEAD", "--short"); ref != "" {
		// ref looks like "origin/main" — take the segment after the last /.
		if i := strings.LastIndexByte(ref, '/'); i >= 0 && i+1 < len(ref) {
			return ref[i+1:]
		}
		return ref
	}
	for _, b := range []string{"main", "master"} {
		if probe("rev-parse", "--verify", "--quiet", "refs/heads/"+b) != "" {
			return b
		}
	}
	return ""
}

// ghPRForBranch returns the number, URL, state and CI check rollup of the
// pull request whose head is branch, via `gh pr list`. The state is
// lower-cased to open|draft|merged|closed. Returns zero values when there's no
// PR, gh isn't installed, or gh isn't authenticated — all best-effort.
//
// ownerRepo is the repository, resolved by the caller: gh is told which one it
// is and never picks one itself. Without one there is nothing to ask. headOwner
// is set when the branch lives in that owner's fork, see pullRequestRepo.
//
// statusCheckRollup rides this existing call rather than getting one of
// its own: the dashboard already pays for a `gh pr list` per branch PR per
// branchLinkTTL, and asking for one more JSON field is free next to a
// second network round-trip per PR.
func ghPRForBranch(ownerRepo, headOwner, branch string) (number int, url, state, title string, checks *prChecksInfo, reviews *prReviewObservation) {
	if ownerRepo == "" || !safeBranchForGH(ownerRepo, branch) {
		return 0, "", "", "", nil, nil
	}
	out := runGH(ghPRListArgs(ownerRepo, headOwner, branch, true)...)
	if out == "" {
		// The CI rollup is an enhancement; the PR link is not. A `gh` that
		// rejects the field (old version, or a host that doesn't serve it)
		// must not take the branch's PR number/URL/state down with it, so
		// retry once for the fields that predate this feature.
		number, url, state, checks = ghPRForBranchWithoutChecks(ownerRepo, headOwner, branch)
		return number, url, state, "", checks, nil
	}
	var prs []struct {
		Number  int    `json:"number"`
		URL     string `json:"url"`
		State   string `json:"state"`
		Title   string `json:"title"`
		IsDraft bool   `json:"isDraft"`
		ghPRHead
		StatusCheckRollup json.RawMessage `json:"statusCheckRollup"`
		ReviewDecision    string          `json:"reviewDecision"`
	}
	if json.Unmarshal([]byte(out), &prs) != nil {
		return 0, "", "", "", nil, nil
	}
	pick := -1
	for i := range prs {
		if !prs[i].isOf(headOwner) {
			continue
		}
		if strings.EqualFold(prs[i].State, "open") {
			pick = i
			break
		}
		if pick < 0 {
			pick = i
		}
	}
	if pick < 0 {
		return 0, "", "", "", nil, nil
	}
	resolved := parseStatusCheckRollup(prs[pick].StatusCheckRollup, time.Now())
	return prs[pick].Number, prs[pick].URL,
		prStateFromGH(prs[pick].State, prs[pick].IsDraft),
		truncateAuthoredPRTitle(prs[pick].Title), &resolved,
		prReviewDecisionFromGH(prs[pick].ReviewDecision)
}

// ghPRHead is where the branch of a pull request lives.
type ghPRHead struct {
	IsCrossRepository   bool `json:"isCrossRepository"`
	HeadRepositoryOwner struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
}

// isOf says whether that is the repository asked about, or with a headOwner,
// that owner's fork: gh pr list can only filter by the branch's name.
func (h ghPRHead) isOf(headOwner string) bool {
	if headOwner == "" {
		return !h.IsCrossRepository
	}
	return strings.EqualFold(h.HeadRepositoryOwner.Login, headOwner)
}

// ghPRListArgs builds the argv for a branch's pull-request lookup.
//
// `pr list --head <branch>`, NEVER `pr view <branch>`, and the difference is a
// security boundary rather than a preference. `gh pr view` accepts
// `<number> | <url> | <branch>` in one positional slot, so the branch string —
// which is agent-controlled, see safeBranchForGH — could select a pull request
// by id or, via a URL, RE-AIM THE CALL AT ANOTHER REPOSITORY, spending the
// operator's credential on a repo they never authorized. `--head` has no such
// overloading: it is a branch filter, so the worst a strange value can do is
// match nothing.
//
// Extracted so a test can pin exactly that: the branch must always appear as
// the VALUE of --head and never as a bare positional.
//
// rich selects the full field set. The fallback caller passes false and gets
// only the long-guaranteed fields, for the reason ghPRForBranchWithoutChecks
// gives: that retry exists because a `gh` rejected a field, so asking for more
// of the same would defeat it. isCrossRepository stays in both because without
// it a fork's identically-named branch is rendered as this branch's PR, which
// is a wrong answer rather than a missing enhancement.
//
// ownerRepo becomes the value of `--repo` and nothing else. It is
// daemon-resolved, read from the work tree's own remote, and the concern here is
// only that it stay in its own slot.
func ghPRListArgs(ownerRepo, headOwner, branch string, rich bool) []string {
	fields := "number,url,state,isCrossRepository"
	if rich {
		fields += ",isDraft,statusCheckRollup,reviewDecision,title"
	}
	limit := "10"
	if headOwner != "" {
		// Other forks have a branch of that name too.
		fields += ",headRepositoryOwner"
		limit = "30"
	}
	return []string{"pr", "list", "--head", branch, "--state", "all", "--limit", limit, "--json", fields, "--repo", ownerRepo}
}

// safeBranchForGH is the gate in front of every `gh` call this file makes, and
// it is a SECURITY boundary rather than hygiene.
//
// `branch` looks daemon-derived and is not. It arrives from
// agentwire.ResolveLocation, which reads it from `agent_workspace` — a row the
// agent's own status line writes verbatim through the ungated statusline
// broker — or from `conv_index.git_branch`, which is a free-form string lifted
// out of the transcript. Both are agent-controlled, so anything this hands to
// `gh` is attacker-chosen text.
//
// That matters because `gh pr view` accepts `<number> | <url> | <branch>`: a
// URL argument re-aims it at ANOTHER REPOSITORY and a bare number selects a
// pull request by id, which turned a branch string into a read of any pull
// request the operator's token can reach. Two changes close it, and both are
// needed:
//
//   - the caller above asks `gh pr list --head <branch>`, which has no
//     number-or-URL selector semantics to out-guess — `--head` is a branch
//     filter and nothing else;
//   - this gate, because a value beginning with `-` would still be read as a
//     flag in that position, and because refusing control characters,
//     whitespace, `..` and `HEAD` costs nothing and keeps the argv boring.
//
// validateBranchName is the same gate the git and github proxies put in front
// of every ref they accept; sharing it is deliberate, so a rule added there is
// not silently missing here.
func safeBranchForGH(ownerRepo, branch string) bool {
	if fault := validateBranchName(branch); fault != nil {
		slog.Debug("branchlinks: refusing a branch name that could re-aim gh",
			"repo", ownerRepo, "module", "agentd")
		return false
	}
	return true
}

// prStateFromGH folds `gh`'s separate state/isDraft pair into the single
// lower-case state string every PR badge in the dashboard is driven by.
// A draft is an open PR that isn't ready for review, so it gets its own
// state rather than sharing "open"'s green badge. Only open PRs can be
// drafts — a merged or closed PR keeps its terminal state even if GitHub
// still reports isDraft for it.
func prStateFromGH(state string, isDraft bool) string {
	normalized := strings.ToLower(strings.TrimSpace(state))
	if isDraft && normalized == "open" {
		return "draft"
	}
	return normalized
}

// ghPRForBranchWithoutChecks is ghPRForBranch's fallback: the pre-CI-badge
// query. Reached only when the richer one failed, which is also the case
// where a real "no PR here" answer is indistinguishable from a broken `gh`
// — so a failure here stays silent exactly as it did before.
//
// It deliberately asks for the long-guaranteed fields only — no isDraft.
// This retry exists precisely because a `gh` rejected a field, so adding
// another one that could be rejected too would defeat it. The cost is that
// a draft resolved down here renders as a plain open badge, which is what
// it did before drafts had a colour of their own.
func ghPRForBranchWithoutChecks(ownerRepo, headOwner, branch string) (int, string, string, *prChecksInfo) {
	if !safeBranchForGH(ownerRepo, branch) {
		return 0, "", "", nil
	}
	out := runGH(ghPRListArgs(ownerRepo, headOwner, branch, false)...)
	if out == "" {
		return 0, "", "", nil
	}
	var prs []struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
		State  string `json:"state"`
		ghPRHead
	}
	if json.Unmarshal([]byte(out), &prs) != nil {
		return 0, "", "", nil
	}
	pick := -1
	for i := range prs {
		if !prs[i].isOf(headOwner) {
			continue
		}
		if strings.EqualFold(prs[i].State, "open") {
			pick = i
			break
		}
		if pick < 0 {
			pick = i
		}
	}
	if pick < 0 {
		return 0, "", "", nil
	}
	slog.Debug("branchlinks: resolved PR without the CI rollup",
		"repo", ownerRepo, "pr", prs[pick].Number, "module", "agentd")
	// No isDraft in the minimal field set, so a draft that comes through here
	// renders as a plain open badge — main's documented trade for keeping the
	// fallback able to fall back.
	return prs[pick].Number, prs[pick].URL, prStateFromGH(prs[pick].State, false), nil
}

// repoHTTPSFromRemote normalises a git remote URL to its GitHub web
// base (https://github.com/owner/repo). Returns "" for a non-GitHub
// host — the dashboard then renders the branch as plain text rather
// than guessing a host-specific URL scheme.
func repoHTTPSFromRemote(remote string) string {
	remote = strings.TrimSpace(remote)
	var path string
	switch {
	case strings.HasPrefix(remote, "git@github.com:"):
		path = strings.TrimPrefix(remote, "git@github.com:")
	case strings.HasPrefix(remote, "ssh://git@github.com/"):
		path = strings.TrimPrefix(remote, "ssh://git@github.com/")
	case strings.HasPrefix(remote, "https://github.com/"):
		path = strings.TrimPrefix(remote, "https://github.com/")
	case strings.HasPrefix(remote, "http://github.com/"):
		path = strings.TrimPrefix(remote, "http://github.com/")
	default:
		return ""
	}
	path = strings.Trim(strings.TrimSuffix(strings.TrimSpace(path), ".git"), "/")
	if path == "" {
		return ""
	}
	return "https://github.com/" + path
}
