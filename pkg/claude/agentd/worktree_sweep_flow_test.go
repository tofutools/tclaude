package agentd_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// worktree_sweep_flow_test.go exercises the repo-wide worktree janitor
// (worktree_sweep.go) end to end through the dashboard mux, with the git
// seam faked so no real repos are needed. Three surfaces:
//
//	GET  /api/groups/{name}/worktrees   — discovery + classification
//	GET  /api/worktrees/cleanup         — discovery across all groups
//	POST /api/worktrees/cleanup         — explicit-path removal + prune
//
// The fake models one repo "/repo" with eight worktrees: the main repo, a
// live-agent worktree, an offline (still-enrolled) agent worktree, a clean
// orphan, a dirty orphan, a clean retired-agent worktree, a dirty
// retired-agent worktree — one of each classification the modal renders —
// plus a mixed worktree bound to BOTH a retired and a still-active agent,
// which must stay protected "agent" (the "all retired" gate, not "any").

// --- wire shapes (mirror the unexported handler responses) -----------

type sweepAgentWire struct {
	AgentID string `json:"agent_id"`
	ConvID  string `json:"conv_id"`
	Title   string `json:"title"`
	Online  bool   `json:"online"`
	Retired bool   `json:"retired"`
}

type sweepWorktreeWire struct {
	BaseRef             string `json:"base_ref"`
	Merged              *bool  `json:"merged"`
	Unpushed            *int   `json:"unpushed_commits"`
	UpstreamGone        bool   `json:"upstream_gone"`
	LastCommit          int64  `json:"last_commit"`
	LastActivity        int64  `json:"last_activity"`
	Stale               bool   `json:"stale"`
	SignalError         string `json:"signal_error"`
	PotentiallyDangling bool   `json:"potentially_dangling"`
	DanglingReason      string `json:"dangling_reason"`

	Path     string           `json:"path"`
	Name     string           `json:"name"`
	Branch   string           `json:"branch"`
	RepoRoot string           `json:"repo_root"`
	IsMain   bool             `json:"is_main"`
	Dirty    bool             `json:"dirty"`
	Agents   []sweepAgentWire `json:"agents"`
	Category string           `json:"category"`
	Checked  bool             `json:"checked"`
	Reason   string           `json:"reason"`
}

type sweepDiscoverWire struct {
	Scope         string              `json:"scope"`
	Group         string              `json:"group"`
	Groups        []string            `json:"groups"`
	RepoRoots     []string            `json:"repo_roots"`
	Worktrees     []sweepWorktreeWire `json:"worktrees"`
	PrunableRepos []struct {
		RepoRoot string `json:"repo_root"`
		Count    int    `json:"count"`
		Checked  bool   `json:"checked"`
		Reasons  []struct {
			Reason string `json:"reason"`
			Count  int    `json:"count"`
		} `json:"reasons"`
	} `json:"prunable_repos"`
	PruneErrors []struct {
		RepoRoot string `json:"repo_root"`
		Detail   string `json:"detail"`
	} `json:"prune_errors"`
}

type sweepCleanupWire struct {
	Outcomes []struct {
		Path   string `json:"path"`
		Branch string `json:"branch"`
		Result string `json:"result"`
		Detail string `json:"detail"`
	} `json:"outcomes"`
	Removed       int `json:"removed"`
	Branches      int `json:"branches"`
	Skipped       int `json:"skipped"`
	Failed        int `json:"failed"`
	PruneOutcomes []struct {
		RepoRoot  string `json:"repo_root"`
		Before    int    `json:"before"`
		Cleared   int    `json:"cleared"`
		Remaining int    `json:"remaining"`
		Result    string `json:"result"`
		Detail    string `json:"detail"`
	} `json:"prune_outcomes"`
	Pruned         int `json:"pruned"`
	PruneRemaining int `json:"prune_remaining"`
	PruneFailed    int `json:"prune_failed"`
	PruneSkipped   int `json:"prune_skipped"`
}

// --- the git seam fake ----------------------------------------------

type fakeSweep struct {
	worktrees []worktree.WorktreeInfo            // the repo's full worktree list
	roots     map[string]string                  // candidate dir -> repo root
	statuses  map[string]worktree.WorktreeStatus // dir -> inspect result
	dirty     map[string]bool                    // worktree path -> dirty

	mu      sync.Mutex
	removed []string
}

func (f *fakeSweep) list(string) ([]worktree.WorktreeInfo, error) {
	// git worktree list is repo-global — the full list regardless of which
	// worktree root we anchor at.
	return f.worktrees, nil
}

func (f *fakeSweep) repoRoot(path string) (string, error) {
	if r, ok := f.roots[path]; ok {
		return r, nil
	}
	return "", assertNotRepo(path)
}

func (f *fakeSweep) inspect(dir string) worktree.WorktreeStatus {
	if st, ok := f.statuses[dir]; ok {
		return st
	}
	return worktree.WorktreeStatus{Kind: "none"}
}

func (f *fakeSweep) dirtyFn(dir string) bool { return f.dirty[dir] }

func (f *fakeSweep) remove(root string, _ bool) (bool, error) {
	f.mu.Lock()
	f.removed = append(f.removed, root)
	f.mu.Unlock()
	return true, nil
}

func (f *fakeSweep) removeBranch(root, branch string, _ bool) (bool, bool, error) {
	f.mu.Lock()
	f.removed = append(f.removed, root)
	f.mu.Unlock()
	deleted := branch != "" && strings.ToLower(branch) != "main" && strings.ToLower(branch) != "master"
	return true, deleted, nil
}

func (f *fakeSweep) removeRegistered(_ string, root string, deleteBranch, _ bool) (bool, bool, string, error) {
	f.mu.Lock()
	f.removed = append(f.removed, root)
	f.mu.Unlock()
	for _, wt := range f.worktrees {
		if wt.Path == root {
			deleted := deleteBranch && wt.Branch != "" &&
				strings.ToLower(wt.Branch) != "main" &&
				strings.ToLower(wt.Branch) != "master"
			return true, deleted, wt.Branch, nil
		}
	}
	return false, false, "", nil
}

