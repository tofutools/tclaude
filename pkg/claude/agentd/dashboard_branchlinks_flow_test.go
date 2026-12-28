package agentd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: two agents working on feature branches of a GitHub repo —
// one with an open PR, one without. The dashboard's Branch column
// renders clickable links, so /api/snapshot must carry, per row, a
// branch web URL and (when one exists) the branch's PR number + URL.
//
// git + gh are a subprocess + network boundary, so ResolveLocation
// stays a pure DB read and the snapshot path never shells out: it
// reads a DB-backed cache and schedules an async refresh on a miss.
// The test swaps the git/gh resolver for a deterministic fake — the
// same pattern as the tmux / spawner seams — then drives the two-phase
// resolution it forces: the first snapshot is a cold cache miss that
// kicks the background resolve; after draining it, the second snapshot
// reads the populated cache.
//
// Pins the wiring end to end: a dropped repoLinksView field, a broken
// cache key, or a snapshot that forgot to call branchLinksFor all fail
// here, on the real /api/snapshot surface the dashboard renders from.
func TestDashboardBranchLinks_SurfacedInSnapshot(t *testing.T) {
	restoreURL := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restoreURL)

	const aliceConv = "aaaaaaaa-bbbb-cccc-dddd-000000000001"
	const bobConv = "bbbbbbbb-bbbb-cccc-dddd-000000000002"

	// Fake resolver: alice's branch has PR #42, bob's branch has none.
	// An unknown branch models a non-GitHub repo (ok=false).
	t.Cleanup(agentd.SetGitInfoResolverForTest(
		func(repoDir, branch string) (string, string, int, string, string, bool) {
			switch branch {
			case "feature-login":
				return "https://github.com/acme/app", "main", 42,
					"https://github.com/acme/app/pull/42", "open", true
			case "bugfix-crash":
				return "https://github.com/acme/app", "main", 0, "", "", true
			}
			return "", "", 0, "", "", false
		}))

	f := newFlow(t)
	savePresentedPRPolicy(t, "github.com/acme")
	f.HaveGroup("squad")
	f.HaveAliveSessionOnBranch(aliceConv, "spwn-alice", "tmux-alice", f.TestCwd("wt/login"), "feature-login")
	f.HaveAliveSessionOnBranch(bobConv, "spwn-bob", "tmux-bob", f.TestCwd("wt/crash"), "bugfix-crash")
	f.HaveMember("squad", aliceConv)
	f.HaveMember("squad", bobConv)

	// Stand in for the watch model: scan each conv's .jsonl into
	// conv_index so ResolveLocation reads the branch off the cached row.
	require.NotNil(t, agentwire.FreshConvRowResolved(aliceConv), "alice conv_index scan")
	require.NotNil(t, agentwire.FreshConvRowResolved(bobConv), "bob conv_index scan")

	mux := agentd.BuildDashboardHandlerForTest()

	// First snapshot: cold cache miss — links empty, async resolve kicked.
	_ = fetchDashSnapshot(t, mux)
	agentd.WaitForBackgroundForTest() // drain the resolve goroutines

	// Second snapshot: cache populated — links present.
	snap := fetchDashSnapshot(t, mux)

	alice := findAgent(snap.Agents, aliceConv)
	require.NotNil(t, alice, "alice on the agents tab")
	assert.Equal(t, "https://github.com/acme/app/compare/main...feature-login",
		alice.BranchURL, "alice branch compare URL")
	assert.Equal(t, 42, alice.BranchPRNum, "alice PR number")
	assert.Equal(t, "https://github.com/acme/app/pull/42", alice.BranchPRURL, "alice PR URL")
	assert.Equal(t, "open", alice.BranchPRState, "alice PR state drives the link colour")

	bob := findAgent(snap.Agents, bobConv)
	require.NotNil(t, bob, "bob on the agents tab")
	assert.Equal(t, "https://github.com/acme/app/compare/main...bugfix-crash",
		bob.BranchURL, "bob branch compare URL")
	assert.Zero(t, bob.BranchPRNum, "bob has no PR")
	assert.Empty(t, bob.BranchPRURL, "bob has no PR URL")

	// The same links must surface on the groups-tab member rows — both
	// the Groups and Agents tabs render through branchCell().
	var squad *dashGroup
	for i := range snap.Groups {
		if snap.Groups[i].Name == "squad" {
			squad = &snap.Groups[i]
		}
	}
	require.NotNil(t, squad, "snapshot missing group squad")
	var aliceMember *dashMember
	for i := range squad.Members {
		if squad.Members[i].ConvID == aliceConv {
			aliceMember = &squad.Members[i]
		}
	}
	require.NotNil(t, aliceMember, "alice on the groups tab")
	assert.Equal(t, "https://github.com/acme/app/compare/main...feature-login",
		aliceMember.BranchURL, "groups-tab branch URL")
	assert.Equal(t, 42, aliceMember.BranchPRNum, "groups-tab PR number")
}

