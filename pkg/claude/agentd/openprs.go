package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

const (
	authoredOpenPRCachePrefix = "authored_open_prs_v1_"
	// This is the dashboard's one daemon-wide PR poll. It replaces the former
	// separate 10-second merged-PR search, so keep that faster cadence while
	// sharing its result across the footer and Groups surfaces.
	authoredOpenPRPollInterval = 10 * time.Second
	authoredOpenPRMaxBackoff   = 5 * time.Minute
	authoredOpenPRLimit        = 100
	authoredOpenPRTitleMax     = 240
	// authoredRecentPRLimit bounds the second (recently closed/merged) search.
	// The recent list is a "what did I just land" glance, not an archive, so it
	// stays well below the open-PR page size.
	authoredRecentPRLimit = 50
	// authoredOpenPRSearchTimeout bounds the poll's gh subprocess. One search
	// already takes ~6s on GitHub, which itself gives up at ~10s; the shared
	// 12s branchLinkCmdTimeout killed gh before slow networks got GitHub's
	// answer back, so this only adds headroom for network latency.
	authoredOpenPRSearchTimeout = 20 * time.Second
)

// One GraphQL search returns the operator's cross-repository PR list and the
// head commit's check rollup. That keeps this daemon-wide feature at one
// GitHub request per poll instead of one gh subprocess per open PR.
//
// The open search is a shared fragment because BOTH query shapes below embed
// it, and the two-search shape is the one a default configuration actually
// runs — a second copy would silently drift the moment someone edited the
// rollup selection here.
//
// contexts(first:100) is GitHub's page limit. A PR with more check contexts
// than that has its remaining pages read afterwards, one PR at a time and only
// for the PRs that need it (authoredPRRollupPages), so the common case stays
// one request.
const authoredOpenPRSearchFragment = `  search(query:$q,type:ISSUE,first:$first){
    issueCount
    nodes{
      ... on PullRequest{
        number title url isDraft updatedAt reviewDecision
        repository{nameWithOwner isArchived}
        commits(last:1){nodes{commit{oid statusCheckRollup{state contexts(first:100){totalCount pageInfo{hasNextPage endCursor} nodes{` +
	rollupContextSelection + `}}}}}}
      }
    }
  }`

// rollupContextSelection is one status-check context, shared by the search
// and the follow-up page read so the two cannot drift. The workflow name and
// event are part of a check's identity (see latestRollupNodes); they are a nested object,
// not a connection, so it adds nothing to the query's cost.
const rollupContextSelection = `
          __typename
          ... on CheckRun{name status conclusion detailsUrl startedAt completedAt checkSuite{workflowRun{event workflow{name}}}}
          ... on StatusContext{context state targetUrl description createdAt}
        `

// authoredPRRollupPageQuery reads one further page of a head commit's
// contexts. It addresses the commit by oid, not the PR, so a push landing
// between the search and this read cannot mix two commits' checks.
const authoredPRRollupPageQuery = `query($owner:String!,$name:String!,$oid:GitObjectID!,$after:String!){
  repository(owner:$owner,name:$name){object(oid:$oid){... on Commit{statusCheckRollup{contexts(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{` +
	rollupContextSelection + `}}}}}}
}`

const authoredOpenPRGraphQLQuery = "query($q:String!,$first:Int!){\n" +
	authoredOpenPRSearchFragment + "\n}"

// authoredOpenPRReviewsSelection is the reviewer list spliced into the open
// search right after reviewDecision when reviews are due (see prreviews.go).
// It is a connection, so it costs one GraphQL point per search; the scalar
// reviewDecision before it costs nothing and rides every tick.
const authoredOpenPRReviewsSelection = `
        latestOpinionatedReviews(first:20){nodes{state url submittedAt author{__typename login}}}`

// withAuthoredOpenPRReviews widens a search query to fetch reviewer lists.
func withAuthoredOpenPRReviews(query string) string {
	return strings.Replace(query, "updatedAt reviewDecision", "updatedAt reviewDecision"+authoredOpenPRReviewsSelection, 1)
}

// authoredRecentPRGraphQLQuery adds a second aliased search when the "recently
// closed" window is enabled, so the poller still makes ONE GitHub request per
// tick. Closed pull requests deliberately carry no check rollup: CI state on
// something already merged or abandoned is noise, and the rollup is the
// expensive half of the response.
const authoredRecentPRGraphQLQuery = "query($q:String!,$first:Int!,$qr:String!,$rfirst:Int!){\n" +
	authoredOpenPRSearchFragment + "\n" + authoredRecentPRSearchFragment + "\n}"

// authoredRecentPRSearchFragment is the recently closed search, shared with
// the tracked-authors query (trackedprs.go) for the same reason as the open
// fragment.
const authoredRecentPRSearchFragment = `  recent: search(query:$qr,type:ISSUE,first:$rfirst){
    issueCount
    nodes{
      ... on PullRequest{
        number title url isDraft updatedAt state mergedAt closedAt
        repository{nameWithOwner isArchived}
      }
    }
  }`