func (f *fakeSweep) wasRemoved(root string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.removed {
		if r == root {
			return true
		}
	}
	return false
}

func assertNotRepo(path string) error { return &notRepoErr{path} }

type notRepoErr struct{ path string }

func (e *notRepoErr) Error() string { return e.path + " is not inside a git repository" }

// installFakeSweep wires every worktree-sweep seam at the fake. The two
// inspect/remove seams are shared with the per-agent cleanup path, so
// they go through SetWorktreeFnsForTest + SetRetireWorktreeFnForTest; the
// repo-wide ones go through SetSweepWorktreeFnsForTest.
func installFakeSweep(t *testing.T, f *fakeSweep) {
	t.Helper()
	t.Cleanup(agentd.SetWorktreeFnsForTest(f.inspect, f.remove))
	t.Cleanup(agentd.SetRetireWorktreeFnForTest(f.removeBranch))
	t.Cleanup(agentd.SetRegisteredWorktreeFnForTest(f.removeRegistered))
	t.Cleanup(agentd.SetSweepWorktreeFnsForTest(f.list, f.repoRoot, f.dirtyFn))
	t.Cleanup(agentd.SetSweepBranchRiskFnForTest(func(_, _, _, _ string) string { return "" }))
}

// repoFixture builds the canonical one-repo / five-worktree fixture and
// the group + members that pin the live/offline agents into it.
func repoFixture(t *testing.T, f *testharness.Flow) *fakeSweep {
	t.Helper()
	const (
		repo    = "/repo"
		wtLive  = "/repo-wt-live"
		wtAgt   = "/repo-wt-agent"
		wtOrph  = "/repo-wt-orphan"
		wtDrt   = "/repo-wt-dirty"
		wtRetC  = "/repo-wt-retired"
		wtRetD  = "/repo-wt-retired-dirty"
		wtMix   = "/repo-wt-mixed"
		live    = "wliv-1111-2222-3333-4444"
		agt     = "wagt-1111-2222-3333-4444"
		retCln  = "wrtc-1111-2222-3333-4444"
		retDrty = "wrtd-1111-2222-3333-4444"
		mixRet  = "wmxr-1111-2222-3333-4444"
		mixAct  = "wmxa-1111-2222-3333-4444"
	)
	f.HaveConvWithTitle(live, "live-worker")
	f.HaveConvWithTitle(agt, "offline-worker")
	f.HaveConvWithTitle(retCln, "retired-clean")
	f.HaveConvWithTitle(retDrty, "retired-dirty")
	f.HaveConvWithTitle(mixRet, "mixed-retired")
	f.HaveConvWithTitle(mixAct, "mixed-active")
	f.HaveAliveSession(live, "spwn-live", "tmux-live", wtLive)
	f.HaveAliveSession(agt, "spwn-agt", "tmux-agt", wtAgt)
	f.HaveAliveSession(retCln, "spwn-retc", "tmux-retc", wtRetC)
	f.HaveAliveSession(retDrty, "spwn-retd", "tmux-retd", wtRetD)
	// Two agents share the mixed worktree (same cwd → same root).
	f.HaveAliveSession(mixRet, "spwn-mxr", "tmux-mxr", wtMix)
	f.HaveAliveSession(mixAct, "spwn-mxa", "tmux-mxa", wtMix)
	f.MarkOffline("tmux-agt")
	f.MarkOffline("tmux-retc")
	f.MarkOffline("tmux-retd")
	f.MarkOffline("tmux-mxr")
	f.MarkOffline("tmux-mxa")
	f.HaveGroup("squad")
	f.HaveMember("squad", live)
	f.HaveMember("squad", agt)
	// The retired agents are NOT group members (retire unjoins every group)
	// — their worktrees still surface because `git worktree list` is
	// repo-global and their session rows still pin a cwd. HaveRetiredAgent
	// flips the enrollment to retired, the signal the classifier keys on.
	f.HaveRetiredAgent(retCln)
	f.HaveRetiredAgent(retDrty)
	// The mixed worktree binds one retired + one still-active agent. The
	// "all retired" gate must keep it in the protected "agent" bucket, so an
	// "any retired" regression would be caught here.
	f.HaveRetiredAgent(mixRet)
	f.HaveEnrolledAgent(mixAct)
	_, err := db.SetAgentGroupDefaultCwd("squad", repo)
	require.NoError(t, err, "set group default cwd")

	fs := &fakeSweep{
		worktrees: []worktree.WorktreeInfo{
			{Path: repo, Branch: "main", IsMain: true},
			{Path: wtLive, Branch: "live"},
			{Path: wtAgt, Branch: "agent"},
			{Path: wtOrph, Branch: "orphan"},
			{Path: wtDrt, Branch: "dirty"},
			{Path: wtRetC, Branch: "retired"},
			{Path: wtRetD, Branch: "retired-dirty"},
			{Path: wtMix, Branch: "mixed"},
		},
		roots: map[string]string{
			repo:   repo, // default_cwd resolves to the main repo root
			wtLive: wtLive,
			wtAgt:  wtAgt,
		},
		statuses: map[string]worktree.WorktreeStatus{
			repo:   {Root: repo, Branch: "main", Kind: "main"},
			wtLive: {Root: wtLive, Branch: "live", Kind: "linked"},
			wtAgt:  {Root: wtAgt, Branch: "agent", Kind: "linked"},
			wtOrph: {Root: wtOrph, Branch: "orphan", Kind: "linked"},
			wtDrt:  {Root: wtDrt, Branch: "dirty", Kind: "linked"},
			wtRetC: {Root: wtRetC, Branch: "retired", Kind: "linked"},
			wtRetD: {Root: wtRetD, Branch: "retired-dirty", Kind: "linked"},
			wtMix:  {Root: wtMix, Branch: "mixed", Kind: "linked"},
		},
		dirty: map[string]bool{wtDrt: true, wtRetD: true},
	}
	installFakeSweep(t, fs)
	return fs
}