// A PR can reach the Branch column through two independent paths: automatic
// branch discovery and explicit presentation. The UI deduplicates those links
// by URL, so the surviving automatic link must carry the freshest state from
// either source. This pins the merge-latency regression where the 10-second
// presented-PR poll observed "merged" but the visible badge stayed "open"
// until the separate 90-second branch cache expired.
func TestDashboardBranchLinks_DuplicateUsesFreshestPresentedState(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	const (
		conv   = "freshpr0-0000-0000-0000-000000000001"
		prURL  = "https://github.com/acme/app/pull/1659"
		branch = "feature-fast-pr"
	)

	t.Cleanup(agentd.SetGitInfoResolverForTest(
		func(string, string) (string, string, int, string, string, bool) {
			return "https://github.com/acme/app", "main", 1659, prURL, "open", true
		}))

	f := newFlow(t)
	f.HaveGroup("squad")
	repo := presentedPRTestRepo(t, f, "wt/freshpr", "git@github.com:acme/app.git", "github.com/acme")
	f.HaveAliveSessionOnBranch(conv, "spwn-freshpr", "tmux-freshpr", repo, branch)
	f.HaveMember("squad", conv)
	require.NoError(t, db.SetAgentPermissionOverride(conv, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	require.NotNil(t, agentwire.FreshConvRowResolved(conv), "conv_index scan")

	mux := agentd.BuildDashboardHandlerForTest()
	_ = fetchDashSnapshot(t, mux)
	agentd.WaitForBackgroundForTest()
	snap := fetchDashSnapshot(t, mux)
	row := findAgent(snap.Agents, conv)
	require.NotNil(t, row)
	require.Equal(t, "open", row.BranchPRState, "automatic branch cache starts open")

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/whoami/prs",
			map[string]any{"url": prURL, "summary": "ready", "state": "open"}), conv))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	agentID, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	t.Cleanup(agentd.SetRecentlyMergedPRsResolverForTest(
		func([]string, int) ([]string, bool) { return []string{prURL}, true }))
	agentd.PollRecentlyMergedPRsForTest()

	snap = fetchDashSnapshot(t, mux)
	row = findAgent(snap.Agents, conv)
	require.NotNil(t, row)
	assert.Equal(t, "merged", row.BranchPRState,
		"visible automatic link takes the fresher presented-PR poll state")
	require.Len(t, row.PresentedPRs, 1)
	assert.Equal(t, "merged", row.PresentedPRs[0].State)

	// Once the presented badge ages out, its durable merged observation must
	// continue to dominate the still-fresh automatic branch cache. Otherwise
	// the badge can regress to open for the gap between the two independent
	// 90-second cache expirations.
	agePresentedPR(t, agentID, prURL, 5*time.Minute)
	snap = fetchDashSnapshot(t, mux)
	row = findAgent(snap.Agents, conv)
	require.NotNil(t, row)
	assert.Empty(t, row.PresentedPRs, "expired presented badge is omitted")
	assert.Equal(t, "merged", row.BranchPRState,
		"durable merged tombstone survives presented badge expiry")
}

// A branch-discovered PR that was never explicitly presented must still be a
// target of the 10-second merged-PR poll. Before this, only agent_prs rows fed
// the bulk search, so an un-presented branch badge waited out the 90-second
// branch-link TTL for every state change — the dashboard's most common PR
// badge was excluded from the fast path entirely.
func TestDashboardBranchLinks_BranchOnlyPRCoveredByMergedPoll(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	const (
		conv   = "blonly00-0000-0000-0000-000000000001"
		prURL  = "https://github.com/acme/app/pull/1717"
		branch = "feature-branch-only"
	)

	t.Cleanup(agentd.SetGitInfoResolverForTest(
		func(string, string) (string, string, int, string, string, bool) {
			return "https://github.com/acme/app", "main", 1717, prURL, "open", true
		}))

	f := newFlow(t)
	savePresentedPRPolicy(t, "github.com/acme")
	f.HaveGroup("squad")
	f.HaveAliveSessionOnBranch(conv, "spwn-blonly", "tmux-blonly", f.TestCwd("wt/blonly"), branch)
	f.HaveMember("squad", conv)
	require.NotNil(t, agentwire.FreshConvRowResolved(conv), "conv_index scan")

	mux := agentd.BuildDashboardHandlerForTest()
	_ = fetchDashSnapshot(t, mux)
	agentd.WaitForBackgroundForTest()
	snap := fetchDashSnapshot(t, mux)
	row := findAgent(snap.Agents, conv)
	require.NotNil(t, row)
	require.Equal(t, "open", row.BranchPRState, "automatic branch cache starts open")

	// No UpsertAgentPR: the PR exists only as a branch link. The poll must
	// still search its repo and stamp the merged tombstone.
	var searchedRepos []string
	t.Cleanup(agentd.SetRecentlyMergedPRsResolverForTest(
		func(repos []string, _ int) ([]string, bool) {
			searchedRepos = repos
			return []string{prURL}, true
		}))
	agentd.PollRecentlyMergedPRsForTest()
	assert.Contains(t, searchedRepos, "acme/app",
		"branch-detected PR widens the bulk search's repo qualifiers")

	snap = fetchDashSnapshot(t, mux)
	row = findAgent(snap.Agents, conv)
	require.NotNil(t, row)
	assert.Equal(t, "merged", row.BranchPRState,
		"branch-only badge picks up the 10-second poll's merged observation")

	// Once detected, the PR must drop out of the poll's target set even while
	// the stale-open bl_ entry lives out its TTL — otherwise every merged PR
	// keeps widening the search query for the whole target window.
	searchedRepos = nil
	agentd.PollRecentlyMergedPRsForTest()
	assert.Empty(t, searchedRepos,
		"terminal ppr_ tombstone removes the last target so no search runs")
}