type dashboardAuthoredOpenPR struct {
	Number     int              `json:"number"`
	URL        string           `json:"url"`
	Title      string           `json:"title"`
	Repository string           `json:"repository"`
	Local      bool             `json:"local,omitempty"`
	Draft      bool             `json:"draft,omitempty"`
	UpdatedAt  string           `json:"updated_at,omitempty"`
	Checks     *prChecksSummary `json:"checks,omitempty"`
	AgentID    string           `json:"agent_id,omitempty"`
	AgentTitle string           `json:"agent_title,omitempty"`
	// State and ClosedAt are populated only for the recently closed list:
	// "merged" or "closed", and the RFC3339 instant it reached that state.
	// Items in the open list leave both empty.
	State    string `json:"state,omitempty"`
	ClosedAt string `json:"closed_at,omitempty"`
	// Archived marks a PR whose repository is archived. The searches keep
	// returning such PRs, so every shared cache (and with it the Groups
	// badges) sees them as before; only the footer popover's lists drop them,
	// at snapshot time (withoutArchivedPRs).
	Archived bool `json:"archived,omitempty"`
	// Conflicts marks a merge request GitLab reports as conflicting with its
	// target (openmrs.go); it always needs attention. GitHub rows never set it.
	Conflicts bool `json:"conflicts,omitempty"`
	// Author is the merge request's author on a project-wide Open MRs tab
	// (openmrs.go). Rows of your own leave it empty.
	Author string `json:"author,omitempty"`
	// Reviews is stamped from the per-PR review cache at snapshot time, open
	// items only (prreviews.go).
	Reviews *core.PrReviewSummary `json:"reviews,omitempty"`
	// reviewObs is the search's review observation for this PR, handed from
	// the resolver to the poller, which merges it into that cache.
	reviewObs *prReviewObservation
}

// locallyKnownPR is a PR candidate learned from an agent's branch/startup
// links or an explicit presentation. Title is optional and comes only from the GitHub metadata cache.
type locallyKnownPR struct {
	URL   string
	Title string
}

type dashboardAuthoredOpenPRs struct {
	Available bool                      `json:"available"`
	Login     string                    `json:"login,omitempty"`
	SearchURL string                    `json:"search_url,omitempty"`
	UpdatedAt string                    `json:"updated_at,omitempty"`
	Total     int                       `json:"total"`
	Truncated bool                      `json:"truncated,omitempty"`
	Items     []dashboardAuthoredOpenPR `json:"items"`
	// AlwaysShow mirrors config dashboard.always_show_open_prs. It is
	// resolved when the SNAPSHOT is built, not when the cache is written, so
	// toggling the knob takes effect on the next dashboard poll instead of
	// waiting for the next GitHub search.
	AlwaysShow bool `json:"always_show"`
	// Recent carries pull requests merged or closed inside the configured
	// window (dashboard.recent_pr_window_days), newest first. Empty when the
	// window is 0 (filter disabled). It is a separate list, never merged into
	// Items, so the open-PR count and filters stay about open work.
	Recent []dashboardAuthoredOpenPR `json:"recent"`
	// RecentWindowDays is the resolved lookback the Recent list was built
	// with. 0 means the "recently closed" filter is off.
	RecentWindowDays int `json:"recent_window_days"`
	// RecentSearchURL is the GitHub search escape hatch for the recent list,
	// mirroring SearchURL for the open one.
	RecentSearchURL string `json:"recent_search_url,omitempty"`
	// RecentTruncated reports that GitHub matched more closed pull requests in
	// the window than authoredRecentPRLimit returned. The popover says so
	// rather than presenting the cap as a complete count — the search is
	// ordered by last update, so a truncated page is not even "the N most
	// recently closed".
	RecentTruncated bool `json:"recent_truncated,omitempty"`
	// Error is set only on a tracked author's list (trackedprs.go) whose
	// last search GitHub refused, e.g. a login that does not exist.
	Error string `json:"error,omitempty"`
}

var authoredOpenPRResolver = liveAuthoredOpenPRResolver

// authoredOpenPRActiveLogin is deliberately process-local. A daemon restart
// publishes no durable PR cache until this process has successfully resolved
// the active credential and refreshed it; that prevents a previous gh user's
// private titles/repositories leaking after an auth switch or token change.
var authoredOpenPRActiveLogin struct {
	sync.RWMutex
	login string
}

func startAuthoredOpenPRPoller(stop <-chan struct{}) {
	go func() {
		timer := time.NewTimer(0)
		defer timer.Stop()
		failures := 0
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
				started := time.Now()
				err := pollAuthoredOpenPRs()
				delay := authoredOpenPRPollInterval
				if errors.Is(err, errGitHubBackoff) {
					// Paused by the shared rate-limit backoff, which logged it:
					// wait it out rather than counting a failure.
					remaining, _ := gitHubBackoffRemaining(time.Now())
					delay = max(delay, remaining)
				} else if err != nil {
					failures++
					delay = authoredOpenPRRetryDelay(failures)
					if failures == 1 || delay > authoredOpenPRRetryDelay(failures-1) {
						slog.Warn("open-prs: GitHub search failed; keeping last good cache",
							"error", err, "kind", classifyGHError(err), "consecutive_failures", failures,
							"duration", time.Since(started).Round(time.Millisecond),
							"retry_in", delay, "module", "agentd")
					}
				} else if failures > 0 {
					slog.Info("open-prs: GitHub search recovered",
						"previous_failures", failures, "module", "agentd")
					failures = 0
				}
				timer.Reset(delay)
			}
		}
	}()
}