func discoverWorktrees(t *testing.T, mux http.Handler, group string) sweepDiscoverWire {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, "/api/groups/"+group+"/worktrees", nil)
	require.NoError(t, err)
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "GET worktrees body=%s", rec.Body.String())
	var out sweepDiscoverWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func discoverAllWorktrees(t *testing.T, mux http.Handler) sweepDiscoverWire {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, "/api/worktrees/cleanup", nil)
	require.NoError(t, err)
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "GET all worktrees body=%s", rec.Body.String())
	var out sweepDiscoverWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func byPath(wts []sweepWorktreeWire) map[string]sweepWorktreeWire {
	m := map[string]sweepWorktreeWire{}
	for _, wt := range wts {
		m[wt.Path] = wt
	}
	return m
}

// Scenario: discovery classifies every worktree of the group's repo and
// pre-ticks only the clean orphan.
func TestWorktreeSweep_DiscoverClassifies(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)

	mux := agentd.BuildDashboardHandlerForTest()
	out := discoverWorktrees(t, mux, "squad")

	assert.Equal(t, "group", out.Scope)
	require.Len(t, out.Worktrees, 8, "all eight worktrees discovered")
	m := byPath(out.Worktrees)

	assert.Equal(t, "main", m["/repo"].Category)
	assert.True(t, m["/repo"].IsMain, "main worktree flagged is_main")
	assert.False(t, m["/repo"].Checked, "main never pre-ticked")

	assert.Equal(t, "live", m["/repo-wt-live"].Category, "online agent's worktree is live")
	assert.False(t, m["/repo-wt-live"].Checked, "live worktree not pre-ticked")
	require.Len(t, m["/repo-wt-live"].Agents, 1)
	assert.True(t, m["/repo-wt-live"].Agents[0].Online)

	assert.Equal(t, "agent", m["/repo-wt-agent"].Category, "offline enrolled agent's worktree is agent-bound")
	assert.False(t, m["/repo-wt-agent"].Checked, "resume-bound worktree not pre-ticked")
	require.Len(t, m["/repo-wt-agent"].Agents, 1)
	assert.False(t, m["/repo-wt-agent"].Agents[0].Online)
	assert.False(t, m["/repo-wt-agent"].Agents[0].Retired, "a still-enrolled agent is not retired")

	assert.Equal(t, "orphan", m["/repo-wt-orphan"].Category)
	assert.True(t, m["/repo-wt-orphan"].Checked, "clean orphan IS pre-ticked")
	assert.False(t, m["/repo-wt-orphan"].Dirty)

	assert.Equal(t, "orphan", m["/repo-wt-dirty"].Category)
	assert.True(t, m["/repo-wt-dirty"].Dirty)
	assert.False(t, m["/repo-wt-dirty"].Checked, "dirty orphan left for review, not pre-ticked")

	// A clean worktree whose only bound agent is retired is its own
	// category and IS pre-ticked — the janitor's prime cleanup target.
	assert.Equal(t, "retired", m["/repo-wt-retired"].Category, "retired agent's worktree is its own category")
	assert.True(t, m["/repo-wt-retired"].Checked, "clean retired-agent worktree IS pre-ticked")
	assert.False(t, m["/repo-wt-retired"].Dirty)
	require.Len(t, m["/repo-wt-retired"].Agents, 1)
	assert.False(t, m["/repo-wt-retired"].Agents[0].Online)
	assert.True(t, m["/repo-wt-retired"].Agents[0].Retired, "the bound agent is flagged retired")

	// ...but a dirty one is held back for review, exactly like a dirty orphan.
	assert.Equal(t, "retired", m["/repo-wt-retired-dirty"].Category)
	assert.True(t, m["/repo-wt-retired-dirty"].Dirty)
	assert.False(t, m["/repo-wt-retired-dirty"].Checked, "dirty retired worktree left for review, not pre-ticked")

	// The mixed worktree binds a retired AND a still-active agent. The "all
	// retired" gate must keep it in the protected "agent" bucket — an "any
	// retired" regression would mis-tick it. (Proves the gate's defensive core.)
	mix := m["/repo-wt-mixed"]
	assert.Equal(t, "agent", mix.Category, "a still-active bound agent keeps the worktree protected")
	assert.False(t, mix.Checked, "mixed worktree must not be pre-ticked")
	require.Len(t, mix.Agents, 2, "both bound agents are reported")
	var retired, active int
	for _, a := range mix.Agents {
		if a.Retired {
			retired++
		} else {
			active++
		}
	}
	assert.Equal(t, 1, retired, "exactly one bound agent is retired")
	assert.Equal(t, 1, active, "exactly one bound agent is still active")
}

// Scenario: the global discovery endpoint scans the union of every group's
// repos. Two groups pointing into the same repo produce one candidate set, not
// duplicate worktree rows (or duplicate repo labels).
func TestWorktreeSweep_DiscoverAllGroupsDeduplicatesSharedRepos(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)
	f.HaveGroup("another-squad")
	_, err := db.SetAgentGroupDefaultCwd("another-squad", "/repo-wt-agent")
	require.NoError(t, err, "set second group's shared repo cwd")

	mux := agentd.BuildDashboardHandlerForTest()
	out := discoverAllWorktrees(t, mux)

	assert.Equal(t, "all", out.Scope)
	assert.Equal(t, []string{"another-squad", "squad"}, out.Groups)
	assert.Equal(t, []string{"/repo"}, out.RepoRoots, "shared repo is reported once")
	require.Len(t, out.Worktrees, 8, "shared worktrees are not duplicated across groups")
	assert.Equal(t, "/repo", byPath(out.Worktrees)["/repo-wt-orphan"].RepoRoot,
		"linked worktrees identify their main repo")
}

