package agentd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func TestRepoLinksViewUsesFreshestPRStateAcrossSources(t *testing.T) {
	now := time.Now()
	const prURL = "https://github.com/o/r/pull/42"

	links := repoLinksView{
		BranchPRURL:      prURL,
		BranchPRState:    "open",
		StartupPRURL:     prURL,
		StartupPRState:   "open",
		branchPRUpdated:  now.Add(-time.Minute),
		startupPRUpdated: now.Add(-time.Minute),
	}.withPresentedPRs([]presentedPRView{{
		URL:       "https://github.com/O/R/pull/42/files",
		State:     "merged",
		updatedAt: now,
	}})

	assert.Equal(t, "merged", links.BranchPRState,
		"a fresher presented result owns the duplicate branch badge state")
	assert.Equal(t, "merged", links.StartupPRState,
		"a fresher presented result owns the duplicate startup badge state")

	links = repoLinksView{
		BranchPRURL:     prURL,
		BranchPRState:   "merged",
		branchPRUpdated: now.Add(-time.Minute),
	}.withPresentedPRs([]presentedPRView{{
		URL:       prURL,
		State:     "open",
		updatedAt: now,
	}})

	assert.Equal(t, "merged", links.BranchPRState,
		"a newer open observation cannot regress a merged branch result")

	index := make(prStateIndex)
	index.add(prURL, "merged", now.Add(-time.Minute))
	index.add(prURL, "open", now)
	links = repoLinksView{
		PresentedPRs: []presentedPRView{{
			URL:       prURL,
			State:     "open",
			updatedAt: now,
		}},
	}.withFreshestPRStates(index)
	assert.Equal(t, "merged", links.PresentedPRs[0].State,
		"a newer open observation cannot displace merged in the cross-row index")
}

func TestBranchLinksForPartsUsesFreshestWorkspaceOrBranchState(t *testing.T) {
	now := time.Now()
	const prURL = "https://github.com/o/r/pull/42"
	loc := agentLocationView{
		CurrentDir:    "/repo",
		StartupDir:    "/repo",
		Branch:        "feature",
		StartupBranch: "feature",
	}
	ws := db.AgentWorkspace{
		ConvID:        "conv",
		Cwd:           "/repo",
		Branch:        "feature",
		RepoURL:       "https://github.com/o/r",
		DefaultBranch: "main",
		PRNumber:      42,
		PRURL:         prURL,
		PRState:       "open",
		UpdatedAt:     now.Add(-time.Minute),
	}

	links := branchLinksForParts("conv", loc, ws,
		func(string, string) (string, int, string, string, time.Time) {
			return "https://github.com/o/r/compare/main...feature",
				42, prURL, "merged", now
		})

	assert.Equal(t, "merged", links.BranchPRState,
		"a stale workspace render cannot regress a fresher branch-cache state")
	assert.Equal(t, "merged", links.StartupPRState)

	ws.PRState = "merged"
	ws.UpdatedAt = now
	links = branchLinksForParts("conv", loc, ws,
		func(string, string) (string, int, string, string, time.Time) {
			return "https://github.com/o/r/compare/main...feature",
				42, prURL, "open", now.Add(-time.Minute)
		})
	assert.Equal(t, "merged", links.BranchPRState,
		"a fresher workspace result owns the state")
	assert.Equal(t, "merged", links.StartupPRState)
}