func authoredOpenPRRetryDelay(failures int) time.Duration {
	if failures <= 0 {
		return authoredOpenPRPollInterval
	}
	delay := authoredOpenPRPollInterval
	for range min(failures, 5) {
		delay *= 2
	}
	return min(delay, authoredOpenPRMaxBackoff)
}

func pollAuthoredOpenPRs() error {
	view, err := authoredOpenPRResolver()
	if err != nil {
		return err
	}
	now := time.Now()
	view.Available = true
	view.UpdatedAt = now.Format(time.RFC3339)
	if view.Items == nil {
		view.Items = []dashboardAuthoredOpenPR{}
	}
	shareAuthoredPRView(view, now)
	if !isGitHubOwnerSlug(view.Login) {
		return fmt.Errorf("resolver returned invalid GitHub login")
	}
	data, err := json.Marshal(view)
	if err != nil {
		return fmt.Errorf("encode authored open PR cache: %w", err)
	}
	if err := db.SaveGitCache(authoredOpenPRCacheKey(view.Login), data, now); err != nil {
		return fmt.Errorf("save authored open PR cache: %w", err)
	}
	setAuthoredOpenPRActiveLogin(view.Login)
	return nil
}

// shareAuthoredPRView writes one search result into the shared per-PR state,
// check and review caches every other PR surface reads, and reconciles
// presented PR rows with it.
func shareAuthoredPRView(view dashboardAuthoredOpenPRs, now time.Time) {
	for i := range view.Items {
		state := "open"
		if view.Items[i].Draft {
			state = "draft"
		}
		savePresentedPRCache(presentedPRCacheKey(view.Items[i].URL), view.Items[i].URL, presentedPRInfo{
			Title: view.Items[i].Title, Number: view.Items[i].Number, URL: view.Items[i].URL, State: state, FetchedAt: now,
		}, now)
		if obs := view.Items[i].reviewObs; obs != nil {
			savePRReviewObservation(view.Items[i].URL, *obs, now)
		}
		if view.Items[i].Checks == nil {
			continue
		}
		info := prChecksInfo{
			Summary:   *view.Items[i].Checks,
			PRState:   state,
			FetchedAt: now,
		}
		// The resolver saved the full check list already. Do not overwrite it
		// with this summary-only projection if that save was successful.
		if cached, ok := loadPRChecks(view.Items[i].URL); !ok || len(cached.Checks) == 0 {
			savePRChecks(view.Items[i].URL, info)
		}
	}
	for i := range view.Recent {
		savePresentedPRCache(presentedPRCacheKey(view.Recent[i].URL), view.Recent[i].URL, presentedPRInfo{
			Title: view.Recent[i].Title, Number: view.Recent[i].Number, URL: view.Recent[i].URL,
			State: view.Recent[i].State, FetchedAt: now,
		}, now)
	}
	applyAuthoredStatesToPresentedPRs(view)
}

// applyAuthoredStatesToPresentedPRs keeps the durable presented-PR lifecycle
// aligned with the shared observation cache. Terminal observations start the
// badge's expiry grace period; open/draft observations also matter because a
// closed (but not merged) GitHub PR can be reopened. UpdateAgentPRState owns
// the race guards, including the rule that merged can never regress.
func applyAuthoredStatesToPresentedPRs(view dashboardAuthoredOpenPRs) {
	observed := make(map[string]string, len(view.Items)+len(view.Recent))
	for _, pr := range view.Items {
		state := "open"
		if pr.Draft {
			state = "draft"
		}
		observed[prStateKey(pr.URL)] = state
	}
	for _, pr := range view.Recent {
		if core.IsTerminalPresentedPRState(pr.State) {
			observed[prStateKey(pr.URL)] = strings.ToLower(strings.TrimSpace(pr.State))
		}
	}
	applyObservedStatesToPresentedPRs(observed, "open-prs")
}

// applyObservedStatesToPresentedPRs writes GitHub state observations, keyed
// by prStateKey, onto every visible agent_prs row for the same PR. source
// prefixes the log lines.
func applyObservedStatesToPresentedPRs(observed map[string]string, source string) {
	if len(observed) == 0 {
		return
	}
	all, err := listVisiblePresentedPRs()
	if err != nil {
		slog.Warn(source+": failed to reconcile presented PR rows", "error", err, "module", "agentd")
		return
	}
	for _, rows := range all {
		for _, row := range rows {
			state, ok := observed[prStateKey(row.PRURL)]
			if !ok || strings.EqualFold(row.State, state) {
				continue
			}
			if _, err := db.UpdateAgentPRState(row.AgentID, row.PRURL, state); err != nil {
				slog.Warn(source+": failed to apply state to presented PR",
					"error", err, "agent_id", row.AgentID, "url", row.PRURL,
					"state", state, "module", "agentd")
			}
		}
	}
}