// Stale administrative entries have no `git worktree list` stanza, so they
// travel beside checkout rows as one pre-selected aggregate per repo. Reason
// counts keep the live dry-run inspectable without inventing checkout paths.
func TestWorktreeSweep_DiscoverIncludesPrunableRepoReasonCounts(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)
	t.Cleanup(agentd.SetPruneWorktreeFnsForTest(
		func(dir string) ([]worktree.PrunableWorktree, error) {
			require.Equal(t, "/repo", dir)
			return []worktree.PrunableWorktree{
				{AdminDir: "old-a", Reason: "gitdir file does not exist"},
				{AdminDir: "old-b", Reason: "gitdir file does not exist"},
				{AdminDir: "old-c", Reason: "administrative entry is unreadable"},
			}, nil
		},
		func(string) (string, error) {
			t.Fatal("discovery must never prune")
			return "", nil
		},
	))

	out := discoverWorktrees(t, agentd.BuildDashboardHandlerForTest(), "squad")
	require.Len(t, out.PrunableRepos, 1)
	row := out.PrunableRepos[0]
	assert.Equal(t, "/repo", row.RepoRoot)
	assert.Equal(t, 3, row.Count)
	assert.True(t, row.Checked, "bookkeeping-only cleanup is pre-selected")
	require.Len(t, row.Reasons, 2)
	assert.Equal(t, "gitdir file does not exist", row.Reasons[0].Reason)
	assert.Equal(t, 2, row.Reasons[0].Count)
	assert.Equal(t, "administrative entry is unreadable", row.Reasons[1].Reason)
	assert.Equal(t, 1, row.Reasons[1].Count)
}

func TestWorktreeSweep_DiscoverSurfacesPrunePreviewErrors(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)
	t.Cleanup(agentd.SetPruneWorktreeFnsForTest(
		func(string) ([]worktree.PrunableWorktree, error) {
			return nil, errors.New("permission denied reading worktree metadata")
		},
		func(string) (string, error) { return "", nil },
	))

	out := discoverWorktrees(t, agentd.BuildDashboardHandlerForTest(), "squad")
	assert.Empty(t, out.PrunableRepos)
	require.Len(t, out.PruneErrors, 1, "a failed preview must not masquerade as zero stale records")
	assert.Equal(t, "/repo", out.PruneErrors[0].RepoRoot)
	assert.Contains(t, out.PruneErrors[0].Detail, "permission denied")
}

// Git exits 0 even when a sandbox bind mount makes every administrative
// deletion fail. The handler must judge the post-state, not that status: a
// nil prune error with an unchanged dry-run is an honest failed outcome.
func TestWorktreeSweep_PruneExitZeroWithoutProgressIsFailed(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)
	previewCalls := 0
	pruneCalls := 0
	stale := []worktree.PrunableWorktree{
		{AdminDir: "old-a", Reason: "gitdir file does not exist"},
		{AdminDir: "old-b", Reason: "gitdir file does not exist"},
	}
	t.Cleanup(agentd.SetPruneWorktreeFnsForTest(
		func(dir string) ([]worktree.PrunableWorktree, error) {
			require.Equal(t, "/repo", dir)
			previewCalls++
			return stale, nil // unchanged before and after prune
		},
		func(dir string) (string, error) {
			require.Equal(t, "/repo", dir)
			pruneCalls++
			return "error: failed to delete '.git/worktrees/old-a': Device or resource busy", nil
		},
	))

	body := `{"paths":[],"prune_roots":["/repo"],"delete_branches":true}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	var out sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, 2, previewCalls, "contract is dry-run before, then dry-run after")
	assert.Equal(t, 1, pruneCalls)
	assert.Zero(t, out.Pruned)
	assert.Equal(t, 2, out.PruneRemaining)
	assert.Equal(t, 1, out.PruneFailed)
	require.Len(t, out.PruneOutcomes, 1)
	assert.Equal(t, "failed", out.PruneOutcomes[0].Result)
	assert.Equal(t, 2, out.PruneOutcomes[0].Before)
	assert.Zero(t, out.PruneOutcomes[0].Cleared)
	assert.Equal(t, 2, out.PruneOutcomes[0].Remaining)
	assert.Contains(t, out.PruneOutcomes[0].Detail, "0 of 2 stale Git records cleared; 2 remain")
	assert.Contains(t, out.PruneOutcomes[0].Detail, "active agent sandbox may be holding bind mounts")
	assert.Contains(t, out.PruneOutcomes[0].Detail, "Device or resource busy",
		"stderr is preserved as advisory detail even though prune returned nil")
}

func TestWorktreeSweep_PruneAccountingUsesEntryIdentity(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)
	previews := [][]worktree.PrunableWorktree{
		{{AdminDir: "old-a"}, {AdminDir: "old-b"}},
		{{AdminDir: "new-c"}},
	}
	t.Cleanup(agentd.SetPruneWorktreeFnsForTest(
		func(string) ([]worktree.PrunableWorktree, error) {
			out := previews[0]
			previews = previews[1:]
			return out, nil
		},
		func(string) (string, error) { return "", nil },
	))

	body := `{"prune_roots":["/repo"]}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var out sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.PruneOutcomes, 1)
	assert.Equal(t, 2, out.PruneOutcomes[0].Cleared,
		"both original identities cleared even though a new stale record appeared concurrently")
	assert.Equal(t, 1, out.PruneOutcomes[0].Remaining, "post-state reports the new live remainder")
	assert.Equal(t, "partial", out.PruneOutcomes[0].Result)
}