// TestBranchLinksForPartsKeepsAPRTheWorkspaceHasNotSeenYet — the two sources
// refresh on independent clocks, so between an agent opening a pull request
// and the statusbar's next lookup there is a window where this daemon knows
// about it and the workspace row does not. Taking the row unconditionally made
// the badge vanish from the dashboard for the whole of that window.
//
// A PR beats no PR in either direction rather than the newer sighting winning,
// because neither source can tell "there is no pull request" apart from "the
// lookup failed": a `gh pr view` that exits non-zero because the caller is
// unauthenticated is indistinguishable from one that found nothing, on both
// paths.
func TestBranchLinksForPartsKeepsAPRTheWorkspaceHasNotSeenYet(t *testing.T) {
	now := time.Now()
	const prURL = "https://github.com/o/r/pull/42"
	loc := agentLocationView{
		CurrentDir: "/repo", StartupDir: "/repo",
		Branch: "feature", StartupBranch: "feature",
	}
	// A workspace snapshot that looked before the PR existed, and — the point
	// of the 90-second proxied cadence — will not look again for a while.
	ws := db.AgentWorkspace{
		ConvID: "conv", Cwd: "/repo", Branch: "feature",
		RepoURL: "https://github.com/o/r", DefaultBranch: "main",
		UpdatedAt: now.Add(-80 * time.Second),
	}

	links := branchLinksForParts("conv", loc, ws,
		func(string, string) (string, int, string, string, time.Time) {
			return "https://github.com/o/r/compare/main...feature", 42, prURL, "open", now
		})

	assert.Equal(t, 42, links.BranchPRNumber,
		"a workspace row that has not seen the PR yet must not erase one this daemon found")
	assert.Equal(t, prURL, links.BranchPRURL)
	assert.Equal(t, "open", links.BranchPRState)
	assert.Equal(t, 42, links.StartupPRNumber)

	// The reverse holds too: the statusbar saw a PR this daemon's own
	// resolution has not caught up with.
	ws.PRNumber, ws.PRURL, ws.PRState = 42, prURL, "open"
	links = branchLinksForParts("conv", loc, ws,
		func(string, string) (string, int, string, string, time.Time) {
			return "https://github.com/o/r/compare/main...feature", 0, "", "", now
		})
	assert.Equal(t, 42, links.BranchPRNumber,
		"and a branch cache that has not seen it must not erase the workspace's")
	assert.Equal(t, prURL, links.BranchPRURL)
}

// TestBranchLinksForPartsSurfacesAStatuslinePRThatMissesBothSlots — the slot
// overrides need an exact cwd + branch match, so an agent whose Claude Code cwd
// is a subdirectory of its worktree (or whose launch-dir branch moved on) used
// to lose the PR its own statusline was showing. It now rides along with the
// presented PRs, deduped against an explicit presentation of the same PR.
func TestBranchLinksForPartsSurfacesAStatuslinePRThatMissesBothSlots(t *testing.T) {
	now := time.Now()
	const prURL = "https://github.com/o/r/pull/7"
	loc := agentLocationView{
		CurrentDir: "/repo", StartupDir: "/repo",
		Branch: "feature", StartupBranch: "main",
	}
	ws := db.AgentWorkspace{
		ConvID: "conv", Cwd: "/repo/pkg/sub", Branch: "feature",
		RepoURL: "https://github.com/o/r", DefaultBranch: "main",
		PRNumber: 7, PRURL: prURL, PRState: "open", UpdatedAt: now,
	}
	noPR := func(string, string) (string, int, string, string, time.Time) {
		return "https://github.com/o/r/tree/feature", 0, "", "", now
	}

	links := branchLinksForParts("conv", loc, ws, noPR).withPresentedPRs(nil)
	assert.Empty(t, links.BranchPRURL, "the cwd mismatch still keeps the slot override off")
	require.Len(t, links.PresentedPRs, 1, "the statusline PR is surfaced anyway")
	assert.Equal(t, prURL, links.PresentedPRs[0].URL)
	assert.Equal(t, 7, links.PresentedPRs[0].Number)
	assert.Equal(t, "open", links.PresentedPRs[0].State)

	presented := []presentedPRView{{URL: prURL + "/files", Summary: "mine"}}
	links = branchLinksForParts("conv", loc, ws, noPR).withPresentedPRs(presented)
	require.Len(t, links.PresentedPRs, 1, "an explicit presentation of the same PR is not duplicated")
	assert.Equal(t, "mine", links.PresentedPRs[0].Summary)

	other := []presentedPRView{{URL: "https://github.com/o/r/pull/8"}}
	links = branchLinksForParts("conv", loc, ws, noPR).withPresentedPRs(other)
	require.Len(t, links.PresentedPRs, 2)
	assert.Len(t, other, 1, "the caller's presented slice is not mutated")

	// Once the slot names the PR, it is not repeated as an extra badge.
	ws.Cwd = "/repo"
	links = branchLinksForParts("conv", loc, ws, noPR).withPresentedPRs(nil)
	assert.Equal(t, prURL, links.BranchPRURL)
	assert.Empty(t, links.PresentedPRs)
}