func liveAuthoredOpenPRResolver() (dashboardAuthoredOpenPRs, error) {
	login, ok := cachedGitHubLogin()
	if !ok {
		setAuthoredOpenPRActiveLogin("")
		return dashboardAuthoredOpenPRs{}, errGitHubLoginUnresolved()
	}
	// Switch the snapshot's cache namespace as soon as the local credential
	// identity is known, before the network search. If the request then fails,
	// the old identity's private metadata is already hidden; a prior cache for
	// this same identity may still be served while the poller retries.
	setAuthoredOpenPRActiveLogin(login)
	cfg, _ := config.Load()
	windowDays := cfg.RecentPRWindowDays()
	// Even when the footer's recent filter is disabled, fetch one day of
	// terminal authored PRs. Groups uses the same response to retire merged
	// badges, replacing its former independent GitHub Search poll.
	fetchWindowDays := max(windowDays, 1)
	now := time.Now()
	withReviews := authoredOpenPRReviewsDue(now)
	out, err := runInDirWithTimeout("", authoredOpenPRSearchTimeout, "gh", authoredPRSearchArgs(login, fetchWindowDays, now, withReviews)...)
	if err != nil {
		return dashboardAuthoredOpenPRs{}, err
	}
	view, checksByURL, err := decodeAuthoredOpenPRGraphQL([]byte(out), login)
	if err != nil {
		return dashboardAuthoredOpenPRs{}, err
	}
	if withReviews {
		authoredOpenPRReviewsFetchedAt.Store(now.UnixNano())
	}
	view.RecentWindowDays = fetchWindowDays
	for rawURL, info := range checksByURL {
		savePRChecks(rawURL, info)
	}
	return view, nil
}

// authoredPRSearchArgs builds the `gh api graphql` argv for one poll. It is
// separated from the subprocess call so the query selection, the search
// qualifiers and the date arithmetic are unit-testable — a typo in `qr=`
// would otherwise only show up as a silently empty recent list in production.
// Every value lands in argv, never in a shell string.
//
// withReviews adds each open PR's reviewer list (one extra GraphQL point); the
// caller asks for it only every authoredOpenPRReviewInterval.
func authoredPRSearchArgs(login string, windowDays int, now time.Time, withReviews bool) []string {
	query := authoredOpenPRGraphQLQuery
	extra := []string(nil)
	if windowDays > 0 {
		// GitHub's `closed:` qualifier is whole-UTC-day granularity, so the
		// bound is a date. The snapshot re-filters to the exact instant window
		// (filterRecentAuthoredPRs), which keeps a same-day close visible
		// without this query having to reason about hours.
		since := now.UTC().AddDate(0, 0, -windowDays).Format("2006-01-02")
		query = authoredRecentPRGraphQLQuery
		extra = []string{
			"-f", "qr=author:" + login + " is:closed type:pr closed:>=" + since + " sort:updated-desc",
			"-F", "rfirst=" + strconv.Itoa(authoredRecentPRLimit),
		}
	}
	if withReviews {
		query = withAuthoredOpenPRReviews(query)
	}
	args := []string{
		"api", "--hostname", "github.com", "graphql",
		"-f", "query=" + query,
		"-f", "q=author:" + login + " is:open type:pr sort:updated-desc",
		"-F", "first=" + strconv.Itoa(authoredOpenPRLimit),
	}
	return append(args, extra...)
}