func TestWorktreeSweep_PruneProtectionRestoreFailureIsPartial(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)
	previews := [][]worktree.PrunableWorktree{{{AdminDir: "old-a"}}, {}}
	t.Cleanup(agentd.SetPruneWorktreeFnsForTest(
		func(string) ([]worktree.PrunableWorktree, error) {
			out := previews[0]
			previews = previews[1:]
			return out, nil
		},
		func(string) (string, error) {
			return "", &worktree.PruneProtectionRestoreError{Err: errors.New("unlock listed worktree: permission denied")}
		},
	))

	body := `{"prune_roots":["/repo"]}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var out sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, 1, out.Pruned, "the requested invisible record was verified cleared")
	assert.Equal(t, 1, out.PruneFailed, "protection restore failures are never successful notifications")
	require.Len(t, out.PruneOutcomes, 1)
	assert.Equal(t, "partial", out.PruneOutcomes[0].Result)
	assert.Contains(t, out.PruneOutcomes[0].Detail, "restoring temporary protection")
	assert.Contains(t, out.PruneOutcomes[0].Detail, "permission denied")
}

func TestWorktreeSweep_PruneRejectsRepoOutsideGroupScope(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	repoFixture(t, f)
	t.Cleanup(agentd.SetPruneWorktreeFnsForTest(
		func(string) ([]worktree.PrunableWorktree, error) {
			t.Fatal("an out-of-scope repo must not be previewed")
			return nil, nil
		},
		func(string) (string, error) {
			t.Fatal("an out-of-scope repo must not be pruned")
			return "", nil
		},
	))

	body := `{"prune_roots":["/outside-repo"]}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var out sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, 1, out.PruneSkipped)
	require.Len(t, out.PruneOutcomes, 1)
	assert.Equal(t, "/outside-repo", out.PruneOutcomes[0].RepoRoot)
	assert.Equal(t, "skipped", out.PruneOutcomes[0].Result)
	assert.Equal(t, "repo is not in the current group cleanup scope", out.PruneOutcomes[0].Detail)
}

// Regression: PostToolUse can track an edit outside the worktree an agent was
// launched in. The global dialog must still show that startup worktree as live,
// and the execute-time recheck must keep it even if a stale browser submits the
// path explicitly.
func TestWorktreeSweep_GlobalProtectsLiveAgentStartupRootAfterMove(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)

	const (
		repo    = "/repo"
		startup = "/repo-wt-startup"
		scratch = "/scratchpad"
		conv    = "wmov-1111-2222-3333-4444"
	)
	f.HaveConvWithTitle(conv, "moved-worker")
	f.HaveAliveSession(conv, "spwn-moved", "tmux-moved", startup)
	f.HaveEnrolledAgent(conv)
	require.NoError(t, db.UpsertAgentWorkdir(conv, scratch, "", ""),
		"track the agent's latest edit outside its launch worktree")
	f.HaveGroup("squad")
	f.HaveMember("squad", conv)
	_, err := db.SetAgentGroupDefaultCwd("squad", repo)
	require.NoError(t, err, "set group default cwd")

	fs := &fakeSweep{
		worktrees: []worktree.WorktreeInfo{
			{Path: repo, Branch: "main", IsMain: true},
			{Path: startup, Branch: "startup"},
		},
		roots: map[string]string{
			repo: repo,
		},
		statuses: map[string]worktree.WorktreeStatus{
			repo:    {Root: repo, Branch: "main", Kind: "main"},
			startup: {Root: startup, Branch: "startup", Kind: "linked"},
			scratch: {Kind: "none"},
		},
	}
	installFakeSweep(t, fs)

	mux := agentd.BuildDashboardHandlerForTest()
	out := discoverAllWorktrees(t, mux)
	startupRow := byPath(out.Worktrees)[startup]
	assert.Equal(t, "live", startupRow.Category,
		"moving elsewhere must not make the startup worktree an orphan")
	assert.False(t, startupRow.Checked, "a live startup worktree is never pre-ticked")
	require.Len(t, startupRow.Agents, 1)
	agentID, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	assert.Equal(t, agentID, startupRow.Agents[0].AgentID,
		"startup ownership is reported through the stable actor identity")
	assert.Equal(t, conv, startupRow.Agents[0].ConvID)
	assert.True(t, startupRow.Agents[0].Online)

	body := `{"paths":["` + startup + `"],"delete_branches":true}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var cleanup sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &cleanup))
	assert.Equal(t, 1, cleanup.Skipped)
	assert.Zero(t, cleanup.Removed)
	assert.False(t, fs.wasRemoved(startup),
		"submit-time validation must keep a live agent's startup worktree")
}

// A conversation rotation advances an actor's current conv-id; it does not
// retire the actor or release the startup worktree recorded by the predecessor
// generation. Discovery and submit-time protection both follow the stable
// agent identity until that actor is explicitly retired.
func TestWorktreeSweep_ActiveActorKeepsPredecessorStartupRoot(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)

	const (
		repo        = "/repo"
		startup     = "/repo-wt-original"
		replacement = "/scratchpad-replacement"
		oldConv     = "wold-1111-2222-3333-4444"
		newConv     = "wnew-1111-2222-3333-4444"
	)
	f.HaveConvWithTitle(oldConv, "worker-before-rotation")
	f.HaveConvWithTitle(newConv, "worker-after-rotation")
	f.HaveAliveSession(oldConv, "spwn-old", "tmux-old", startup)
	f.HaveEnrolledAgent(oldConv)
	agentID, err := db.AgentIDForConv(oldConv)
	require.NoError(t, err)
	require.NoError(t, db.LinkConvToAgent(newConv, agentID, db.ConvRoleGeneration, "test-rotation"))
	moved, err := db.SetAgentCurrentConv(agentID, oldConv, newConv)
	require.NoError(t, err)
	require.True(t, moved)
	f.HaveAliveSession(newConv, "spwn-new", "tmux-new", replacement)
	f.MarkOffline("tmux-new")
	f.HaveGroup("squad")
	f.HaveMember("squad", newConv)
	_, err = db.SetAgentGroupDefaultCwd("squad", repo)
	require.NoError(t, err)

	fs := &fakeSweep{
		worktrees: []worktree.WorktreeInfo{
			{Path: repo, Branch: "main", IsMain: true},
			{Path: startup, Branch: "original"},
		},
		roots: map[string]string{repo: repo},
		statuses: map[string]worktree.WorktreeStatus{
			repo:        {Root: repo, Branch: "main", Kind: "main"},
			startup:     {Root: startup, Branch: "original", Kind: "linked"},
			replacement: {Kind: "none"},
		},
	}
	installFakeSweep(t, fs)

	mux := agentd.BuildDashboardHandlerForTest()
	row := byPath(discoverAllWorktrees(t, mux).Worktrees)[startup]
	assert.Equal(t, "live", row.Category,
		"a predecessor startup root remains owned by its active actor")
	assert.False(t, row.Checked, "rotation alone must never make the root a default cleanup candidate")
	require.Len(t, row.Agents, 1)
	assert.Equal(t, agentID, row.Agents[0].AgentID)
	assert.Equal(t, newConv, row.Agents[0].ConvID,
		"the stable actor claim leads with its current conversation generation")
	assert.True(t, row.Agents[0].Online,
		"a predecessor that outlives an offline successor keeps the actor online")
	assert.False(t, row.Agents[0].Retired)

	body := `{"paths":["` + startup + `"],"delete_branches":true}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var cleanup sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &cleanup))
	assert.Equal(t, 1, cleanup.Skipped)
	assert.Zero(t, cleanup.Removed)
	assert.False(t, fs.wasRemoved(startup))
}