// resolverReturning installs a git-info resolver fake that reports a
// fixed PR for any branch, and returns a restore closure.
func resolverReturning(prNumber int, prURL, prState string) func() {
	return SetGitInfoResolverForTest(
		func(string, string) (string, string, int, string, string, bool) {
			return "https://github.com/o/r", "main", prNumber, prURL, prState, true
		})
}

// TestRefreshBranchLink_PRStampGatedByFlag covers the feature flag:
// with branchHistoryPREnrichment off (the production default) a
// resolved PR is NOT stamped onto conv_branch_history; with it on, it
// is. The branch row itself exists either way — only the PR columns
// are gated.
func TestRefreshBranchLink_PRStampGatedByFlag(t *testing.T) {
	setupTestDB(t)

	const repoDir = "/repo/wt"
	const branch = "feature-x"
	require.NoError(t, db.RebuildConvBranchHistoryScan("c1", []db.BranchObservation{
		{Branch: branch, RepoDir: repoDir},
	}))
	key := branchLinkCacheKey(repoDir, branch)

	// Flag off (default): a resolved PR must not reach the history row.
	restoreOff := SetBranchHistoryPREnrichmentForTest(false)
	restoreResolver := resolverReturning(42, "https://github.com/o/r/pull/42", "open")
	refreshBranchLink(repoDir, branch, key)
	restoreResolver()
	restoreOff()

	rows, err := db.ListConvBranchHistory("c1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Zero(t, rows[0].PRNumber, "flag off: PR is not stamped")

	// Flag on: the same resolution now lands.
	restoreOn := SetBranchHistoryPREnrichmentForTest(true)
	restoreResolver = resolverReturning(42, "https://github.com/o/r/pull/42", "open")
	refreshBranchLink(repoDir, branch, key)
	restoreResolver()
	restoreOn()

	rows, err = db.ListConvBranchHistory("c1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 42, rows[0].PRNumber, "flag on: PR is stamped")
}

// TestRefreshBranchLink_DoesNotWipePROnResolverMiss covers the guard in
// refreshBranchLink: `gh` is best-effort and frequently rate-limited,
// and a failed `gh pr view` is indistinguishable from "no PR" — both
// surface as PRNumber 0. Stamping that zero would blank a good PR
// snapshot off a branch the agent has since moved away from (it gets
// no further refresh). A PR-less resolution must therefore leave the
// existing snapshot intact.
func TestRefreshBranchLink_DoesNotWipePROnResolverMiss(t *testing.T) {
	setupTestDB(t)
	t.Cleanup(SetBranchHistoryPREnrichmentForTest(true))

	const repoDir = "/repo/wt"
	const branch = "feature-x"

	// A history row exists for the branch (built by an earlier scan).
	require.NoError(t, db.RebuildConvBranchHistoryScan("c1", []db.BranchObservation{
		{Branch: branch, RepoDir: repoDir},
	}))
	key := branchLinkCacheKey(repoDir, branch)

	// Resolution #1: an open PR is found — it lands on the history row.
	restore := resolverReturning(42, "https://github.com/o/r/pull/42", "open")
	refreshBranchLink(repoDir, branch, key)
	restore()

	rows, err := db.ListConvBranchHistory("c1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 42, rows[0].PRNumber, "PR stamped on the first resolution")

	// Resolution #2 models a rate-limited `gh`: the repo still resolves
	// (ok=true) but no PR comes back. The good snapshot must survive.
	restore = resolverReturning(0, "", "")
	refreshBranchLink(repoDir, branch, key)
	restore()

	rows, err = db.ListConvBranchHistory("c1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 42, rows[0].PRNumber, "a PR-less resolution must not wipe the snapshot")
	assert.Equal(t, "open", rows[0].PRState)
}

// TestGHPRForBranchRefusesToLetABranchNameARepository pins the gate where a
// branch string becomes argv.
//
// The branch reaching this file is NOT daemon-derived, despite arriving through
// agentwire.ResolveLocation: it comes from `agent_workspace` (written verbatim by
// the agent's own statusline broker) or from `conv_index.git_branch` (a
// free-form transcript string). So it is attacker-chosen text handed to a
// subprocess run with the operator's GitHub credentials.
func TestGHPRForBranchRefusesToLetABranchNameARepository(t *testing.T) {
	for _, branch := range []string{
		"https://github.com/victim/private/pull/1",
		"-R victim/private",
		"--repo=victim/private",
		"feature branch",
		"feat/../../etc",
		"HEAD",
		"",
	} {
		t.Run(branch, func(t *testing.T) {
			assert.False(t, safeBranchForGH("/repo", branch),
				"this shape must never be handed to gh")
		})
	}
	for _, branch := range []string{"feature", "feat/thing", "release/1.2"} {
		t.Run("allows "+branch, func(t *testing.T) {
			assert.True(t, safeBranchForGH("/repo", branch),
				"an ordinary branch name must still resolve")
		})
	}
}

// TestGHPRListArgsCannotNameARepository covers what no charset gate can.
//
// `github.com/victim/private/pull/1` and a bare `1` are LEGAL git ref names, so
// validateBranchName admits them and should: refusing every legal branch that
// resembles a URL would be guesswork. What makes them harmless is the argv
// shape — `pr list --head <branch>` filters by branch, while the `pr view
// <branch>` this replaced accepts `<number> | <url> | <branch>` in ONE
// positional slot and would have read them as a pull-request id and a
// repository URL. Reverting the shape silently restores that for exactly the
// inputs the charset gate lets through, so it is pinned here.
func TestGHPRListArgsCannotNameARepository(t *testing.T) {
	for _, branch := range []string{
		"github.com/victim/private/pull/1",
		"1",
		"feature",
		// Branch names that collide with a literal already in the argv. All
		// four are legal git refs, and each would defeat a check that located
		// the branch by SEARCHING for it: "pr" and "list" match the command
		// name, "all" the --state value, "10" the --limit value. Hence the
		// positional assertion below rather than a search.
		"pr",
		"list",
		"all",
		"10",
	} {
		t.Run(branch, func(t *testing.T) {
			for _, rich := range []bool{true, false} {
				args := ghPRListArgs("tofutools/tclaude", "", branch, rich)

				// The whole argv is fixed literals except one slot. Pinning it
				// exactly is what proves the branch is ONLY ever the value of
				// --head: a second occurrence, as the bare positional `pr view`
				// took, would change this prefix or the length.
				want := []string{"pr", "list", "--head", branch,
					"--state", "all", "--limit", "10", "--json"}
				require.Len(t, args, len(want)+3,
					"the argv is that fixed prefix plus one --json field list and --repo <owner/repo>")
				assert.Equal(t, want, args[:len(want)],
					"never `pr view`, whose positional accepts a number or a URL")
				assert.Equal(t, branch, args[3],
					"the branch may only ever be the VALUE of --head")
				assert.NotContains(t, args[len(want):], branch,
					"the field list is a fixed literal and must never carry caller data")
			}
		})
	}
}

// TestGHPRListArgsNamesTheRepositoryExplicitly pins the other half of TCL-1169.
//
// The branch gate above stops a branch string from selecting a repository. It
// says nothing about the repository gh picks when nobody names one — and that
// was the hole: gh reads `remote.origin.gh-resolved` from the work tree it runs
// in, which the agent owns, so the operator's token went wherever that config
// pointed while `git remote get-url origin` (and therefore the dashboard) still
// reported the agent's own repo.
//
// The fix is to say it out loud: the daemon-resolved owner/repo must appear as
// the VALUE of --repo and nowhere else.
func TestGHPRListArgsNamesTheRepositoryExplicitly(t *testing.T) {
	for _, rich := range []bool{true, false} {
		args := ghPRListArgs("tofutools/tclaude", "", "feature", rich)
		require.Len(t, args, 12, "the fixed prefix, one --json field list, and --repo <owner/repo>")
		assert.Equal(t, []string{"pr", "list", "--head", "feature",
			"--state", "all", "--limit", "10", "--json"}, args[:9],
			"naming the repository must not disturb the branch's own slot")
		assert.Equal(t, "--repo", args[10])
		assert.Equal(t, "tofutools/tclaude", args[11],
			"the repository may only ever be the VALUE of --repo")
	}
}

func TestPRStateFromGHFoldsDraftIntoItsOwnState(t *testing.T) {
	assert.Equal(t, "draft", prStateFromGH("OPEN", true),
		"an open draft gets its own state so the badge is not open's green")
	assert.Equal(t, "open", prStateFromGH("OPEN", false))
	// GitHub keeps isDraft set on some closed drafts. A terminal state is
	// the more important thing to show, and draft is an open-only concept.
	assert.Equal(t, "closed", prStateFromGH("CLOSED", true))
	assert.Equal(t, "merged", prStateFromGH("MERGED", false))
	assert.Equal(t, "", prStateFromGH("  ", true))
}

// The statusbar publishes its own `gh pr view` result into agent_workspace on
// a 15s cadence, against branchLinkTTL's 90s — so its observation is almost
// always the fresher one and owns the badge. It therefore has to resolve
// draft too; a statusbar that reported a draft as plain "open" would put the
// green badge straight back over the daemon's correct draft state.
func TestBranchLinksForPartsKeepsDraftFromTheFresherWorkspaceRender(t *testing.T) {
	now := time.Now()
	const prURL = "https://github.com/o/r/pull/42"
	loc := agentLocationView{
		CurrentDir:    "/repo",
		StartupDir:    "/repo",
		Branch:        "feature",
		StartupBranch: "feature",
	}
	ws := db.AgentWorkspace{
		ConvID:        "conv",
		Cwd:           "/repo",
		Branch:        "feature",
		RepoURL:       "https://github.com/o/r",
		DefaultBranch: "main",
		PRNumber:      42,
		PRURL:         prURL,
		PRState:       "draft",
		UpdatedAt:     now,
	}

	links := branchLinksForParts("conv", loc, ws,
		func(string, string) (string, int, string, string, time.Time) {
			return "https://github.com/o/r/compare/main...feature",
				42, prURL, "open", now.Add(-time.Minute)
		})

	assert.Equal(t, "draft", links.BranchPRState,
		"the fresher workspace render owns the draft state")
	assert.Equal(t, "draft", links.StartupPRState)

	// Draft is not terminal: a merged observation still wins over it.
	ws.PRState = "draft"
	ws.UpdatedAt = now.Add(-time.Minute)
	links = branchLinksForParts("conv", loc, ws,
		func(string, string) (string, int, string, string, time.Time) {
			return "https://github.com/o/r/compare/main...feature",
				42, prURL, "merged", now
		})
	assert.Equal(t, "merged", links.BranchPRState,
		"a draft badge must still give way to a merged observation")
}

func TestOwnerRepoOf(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/tofutools/tclaude.git": "tofutools/tclaude",
		"git@github.com:tofutools/tclaude.git":     "tofutools/tclaude",
		"https://github.com/example.com/a/b":       "", // gh would ask example.com
		"https://github.com/name_company/tool":     "name_company/tool",
		"https://github.com/tofutools":             "",
		"https://github.com/-R/tclaude":            "",
		"https://gitlab.com/tofutools/tclaude":     "",
	} {
		assert.Equal(t, want, ownerRepoOf(repoHTTPSFromRemote(remote)), remote)
	}
}