func decodeAuthoredOpenPRGraphQL(data []byte, login string) (dashboardAuthoredOpenPRs, map[string]prChecksInfo, error) {
	var payload struct {
		Data struct {
			Search struct {
				IssueCount int `json:"issueCount"`
				Nodes      []struct {
					Number    int    `json:"number"`
					Title     string `json:"title"`
					URL       string `json:"url"`
					IsDraft   bool   `json:"isDraft"`
					UpdatedAt string `json:"updatedAt"`
					// ReviewDecision is always selected; the reviewer list
					// only on review ticks, so nil means "not fetched".
					ReviewDecision           string `json:"reviewDecision"`
					LatestOpinionatedReviews *struct {
						Nodes []struct {
							State       string `json:"state"`
							URL         string `json:"url"`
							SubmittedAt string `json:"submittedAt"`
							Author      *struct {
								Typename string `json:"__typename"`
								Login    string `json:"login"`
							} `json:"author"`
						} `json:"nodes"`
					} `json:"latestOpinionatedReviews"`
					Repository struct {
						NameWithOwner string `json:"nameWithOwner"`
						IsArchived    bool   `json:"isArchived"`
					} `json:"repository"`
					Commits struct {
						Nodes []struct {
							Commit struct {
								OID               string `json:"oid"`
								StatusCheckRollup *struct {
									State    string `json:"state"`
									Contexts struct {
										TotalCount int                `json:"totalCount"`
										PageInfo   rollupContextsPage `json:"pageInfo"`
										Nodes      []json.RawMessage  `json:"nodes"`
									} `json:"contexts"`
								} `json:"statusCheckRollup"`
							} `json:"commit"`
						} `json:"nodes"`
					} `json:"commits"`
				} `json:"nodes"`
			} `json:"search"`
			Recent struct {
				IssueCount int `json:"issueCount"`
				Nodes      []struct {
					Number     int    `json:"number"`
					Title      string `json:"title"`
					URL        string `json:"url"`
					IsDraft    bool   `json:"isDraft"`
					UpdatedAt  string `json:"updatedAt"`
					State      string `json:"state"`
					MergedAt   string `json:"mergedAt"`
					ClosedAt   string `json:"closedAt"`
					Repository struct {
						NameWithOwner string `json:"nameWithOwner"`
						IsArchived    bool   `json:"isArchived"`
					} `json:"repository"`
				} `json:"nodes"`
			} `json:"recent"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return dashboardAuthoredOpenPRs{}, nil, fmt.Errorf("decode authored open PR search: %w", err)
	}
	if len(payload.Errors) > 0 {
		return dashboardAuthoredOpenPRs{}, nil, fmt.Errorf("authored open PR search: %s", payload.Errors[0].Message)
	}
	now := time.Now()
	view := dashboardAuthoredOpenPRs{
		Available: true,
		Login:     login,
		SearchURL: "https://github.com/pulls?q=" + url.QueryEscape("is:open is:pr archived:false author:"+login),
		Total:     payload.Data.Search.IssueCount,
		Truncated: payload.Data.Search.IssueCount > authoredOpenPRLimit,
		Items:     []dashboardAuthoredOpenPR{},
		Recent:    []dashboardAuthoredOpenPR{},
	}
	checksByURL := make(map[string]prChecksInfo)
	for _, node := range payload.Data.Search.Nodes {
		ref, ok := githubPRRefFromURL(node.URL)
		if !ok || node.Number <= 0 || ref.number != node.Number {
			continue
		}
		item := dashboardAuthoredOpenPR{
			Number: node.Number, URL: strings.TrimSpace(node.URL), Title: truncateAuthoredPRTitle(node.Title),
			Repository: ref.repo, Draft: node.IsDraft, UpdatedAt: node.UpdatedAt,
			Archived: node.Repository.IsArchived,
		}
		if len(node.Commits.Nodes) > 0 && node.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
			commit := node.Commits.Nodes[0].Commit
			contexts := commit.StatusCheckRollup.Contexts
			nodes := contexts.Nodes
			if contexts.PageInfo.HasNextPage {
				nodes = authoredPRRollupPages(ref.repo, commit.OID, contexts.PageInfo.EndCursor, nodes)
			}
			if len(nodes) > prChecksMaxRuns {
				nodes = nodes[:prChecksMaxRuns]
			}
			raw, _ := json.Marshal(nodes)
			info := parseStatusCheckRollup(raw, now)
			reconcileTruncatedPRChecks(&info.Summary, commit.StatusCheckRollup.State,
				contexts.TotalCount, len(nodes))
			info.PRState = "open"
			item.Checks = &info.Summary
			checksByURL[item.URL] = info
		}
		obs := &prReviewObservation{
			Decision: normalizePRReviewDecision(node.ReviewDecision),
		}
		if node.LatestOpinionatedReviews != nil {
			obs.ReviewersFetched = true
			for _, r := range node.LatestOpinionatedReviews.Nodes {
				if r.Author == nil {
					continue
				}
				if reviewer, ok := normalizePRReviewer(r.Author.Login, r.State, r.URL, r.SubmittedAt,
					r.Author.Typename == "Bot"); ok {
					obs.Reviewers = append(obs.Reviewers, reviewer)
				}
			}
		}
		item.reviewObs = obs
		view.Items = append(view.Items, item)
	}
	sortAuthoredOpenPRs(view.Items)
	for _, node := range payload.Data.Recent.Nodes {
		ref, ok := githubPRRefFromURL(node.URL)
		if !ok || node.Number <= 0 || ref.number != node.Number {
			continue
		}
		state := "closed"
		closedAt := strings.TrimSpace(node.ClosedAt)
		if strings.EqualFold(strings.TrimSpace(node.State), "MERGED") {
			state = "merged"
			if merged := strings.TrimSpace(node.MergedAt); merged != "" {
				closedAt = merged
			}
		}
		view.Recent = append(view.Recent, dashboardAuthoredOpenPR{
			Number: node.Number, URL: strings.TrimSpace(node.URL),
			Title: truncateAuthoredPRTitle(node.Title), Repository: ref.repo,
			Draft: node.IsDraft, UpdatedAt: node.UpdatedAt,
			State: state, ClosedAt: closedAt, Archived: node.Repository.IsArchived,
		})
	}
	view.RecentTruncated = payload.Data.Recent.IssueCount > authoredRecentPRLimit
	// Newest first: the recent list answers "what did I just land", so recency
	// is the only useful order — unlike the open list, nothing here needs
	// activity ordering.
	sort.SliceStable(view.Recent, func(i, j int) bool {
		return view.Recent[i].ClosedAt > view.Recent[j].ClosedAt
	})
	return view, checksByURL, nil
}

// truncateAuthoredPRTitle bounds a PR title before it reaches the snapshot,
// so one pathological title cannot bloat every dashboard poll.
func truncateAuthoredPRTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if len(title) > authoredOpenPRTitleMax {
		return title[:authoredOpenPRTitleMax] + "…"
	}
	return title
}

// sortAuthoredOpenPRs keeps rows fixed as CI and activity timestamps change.
func sortAuthoredOpenPRs(items []dashboardAuthoredOpenPR) {
	sort.Slice(items, func(i, j int) bool {
		ri, rj := strings.ToLower(items[i].Repository), strings.ToLower(items[j].Repository)
		if ri != rj {
			return ri < rj
		}
		return items[i].Number < items[j].Number
	})
}

// reconcileTruncatedPRChecks squares a summary built from the read contexts
// with GitHub's totalCount when the read stopped short of it (more contexts
// than prChecksMaxRuns, or a page read that failed).
//
// GitHub's aggregate rollup state is not trusted to paint the badge red: it
// counts superseded runs, so a job cancelled and then re-run green keeps a
// passing PR at FAILURE. Only a check that was read and failed makes the
// summary failing. A SUCCESS aggregate is trusted, because every context
// then passed, superseded ones included; anything else leaves the summary
// marked Incomplete, which the badge shows as "too many checks, see GitHub".
func reconcileTruncatedPRChecks(summary *prChecksSummary, rollupState string, total, read int) {
	if summary == nil || total <= read {
		return
	}
	unread := total - read
	if strings.EqualFold(strings.TrimSpace(rollupState), "SUCCESS") {
		summary.Total += unread
		summary.Passed += unread
		return
	}
	summary.Incomplete = true
	summary.Read = read
	summary.Reported = total
	if summary.Failed == 0 {
		// Unread checks may still be running or may have failed: neither green
		// nor red can be claimed, and pending keeps CI triggers from firing.
		summary.State = "pending"
	}
}

// rollupContextsPage is a contexts connection's pageInfo.
type rollupContextsPage struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

// authoredPRRollupPageFetcher reads one further page of a commit's contexts.
// It is the subprocess seam for the follow-up reads; tests swap it.
var authoredPRRollupPageFetcher = liveAuthoredPRRollupPage

// authoredPRRollupPages appends the pages after cursor to nodes until the
// commit has none left or prChecksMaxRuns is reached. A failed page read
// keeps what was read: the caller then sees fewer contexts than totalCount
// and marks the summary incomplete.
func authoredPRRollupPages(repo, oid, cursor string, nodes []json.RawMessage) []json.RawMessage {
	if oid == "" || cursor == "" {
		return nodes
	}
	for len(nodes) < prChecksMaxRuns {
		page, info, err := authoredPRRollupPageFetcher(repo, oid, cursor)
		if err != nil {
			slog.Warn("open-prs: failed to read further check contexts",
				"error", err, "repo", repo, "module", "agentd")
			return nodes
		}
		nodes = append(nodes, page...)
		if !info.HasNextPage || info.EndCursor == "" || len(page) == 0 {
			return nodes
		}
		cursor = info.EndCursor
	}
	return nodes
}

func liveAuthoredPRRollupPage(repo, oid, cursor string) ([]json.RawMessage, rollupContextsPage, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return nil, rollupContextsPage{}, fmt.Errorf("bad repository %q", repo)
	}
	out, err := runInDirWithTimeout("", authoredOpenPRSearchTimeout, "gh", "api", "--hostname", "github.com", "graphql",
		"-f", "query="+authoredPRRollupPageQuery,
		"-f", "owner="+owner, "-f", "name="+name, "-f", "oid="+oid, "-f", "after="+cursor)
	if err != nil {
		return nil, rollupContextsPage{}, err
	}
	return decodeAuthoredPRRollupPage([]byte(out))
}

func decodeAuthoredPRRollupPage(data []byte) ([]json.RawMessage, rollupContextsPage, error) {
	var payload struct {
		Data struct {
			Repository *struct {
				Object *struct {
					StatusCheckRollup *struct {
						Contexts struct {
							PageInfo rollupContextsPage `json:"pageInfo"`
							Nodes    []json.RawMessage  `json:"nodes"`
						} `json:"contexts"`
					} `json:"statusCheckRollup"`
				} `json:"object"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, rollupContextsPage{}, fmt.Errorf("decode check contexts page: %w", err)
	}
	if len(payload.Errors) > 0 {
		return nil, rollupContextsPage{}, fmt.Errorf("check contexts page: %s", payload.Errors[0].Message)
	}
	repo := payload.Data.Repository
	if repo == nil || repo.Object == nil || repo.Object.StatusCheckRollup == nil {
		return nil, rollupContextsPage{}, fmt.Errorf("check contexts page: commit has no rollup")
	}
	contexts := repo.Object.StatusCheckRollup.Contexts
	return contexts.Nodes, contexts.PageInfo, nil
}

func loadAuthoredOpenPRsSnapshot(cfg *config.Config) dashboardAuthoredOpenPRs {
	blank := func() dashboardAuthoredOpenPRs {
		return dashboardAuthoredOpenPRs{
			Items:      []dashboardAuthoredOpenPR{},
			Recent:     []dashboardAuthoredOpenPR{},
			AlwaysShow: cfg.AlwaysShowOpenPRs(),
		}
	}
	view := blank()
	authoredOpenPRActiveLogin.RLock()
	login := authoredOpenPRActiveLogin.login
	authoredOpenPRActiveLogin.RUnlock()
	if !isGitHubOwnerSlug(login) {
		return view
	}
	row, err := db.LoadGitCache(authoredOpenPRCacheKey(login))
	if err != nil || row == nil || json.Unmarshal(row.Data, &view) != nil {
		return blank()
	}
	if !strings.EqualFold(view.Login, login) {
		return blank()
	}
	if view.Items == nil {
		view.Items = []dashboardAuthoredOpenPR{}
	}
	// The two knobs are resolved here rather than at poll time so a config
	// change lands on the next 2-second dashboard poll instead of waiting for
	// the next GitHub search. Narrowing the window therefore takes effect
	// immediately; widening it still needs a poll to fetch the older PRs.
	view.AlwaysShow = cfg.AlwaysShowOpenPRs()
	return applyRecentPRWindow(view, cfg, login)
}

// applyRecentPRWindow trims a cached list's recently closed PRs to the
// configured window. A widened window cannot be honoured from a cache fetched
// under the old one, so the snapshot advertises the narrower of the two until
// the poller catches up — better than promising 14 days and listing 3.
func applyRecentPRWindow(view dashboardAuthoredOpenPRs, cfg *config.Config, login string) dashboardAuthoredOpenPRs {
	windowDays := min(cfg.RecentPRWindowDays(), view.RecentWindowDays)
	view.RecentWindowDays = windowDays
	view.Recent = filterRecentAuthoredPRs(view.Recent, windowDays, time.Now())
	view.RecentSearchURL = ""
	if windowDays > 0 {
		view.RecentSearchURL = "https://github.com/pulls?q=" + url.QueryEscape(
			"is:closed is:pr archived:false author:"+login+" closed:>="+
				time.Now().UTC().AddDate(0, 0, -windowDays).Format("2006-01-02"))
	}
	return view
}

// filterRecentAuthoredPRs drops cached entries that have aged out of (or were
// never inside) the configured window. A cached list can outlive a narrowed
// window by up to one poll interval, and GitHub's date-granular `closed:`
// bound is deliberately generous, so the snapshot enforces the exact instant.
func filterRecentAuthoredPRs(items []dashboardAuthoredOpenPR, windowDays int, now time.Time) []dashboardAuthoredOpenPR {
	out := []dashboardAuthoredOpenPR{}
	if windowDays <= 0 {
		return out
	}
	cutoff := now.Add(-time.Duration(windowDays) * 24 * time.Hour)
	for _, item := range items {
		closed, err := time.Parse(time.RFC3339, strings.TrimSpace(item.ClosedAt))
		if err != nil || closed.Before(cutoff) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func authoredOpenPRCacheKey(login string) string {
	return authoredOpenPRCachePrefix + strings.ToLower(strings.TrimSpace(login))
}

func setAuthoredOpenPRActiveLogin(login string) {
	authoredOpenPRActiveLogin.Lock()
	authoredOpenPRActiveLogin.login = strings.TrimSpace(login)
	authoredOpenPRActiveLogin.Unlock()
}

// addAuthoredOpenPRStates folds the daemon-wide GitHub search into the same
// per-PR observation index used by branch, startup and presented badges. The
// search fetch time is the observation time; a PR's updatedAt is content
// activity and cannot be used to decide which poll saw its state last.
func addAuthoredOpenPRStates(idx prStateIndex, view dashboardAuthoredOpenPRs) {
	fetchedAt, _ := time.Parse(time.RFC3339, strings.TrimSpace(view.UpdatedAt))
	for _, pr := range view.Items {
		state := "open"
		if pr.Draft {
			state = "draft"
		}
		idx.add(pr.URL, state, fetchedAt)
	}
	for _, pr := range view.Recent {
		idx.add(pr.URL, pr.State, fetchedAt)
	}
}

// reconcileAuthoredOpenPRs projects the shared per-PR state/check caches back
// onto the footer list. Groups and the footer therefore render one observation
// for an identity on every 2-second snapshot, even between GitHub poll ticks.
// If another shared writer observes a merge first, move that cached open item
// to Recent immediately instead of leaving it in two contradictory surfaces.
func reconcileAuthoredOpenPRs(
	view dashboardAuthoredOpenPRs,
	states prStateIndex,
	checks map[string]*prChecksSummary,
	now time.Time,
) dashboardAuthoredOpenPRs {
	recentByKey := make(map[string]int, len(view.Recent))
	for i := range view.Recent {
		recentByKey[prStateKey(view.Recent[i].URL)] = i
	}
	open := make([]dashboardAuthoredOpenPR, 0, len(view.Items))
	for _, pr := range view.Items {
		key := prStateKey(pr.URL)
		if summary := checks[key]; summary != nil {
			copy := *summary
			pr.Checks = &copy
		}
		observation, known := states[key]
		if !known || !core.IsTerminalPresentedPRState(observation.state) {
			if known {
				pr.Draft = strings.EqualFold(observation.state, "draft")
			}
			open = append(open, pr)
			continue
		}

		view.Total = max(0, view.Total-1)
		if view.RecentWindowDays <= 0 || observation.updatedAt.IsZero() ||
			observation.updatedAt.Before(now.Add(-time.Duration(view.RecentWindowDays)*24*time.Hour)) {
			continue
		}
		pr.State = strings.ToLower(observation.state)
		pr.ClosedAt = observation.updatedAt.Format(time.RFC3339)
		if i, exists := recentByKey[key]; exists {
			view.Recent[i] = pr
			continue
		}
		recentByKey[key] = len(view.Recent)
		view.Recent = append(view.Recent, pr)
	}
	view.Items = open

	for i := range view.Recent {
		key := prStateKey(view.Recent[i].URL)
		if observation, ok := states[key]; ok && core.IsTerminalPresentedPRState(observation.state) {
			view.Recent[i].State = strings.ToLower(observation.state)
		}
		if summary := checks[key]; summary != nil {
			copy := *summary
			view.Recent[i].Checks = &copy
		}
	}
	view.Recent = filterRecentAuthoredPRs(view.Recent, view.RecentWindowDays, now)
	sort.SliceStable(view.Recent, func(i, j int) bool {
		return view.Recent[i].ClosedAt > view.Recent[j].ClosedAt
	})
	return view
}

// withoutArchivedPRs drops pull requests in archived repositories from a
// footer list — the operator never wants to see them there. It runs after
// unionLocallyKnownOpenPRs, which counts an archived PR the search returned as
// already known, so an agent's branch link cannot bring it back either.
func withoutArchivedPRs(view dashboardAuthoredOpenPRs) dashboardAuthoredOpenPRs {
	keep := func(list []dashboardAuthoredOpenPR) ([]dashboardAuthoredOpenPR, int) {
		out := make([]dashboardAuthoredOpenPR, 0, len(list))
		for _, pr := range list {
			if !pr.Archived {
				out = append(out, pr)
			}
		}
		return out, len(list) - len(out)
	}
	var dropped int
	view.Items, dropped = keep(view.Items)
	view.Total = max(0, view.Total-dropped)
	view.Recent, _ = keep(view.Recent)
	return view
}

// unionLocallyKnownOpenPRs adds open PRs learned from agent activity that the
// authored-PR search has not indexed yet. It only projects already-loaded
// snapshot caches; callers must not perform I/O to assemble its inputs.
func unionLocallyKnownOpenPRs(
	view dashboardAuthoredOpenPRs,
	localPRs []locallyKnownPR,
	states prStateIndex,
	checks map[string]*prChecksSummary,
) dashboardAuthoredOpenPRs {
	if !view.Available {
		return view
	}

	known := make(map[string]struct{}, len(view.Items)+len(view.Recent))
	for _, list := range [][]dashboardAuthoredOpenPR{view.Items, view.Recent} {
		for _, pr := range list {
			if key := prStateKey(pr.URL); key != "" {
				known[key] = struct{}{}
			}
		}
	}

	// Retain the first locally observed URL for deterministic output, but let a
	// later source supply the title when the branch cache had none.
	candidates := make(map[string]locallyKnownPR, len(localPRs))
	order := make([]string, 0, len(localPRs))
	for _, candidate := range localPRs {
		ref, ok := githubPRRefFromURL(candidate.URL)
		if !ok {
			continue
		}
		key := "github:" + ref.key()
		if _, exists := candidates[key]; !exists {
			candidates[key] = candidate
			order = append(order, key)
			continue
		}
		if current := candidates[key]; truncateAuthoredPRTitle(current.Title) == "" &&
			truncateAuthoredPRTitle(candidate.Title) != "" {
			current.Title = candidate.Title
			candidates[key] = current
		}
	}

	for _, key := range order {
		if _, exists := known[key]; exists {
			continue
		}
		candidate := candidates[key]
		ref, ok := githubPRRefFromURL(candidate.URL)
		if !ok {
			continue
		}
		observation, ok := states[key]
		if !ok || (!strings.EqualFold(observation.state, "open") &&
			!strings.EqualFold(observation.state, "draft")) {
			continue
		}

		title := truncateAuthoredPRTitle(candidate.Title)
		if title == "" {
			title = ref.repo + "#" + strconv.Itoa(ref.number)
		}
		pr := dashboardAuthoredOpenPR{
			Number: ref.number, Repository: ref.repo,
			URL:   "https://github.com/" + ref.repo + "/pull/" + strconv.Itoa(ref.number),
			Title: title, Local: true,
			Draft: strings.EqualFold(observation.state, "draft"),
		}
		if !observation.updatedAt.IsZero() {
			pr.UpdatedAt = observation.updatedAt.Format(time.RFC3339)
		}
		if summary := checks[key]; summary != nil {
			copy := *summary
			pr.Checks = &copy
		}
		view.Items = append(view.Items, pr)
		view.Total++
		known[key] = struct{}{}
	}

	sortAuthoredOpenPRs(view.Items)
	return view
}

func associateAuthoredOpenPRs(view dashboardAuthoredOpenPRs, agents []dashboardAgent) dashboardAuthoredOpenPRs {
	type agentRef struct{ id, title string }
	byPR := make(map[string]agentRef)
	for _, agent := range agents {
		ref := agentRef{id: agent.AgentID, title: agent.Title}
		for _, rawURL := range []string{agent.BranchPRURL, agent.StartupPRURL} {
			if key := prStateKey(rawURL); key != "" {
				byPR[key] = ref
			}
		}
		for _, pr := range agent.PresentedPRs {
			if key := prStateKey(pr.URL); key != "" {
				byPR[key] = ref
			}
		}
	}
	for _, list := range [][]dashboardAuthoredOpenPR{view.Items, view.Recent} {
		for i := range list {
			if ref, ok := byPR[prStateKey(list[i].URL)]; ok {
				list[i].AgentID = ref.id
				list[i].AgentTitle = ref.title
			}
		}
	}
	return view
}