// A conv-id can have more than one live session row (for example, an
// auto-register duplicate) and each pane can have a different launch CWD.
// Cleanup must claim every recorded startup rather than only the newest row
// ResolveLocation happens to select.
func TestWorktreeSweep_ProtectsEveryLiveSessionStartupForOneConv(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)

	const (
		repo   = "/repo"
		first  = "/repo-wt-first"
		second = "/repo-wt-second"
		conv   = "wdup-1111-2222-3333-4444"
	)
	f.HaveConvWithTitle(conv, "duplicate-session-worker")
	f.HaveAliveSession(conv, "spwn-first", "tmux-first", first)
	f.HaveAliveSession(conv, "spwn-second", "tmux-second", second)
	f.HaveEnrolledAgent(conv)
	f.HaveGroup("squad")
	f.HaveMember("squad", conv)
	_, err := db.SetAgentGroupDefaultCwd("squad", repo)
	require.NoError(t, err)

	fs := &fakeSweep{
		worktrees: []worktree.WorktreeInfo{
			{Path: repo, Branch: "main", IsMain: true},
			{Path: first, Branch: "first"},
			{Path: second, Branch: "second"},
		},
		roots: map[string]string{repo: repo},
		statuses: map[string]worktree.WorktreeStatus{
			repo:   {Root: repo, Branch: "main", Kind: "main"},
			first:  {Root: first, Branch: "first", Kind: "linked"},
			second: {Root: second, Branch: "second", Kind: "linked"},
		},
	}
	installFakeSweep(t, fs)

	mux := agentd.BuildDashboardHandlerForTest()
	rows := byPath(discoverAllWorktrees(t, mux).Worktrees)
	for _, path := range []string{first, second} {
		row := rows[path]
		assert.Equal(t, "live", row.Category, path)
		assert.False(t, row.Checked, path)
		require.Len(t, row.Agents, 1, path)
		assert.True(t, row.Agents[0].Online, path)
	}

	body := `{"paths":["` + first + `","` + second + `"],"delete_branches":true}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var cleanup sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &cleanup))
	assert.Equal(t, 2, cleanup.Skipped)
	assert.Zero(t, cleanup.Removed)
	assert.False(t, fs.wasRemoved(first))
	assert.False(t, fs.wasRemoved(second))
}

// Scenario: the explicit-path cleanup removes the picked orphans (with
// their branches), skips the main repo and the live-agent worktree, and
// prunes the repo afterwards.
func TestWorktreeSweep_CleanupRemovesAndProtects(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	fs := repoFixture(t, f)

	mux := agentd.BuildDashboardHandlerForTest()
	body := `{"paths":["/repo-wt-orphan","/repo-wt-dirty","/repo-wt-live","/repo"],"delete_branches":true}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	var out sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))

	assert.Equal(t, 2, out.Removed, "two orphans removed")
	assert.Equal(t, 2, out.Branches, "both orphan branches deleted")
	assert.Equal(t, 2, out.Skipped, "main + live worktree skipped")
	assert.Equal(t, 0, out.Failed)

	assert.True(t, fs.wasRemoved("/repo-wt-orphan"))
	assert.True(t, fs.wasRemoved("/repo-wt-dirty"))
	assert.False(t, fs.wasRemoved("/repo-wt-live"), "live-agent worktree must be kept")
	assert.False(t, fs.wasRemoved("/repo"), "main repo must be kept")

	// Per-path reasons surfaced to the modal.
	reasons := map[string]string{}
	for _, o := range out.Outcomes {
		reasons[o.Path] = o.Result
	}
	assert.Equal(t, "removed_with_branch", reasons["/repo-wt-orphan"])
	assert.Equal(t, "skipped", reasons["/repo-wt-live"])
	assert.Equal(t, "skipped", reasons["/repo"])
}

// Scenario: with delete_branches off, only the worktree directory goes —
// the branch is kept.
func TestWorktreeSweep_CleanupKeepsBranchWhenOff(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	fs := repoFixture(t, f)

	mux := agentd.BuildDashboardHandlerForTest()
	body := `{"paths":["/repo-wt-orphan"],"delete_branches":false}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	var out sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, 1, out.Removed)
	assert.Equal(t, 0, out.Branches, "branch kept when delete_branches is off")
	assert.True(t, fs.wasRemoved("/repo-wt-orphan"))
}

// Scenario: the default-on branch option deletes a branch whose commits survive
// elsewhere, keeps one holding the only copy of its commits, and force-deletes
// that one only while it is the branch and tip the human confirmed. Real git,
// real worktrees.
func TestWorktreeSweep_UnpublishedBranchNeedsNamedConfirmation(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	root := testutil.CanonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	require.NoError(t, os.Mkdir(repo, 0755))
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return strings.TrimSpace(string(out))
	}
	git(repo, "init", "-b", "main")
	git(repo, "config", "user.name", "Test")
	git(repo, "config", "user.email", "test@example.com")
	git(repo, "commit", "--allow-empty", "-m", "base")
	paths := map[string]string{}
	for _, branch := range []string{"merged", "precious", "doomed", "moved", "switched"} {
		paths[branch] = filepath.Join(root, branch)
		git(repo, "worktree", "add", "-b", branch, paths[branch])
		if branch != "merged" {
			git(paths[branch], "commit", "--allow-empty", "-m", branch)
		}
	}
	f.HaveGroup("sweep")
	_, err := db.SetAgentGroupDefaultCwd("sweep", repo)
	require.NoError(t, err)
	confirm := func(branch string) map[string]string {
		return map[string]string{"path": paths[branch], "branch": branch, "tip": git(repo, "rev-parse", branch)}
	}
	confirmed := []map[string]string{confirm("doomed"), confirm("moved"), confirm("switched")}
	// Both drift after the confirmation: new work lands on one worktree, and
	// the other moves to a branch the human never saw.
	git(paths["moved"], "commit", "--allow-empty", "-m", "after the confirmation")
	git(paths["switched"], "switch", "-c", "unseen")
	git(paths["switched"], "commit", "--allow-empty", "-m", "unseen work")
	body, err := json.Marshal(map[string]any{
		"paths":           []string{paths["merged"], paths["precious"], paths["doomed"], paths["moved"], paths["switched"]},
		"delete_branches": true,
		"force_branches":  confirmed,
	})
	require.NoError(t, err)
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", bytes.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	var out struct {
		sweepCleanupWire
		BranchesKept int `json:"branches_kept"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, 5, out.Removed, "every selected worktree directory goes")
	assert.Equal(t, 2, out.Branches)
	assert.Equal(t, 3, out.BranchesKept)
	details := map[string]string{}
	for _, o := range out.Outcomes {
		details[o.Path] = o.Detail
	}
	assert.Contains(t, details[paths["precious"]], "branch precious kept: 1 unpublished commits")
	assert.Contains(t, details[paths["moved"]], "branch moved kept: it changed")
	assert.Contains(t, details[paths["switched"]], "branch unseen kept: 2 unpublished commits")
	assert.Equal(t, "main\nmoved\nprecious\nswitched\nunseen", git(repo, "branch", "--format=%(refname:short)"))
}

// Regression: Git remains the authority after a worktree directory is deleted
// out-of-band. Both branch-backed and detached registrations still appear in
// discovery and must be removable through the surviving main checkout.
func TestWorktreeSweep_CleanupRemovesMissingRegisteredWorktrees(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("squad")
	_, err := db.SetAgentGroupDefaultCwd("squad", "/repo")
	require.NoError(t, err)

	const (
		repo        = "/repo"
		attached    = "/repo-wt-missing-attached"
		detached    = "/repo-wt-missing-detached"
		liveMissing = "/repo-wt-missing-live"
	)
	const liveConv = "wmsl-1111-2222-3333-4444"
	f.HaveConvWithTitle(liveConv, "missing-live-worker")
	f.HaveAliveSession(liveConv, "spwn-wmsl", "tmux-wmsl",
		filepath.Join(liveMissing, "nested"))
	f.HaveEnrolledAgent(liveConv)
	fs := &fakeSweep{
		worktrees: []worktree.WorktreeInfo{
			{Path: repo, Branch: "main", IsMain: true},
			{Path: attached, Branch: "feature-stale"},
			{Path: detached},
			{Path: liveMissing, Branch: "feature-live"},
		},
		roots: map[string]string{repo: repo},
		statuses: map[string]worktree.WorktreeStatus{
			repo: {Root: repo, Branch: "main", Kind: "main"},
			// Missing paths intentionally inspect as Kind "none".
		},
	}
	installFakeSweep(t, fs)

	mux := agentd.BuildDashboardHandlerForTest()
	discovered := byPath(discoverWorktrees(t, mux, "squad").Worktrees)
	assert.Contains(t, discovered, attached)
	assert.Contains(t, discovered, detached)
	assert.Contains(t, discovered, liveMissing)
	assert.Equal(t, "feature-stale", discovered[attached].Branch)
	assert.Empty(t, discovered[detached].Branch, "detached registration has no branch")
	assert.Equal(t, "live", discovered[liveMissing].Category,
		"a live agent's missing startup path remains protected")

	body := `{"paths":["` + attached + `","` + detached + `","` + liveMissing + `"],"delete_branches":true}`
	r, err := http.NewRequest(http.MethodPost, "/api/worktrees/cleanup", strings.NewReader(body))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/json")
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	var out sweepCleanupWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, 2, out.Removed)
	assert.Equal(t, 1, out.Branches, "only the attached worktree has a branch to delete")
	assert.Equal(t, 1, out.Skipped, "the live agent's missing worktree remains protected")
	assert.Zero(t, out.Failed)
	assert.True(t, fs.wasRemoved(attached))
	assert.True(t, fs.wasRemoved(detached))
	assert.False(t, fs.wasRemoved(liveMissing))

	results := map[string]string{}
	for _, outcome := range out.Outcomes {
		results[outcome.Path] = outcome.Result
	}
	assert.Equal(t, "removed_with_branch", results[attached])
	assert.Equal(t, "removed", results[detached])
}

// Real Git fixtures exercise the discovery wire, including conservative
// unpublished defaults and the distinction between stale and live worktrees.
func TestWorktreeSweep_RealGitSignals(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	root := testutil.CanonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	require.NoError(t, os.Mkdir(repo, 0755))
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE=2020-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2020-01-01T00:00:00Z", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return strings.TrimSpace(string(out))
	}
	git(repo, "init", "-b", "main")
	git(repo, "config", "user.name", "Test")
	git(repo, "config", "user.email", "test@example.com")
	git(repo, "commit", "--allow-empty", "-m", "base")
	git(repo, "remote", "add", "origin", "https://example.invalid/repo")
	git(repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	paths := map[string]string{}
	for _, branch := range []string{"merged", "unpublished", "published", "ahead", "gone", "stale", "live"} {
		path := filepath.Join(root, branch)
		paths[branch] = path
		git(repo, "worktree", "add", "-b", branch, path)
		if branch != "merged" && branch != "live" {
			git(path, "commit", "--allow-empty", "-m", branch)
		}
	}
	for _, branch := range []string{"published", "ahead", "gone"} {
		git(repo, "update-ref", "refs/remotes/origin/"+branch, branch)
		git(repo, "branch", "--set-upstream-to=origin/"+branch, branch)
	}
	git(repo, "update-ref", "-d", "refs/remotes/origin/gone")
	git(paths["ahead"], "commit", "--allow-empty", "-m", "ahead of upstream")
	detached := filepath.Join(root, "detached")
	git(repo, "worktree", "add", "--detach", detached, "main")
	old := time.Now().Add(-45 * 24 * time.Hour)
	for _, branch := range []string{"stale", "live"} {
		require.NoError(t, os.Chtimes(paths[branch], old, old))
	}
	const conv = "wsig-1111-2222-3333-4444"
	f.HaveConvWithTitle(conv, "active")
	f.HaveAliveSession(conv, "signal-session", "signal-tmux", paths["live"])
	f.HaveEnrolledAgent(conv)
	f.HaveGroup("signals")
	_, err := db.SetAgentGroupDefaultCwd("signals", repo)
	require.NoError(t, err)
	rows := byPath(discoverWorktrees(t, agentd.BuildDashboardHandlerForTest(), "signals").Worktrees)
	merged := rows[paths["merged"]]
	require.NotNil(t, merged.Merged)
	assert.True(t, *merged.Merged)
	assert.True(t, merged.PotentiallyDangling)
	assert.Contains(t, merged.DanglingReason, "merged")
	assert.Equal(t, "refs/remotes/origin/main", merged.BaseRef)
	unpublished := rows[paths["unpublished"]]
	require.NotNil(t, unpublished.Unpushed)
	assert.Equal(t, 1, *unpublished.Unpushed)
	assert.False(t, unpublished.Checked)
	assert.False(t, unpublished.PotentiallyDangling)
	published := rows[paths["published"]]
	require.NotNil(t, published.Unpushed)
	assert.Zero(t, *published.Unpushed)
	ahead := rows[paths["ahead"]]
	require.NotNil(t, ahead.Unpushed)
	assert.Equal(t, 1, *ahead.Unpushed)
	assert.False(t, ahead.Checked)
	require.NotNil(t, rows[detached].Merged)
	assert.True(t, *rows[detached].Merged)
	assert.True(t, rows[detached].PotentiallyDangling)
	gone := rows[paths["gone"]]
	assert.True(t, gone.UpstreamGone)
	require.NotNil(t, gone.Unpushed)
	assert.Equal(t, 1, *gone.Unpushed)
	assert.False(t, gone.Checked)
	stale := rows[paths["stale"]]
	assert.True(t, stale.Stale)
	assert.True(t, stale.PotentiallyDangling)
	assert.Contains(t, stale.DanglingReason, "30 days")
	assert.Positive(t, stale.LastCommit)
	assert.Equal(t, old.Unix(), stale.LastActivity)
	live := rows[paths["live"]]
	assert.Equal(t, "live", live.Category)
	assert.True(t, live.Stale)
	assert.False(t, live.PotentiallyDangling)
	assert.False(t, rows[repo].PotentiallyDangling)
	for _, row := range rows {
		assert.Empty(t, row.SignalError)
	}
}

// What the operator ticked is a path: a link that's there by now isn't followed
// into another repository.
func TestWorktreeSweep_LinkAtAWorktreesPath(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	root := testutil.CanonicalTempDir(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	for _, repo := range []string{"mine", "other"} {
		git("init", "-q", "-b", "main", repo)
		git("-C", repo, "commit", "-q", "--allow-empty", "-m", "one")
		git("-C", repo, "worktree", "add", "-q", "-b", "w", filepath.Join(root, repo+"-w"))
	}
	path, other := filepath.Join(root, "mine-w"), filepath.Join(root, "other-w")
	unsaved := filepath.Join(other, "unsaved")
	require.NoError(t, os.WriteFile(unsaved, nil, 0o600))
	require.NoError(t, os.Rename(path, path+"-aside"))
	require.NoError(t, os.Symlink(other, path))
	f.HaveGroup("squad")
	_, err := db.SetAgentGroupDefaultCwd("squad", filepath.Join(root, "mine"))
	require.NoError(t, err)

	mux := agentd.BuildDashboardHandlerForTest()
	tick := func() string {
		r := testharness.JSONRequest(t, http.MethodPost, "/api/worktrees/cleanup", map[string]any{"paths": []string{path}, "delete_branches": true})
		rec := testharness.Serve(mux, r)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	assert.Contains(t, tick(), "isn't a worktree's own folder any more")
	assert.FileExists(t, unsaved)

	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Rename(path+"-aside", path))
	assert.Contains(t, tick(), `"removed":1`)
	assert.NoDirExists(t, path)
	assert.FileExists(t, unsaved)
}
