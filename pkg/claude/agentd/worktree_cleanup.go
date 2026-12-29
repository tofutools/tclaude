package agentd

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

// retireWorktreeExitGrace bounds how long the deferred retire cleanup
// waits for a soft-stopped agent's pane to actually exit before it
// removes the worktree. CC's /exit can take a few seconds (it finishes
// the current turn, flushes, then closes); 60s is generous headroom.
// An agent that outlives the window keeps its worktree — reported, not
// force-removed out from under a still-live process. A var, not a const,
// so flow tests can shrink it to exercise the grace-timeout branch.
var retireWorktreeExitGrace = 60 * time.Second

// worktree_cleanup.go is the worktree-removal side of agent deletion.
// When the human deletes an agent — via the per-row delete button or
// the 🧹 cleanup modal — they may opt to also remove the git worktree
// that agent was working in. These helpers resolve that worktree and
// decide whether it's safe to remove.
//
// Safety rules:
//   - The repo's MAIN worktree is never removed (that's the human's
//     actual checkout).
//   - A worktree another, surviving agent is still working in is never
//     removed (it's "shared").
//   - A worktree whose directory is already gone is removed when a surviving
//     checkout still exposes its Git registration.
//
// inspectWorktreeFn / removeWorktreeFn are the git seam — production
// shells out via the worktree package; flow tests swap fakes with
// SetWorktreeFnsForTest so they need no real git repos.
var (
	inspectWorktreeFn = worktree.InspectWorktree
	removeWorktreeFn  = worktree.RemoveLinkedWorktree
	// removeWorktreeBranchFn is the retire-time variant: it removes the
	// worktree AND deletes its local branch (main/master always kept).
	// Delete keeps the branch (removeWorktreeFn); retire cleans up the
	// agent's git footprint once its callers have shown the branch holds
	// nothing unmerged.
	removeWorktreeBranchFn = worktree.RemoveLinkedWorktreeAndBranch
	// removeRegisteredWorktreeFn anchors removal at a surviving checkout,
	// so repo-wide cleanup can remove a Git registration even after its
	// worktree directory has disappeared.
	removeRegisteredWorktreeFn = worktree.RemoveLinkedWorktreeFrom
	// removeWorktreeAtFn is the conditional retire-time variant: the branch
	// is deleted only while it still points at the commit the caller proved
	// something about. It subsumes both removal shapes above (its first
	// argument is the optional surviving-checkout anchor), because the
	// callers that need a compare-and-swap need it on either shape.
	removeWorktreeAtFn = worktree.RemoveLinkedWorktreeAndBranchAt
	// unmergedCommitsFn counts the commits a branch deletion would lose.
	// Retire keeps a branch with any (or with an unknown count).
	unmergedCommitsFn = worktree.UnmergedCommitsIn
	// othersFilesFn is asked before git is, about what an agent has written in. Not
	// the settings: a file that they include is nothing to a removal.
	othersFilesFn = refuseOthersFiles
)

// agentWorktreeView is the cleanup-oriented view of the git worktree
// an agent has been working in.
type agentWorktreeView struct {
	Path   string `json:"path"`             // worktree root; "" when none
	Branch string `json:"branch,omitempty"` // branch checked out there
	Kind   string `json:"kind"`             // "none" | "main" | "linked"
	Shared bool   `json:"shared"`           // a surviving agent also works here
	// SharedNote names the holder when it is not a peer agent — today only a
	// live séance. Empty means the ordinary "another agent" case. Kept out of
	// the JSON surface: the dashboard gates on Shared, and this only phrases
	// the operator-facing note.
	SharedNote string `json:"-"`
	// RepoRoot is the surviving main checkout that supplied a Git
	// registration for Path. It is set when Path itself could not be
	// inspected (normally because its directory is already gone).
	RepoRoot string `json:"-"`
	// KeepBranch asks retire-time cleanup to remove the working directory
	// but leave the branch checked out there alone. Retire normally sweeps
	// an agent's whole git footprint; the AWB ready poller's automatic
	// cleanup sets this when it could not prove the branch already landed
	// on main, so unmerged commits survive as a branch the operator can
	// still reach. Kept out of the JSON surface — the dashboard never asks
	// for a half-sweep, so nothing over the wire needs to describe one.
	KeepBranch bool `json:"-"`
	// BranchTip makes the branch half of the cleanup CONDITIONAL on the
	// branch still pointing at this commit, for a caller whose licence to
	// delete rests on a proof about one specific tip. Cleanup can run long
	// after that proof — the deferred path waits for a pane to exit — and
	// the identity re-check before it (retireWorktreeDrift) compares the
	// path, kind and branch NAME, none of which notices a branch that
	// gained a commit. Empty leaves the other retire surfaces on their
	// unmerged-commit check. Ignored when KeepBranch is set.
	BranchTip string `json:"-"`
	// AskedBy is the agent that the answer goes to, "" for the operator; see
	// withoutGitsWords.
	AskedBy string `json:"-"`
	// Sandboxed: the agent ran in a sandbox, or it can't be told.
	Sandboxed bool `json:"-"`
	// Unsure: the agent edited there last, but it isn't what it was started in or
	// what was made for it. Then nothing unsaved is removed.
	Unsure bool `json:"-"`
	// Identity is of the folder that was looked at, to be the same at its removal.
	Identity worktree.Identity `json:"-"`
}

// Removable reports whether cleanup may delete this worktree: it must
// be a linked worktree (never the main repo) that no surviving agent
// is working in.
func (v agentWorktreeView) Removable() bool {
	return v.Kind == "linked" && v.Path != "" && !v.Shared
}

// inspectAgentWorktree resolves the git worktree an agent has been
// working in. It reads the agent's stored Location (no git — the hook
// already resolved the worktree root at edit time) for the directory,
// then classifies that directory's worktree. Shared is left false;
// callers fill it via otherAgentWorktreeRoots with the right
// exclusion set.
func inspectAgentWorktree(convID string) agentWorktreeView {
	// The ordinary case has an accessible checkout and InspectWorktree can
	// classify it directly. Building the global registration fallback first is
	// surprisingly expensive: it walks every group and historical session dir,
	// then runs Git once or more per distinct repository. Reserve that scan for
	// the exceptional case it exists to support — a linked worktree directory
	// that was deleted out-of-band while its Git registration survives.
	dirs, own, sandboxed := agentWorktreeDirs(convID)
	wt := inspectWorktreeDirs(dirs, nil)
	if wt.Kind == "none" && worktreeDirsNeedRegistrationFallback(dirs) {
		wt = inspectWorktreeDirs(dirs, registeredWorktreesForCleanup())
	}
	// Exactly that folder, by the path alone: the one above it, or one that a link
	// leads to since, isn't what it was given.
	if sandboxed && wt.Path != "" && !slices.ContainsFunc(own, func(dir string) bool { return filepath.Clean(dir) == wt.Path }) {
		wt = agentWorktreeView{Kind: "none"}
	}
	wt.Sandboxed = sandboxed
	if !sandboxed && wt.Kind == "linked" {
		wt.Unsure = !slices.ContainsFunc(own, func(dir string) bool {
			return dirContains(wt.Path, dir) && (wt.RepoRoot != "" || inspectWorktreeFn(dir).Root == wt.Path)
		})
	}
	return wt
}

// agentWorktreeDirs are the folders in which an agent's worktree is looked for.
// own are those that tclaude started it in or made for it. Where it edited last is
// what its hooks say, so for one in a sandbox that doesn't count.
func agentWorktreeDirs(convID string) (dirs, own []string, sandboxed bool) {
	exempt, err := dirWriteProofCallerExempt(convID)
	sandboxed = err != nil || !exempt
	loc := agentwire.ResolveLocation(convID)
	if !sandboxed {
		// Not CurrentDir, the root as git named it then, unless the folder is gone.
		edited := loc.EditDir
		if _, err := os.Lstat(edited); os.IsNotExist(err) {
			edited = loc.CurrentDir
		}
		dirs = append(dirs, edited, loc.StartupDir)
	}
	if sess, err := db.FindSessionByConvID(convID); err == nil && sess != nil {
		if sandboxed && !childSandboxGrantsDirWrite(sess.Harness, sess.HarnessBuiltinMode, sess.SandboxImplementation) {
			// It could only read there, so who started it had nothing to prove.
			return nil, nil, true
		}
		own = append(own, sess.Cwd)
		if physical, err := recordedStartupDir(sess); err == nil {
			own = append(own, physical)
		}
	}
	if agent, err := db.AgentIDForConv(convID); err == nil {
		if made, err := db.GetAgentStartupSnapshot(agent); err == nil && made != nil && made.WorktreePath != "" {
			own = append([]string{made.WorktreePath}, own...)
		}
	}
	if sandboxed {
		// Where a link is now, isn't where it was started.
		own = slices.DeleteFunc(own, func(dir string) bool { return !withoutLinks(dir) })
	}
	return append(dirs, own...), own, sandboxed
}

// withoutLinks: no part of the path is a link, as far as it's there.
func withoutLinks(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for at := filepath.Clean(path); at != filepath.Dir(at); at = filepath.Dir(at) {
		if info, err := os.Lstat(at); err == nil && info.Mode()&os.ModeSymlink != 0 || err != nil && !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

// worktreeDirsNeedRegistrationFallback distinguishes the recovery case from
// an ordinary accessible directory that simply is not a Git worktree. The
// global registration scan can recover a linked worktree deleted out-of-band,
// but has nothing to add for an existing non-repository directory.
func worktreeDirsNeedRegistrationFallback(dirs []string) bool {
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return true
		}
	}
	return false
}

func inspectWorktreeDirs(
	dirs []string,
	registered map[string]registeredSweepWorktree,
) agentWorktreeView {
	seen := map[string]bool{}
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		claimDir := cleanClaimDir(dir)
		inspectKey := filepath.Clean(dir)
		if claimDir == "" || seen[inspectKey] {
			continue
		}
		seen[inspectKey] = true
		// Preserve the caller's spelling at the inspection seam. In
		// particular, macOS temp paths commonly start with /var while their
		// canonical spelling starts with /private/var; InspectWorktree can
		// resolve either, but test seams and other callers expect the stored
		// path they supplied.
		st := inspectWorktreeFn(dir)
		if st.Kind != "none" {
			return agentWorktreeView{Path: st.Root, Branch: st.Branch, Kind: st.Kind, Identity: st.Identity}
		}
		if reg, ok := registeredWorktreeForDir(registered, claimDir); ok {
			kind := "linked"
			if reg.Info.IsMain {
				kind = "main"
			}
			return agentWorktreeView{
				Path:     reg.Info.Path,
				Branch:   reg.Info.Branch,
				Kind:     kind,
				RepoRoot: reg.RepoRoot,
				Identity: worktree.IdentityOf(reg.Info.Path),
			}
		}
	}
	return agentWorktreeView{Kind: "none"}
}

// agentWorktreeClaimSnapshot is one operation's stable view of worktree
// ownership. dirClaims maps every immutable startup dir (plus the tracked
// current dir) to the active agents / live panes using it;
// views carries any target worktrees pre-resolved by the caller.
//
// complete is false when any global discovery step failed. Deletion safety
// fails closed in that case: shared reports every non-empty path as claimed.
type agentWorktreeClaimSnapshot struct {
	views     map[string]agentWorktreeView
	dirClaims map[string]map[string]bool
	complete  bool
	timing    agentWorktreeClaimTiming
}

// agentWorktreeClaimTiming makes a slow retire-dialog probe diagnosable from
// the browser's Server-Timing panel without enabling daemon-wide debug logs.
// The values deliberately describe only read-only discovery; target Git
// inspection is reported separately by dashboardAgentWorktree.
type agentWorktreeClaimTiming struct {
	sessions time.Duration
	agents   time.Duration
	tmux     time.Duration
	claims   time.Duration
	runtimes time.Duration
}

// captureAgentWorktreeClaims returns the worktrees in use by active agents or
// actually-live panes at one point in time.
//
// Session rows are historical: retiring an agent deliberately keeps its
// conversation and session metadata. Therefore row existence alone is not
// proof that the worktree is still claimed. Count every active agent (online
// or offline), plus any actually-live pane (including a retired/plain
// conversation left running). An offline retired/plain conversation and an
// offline superseded generation no longer claim their recorded worktree.
//
// Tmux names are reusable after a pane exits. Each live name is bound to its
// newest launch row (created_at, then updated_at). Status is deliberately not
// a discriminator: SessionEnd can mark the real owner exited just before its
// tmux pane disappears. Exact timestamp ties retain every candidate and fail
// conservatively across their roots.
//
// Two claimants sit outside those rules because they are daemon-owned processes
// with no pane and no session row of their own, and both would otherwise land in
// a directory this snapshot calls unclaimed:
//
//   - A live séance, via heldSeanceWorktrees (TCL-1026). Its subprocess runs in
//     a PREDECESSOR generation's cwd — precisely the offline superseded
//     conversation the paragraph above stops counting. In-memory, so it does not
//     survive a killed daemon; holdSeanceWorktree states that residual.
//   - A live managed OpenCode server, via ListOpenCodeRuntimes (TCL-1027).
//     Started with cwd set to the launch dir before the pane fork, so it holds
//     the directory until the forked `session new` writes the row. Durable, so
//     liveness is the runtime manager's own PID check — a row alone would pin
//     the worktree forever after a crash.
//
// This check is still NOT total: it sees only what these reads have RECORDED, so
// a live process in a directory whose claim has not landed in them is invisible
// here. Every pane tclaude itself launches is already claim-before-process —
// session/new.go writes the session row carrying cwd
// (SaveSessionStateForLaunch) well before tmux creates the pane, so the claim
// exists by the time the harness starts. Known windows where it does not
// (TCL-1021 — the list is what was found, not a proof of completeness):
//
//   - A harness the operator started themselves, auto-registered from its first
//     hook rather than launched through tclaude. The process precedes its
//     session row by the harness's startup-to-first-hook latency. tclaude is not
//     in that launch at all, so no claim-before-launch mechanism reaches it.
//   - Between the daemon's fork and that row write, on every harness. The forked
//     `tclaude session new` deliberately does not inherit the launch dir (no
//     cmd.Dir), so no process sits in the worktree during this one — a removal
//     here fails the launch loudly instead of yanking a live agent's ground.
//   - The gap between each daemon-owned process starting and its claim landing:
//     cmd.Start to UpsertOpenCodeRuntime above, and for a séance the window is
//     closed the other way (the claim precedes the exec) but does not survive
//     the daemon being killed.
//
// Both remaining windows TCL-1021 documented rather than closed: triggering one
// requires an operator retiring a DIFFERENT agent recorded at the same worktree,
// with worktree deletion, inside the window. Assume the gap, not totality.
func captureAgentWorktreeClaims() agentWorktreeClaimSnapshot {
	snap := agentWorktreeClaimSnapshot{
		views:     map[string]agentWorktreeView{},
		dirClaims: map[string]map[string]bool{},
	}
	stage := time.Now()
	sessions, err := db.ListSessions()
	snap.timing.sessions = time.Since(stage)
	if err != nil {
		return snap
	}
	stage = time.Now()
	active, err := db.ListActiveAgents()
	snap.timing.agents = time.Since(stage)
	if err != nil {
		return snap
	}
	stage = time.Now()
	alive, err := session.LiveTmuxSessions()
	snap.timing.tmux = time.Since(stage)
	if err != nil {
		return snap
	}
	stage = time.Now()

	// Resolve one location per claimant. Active agents claim their immutable
	// startup root even while offline, plus their tracked current directory.
	// Keeping startup separate is load-bearing: a PostToolUse edit elsewhere
	// must not make cleanup forget the directory the agent was launched in.
	// Live panes claim their recorded session cwd regardless of enrollment
	// state so cleanup can never remove a running process's root.
	claimants := map[string]bool{}
	extraDirs := map[string]map[string]bool{}
	latestSessions := map[string][]*db.SessionRow{}
	addExtraDir := func(convID, dir string) {
		dir = cleanClaimDir(dir)
		if convID == "" || dir == "" {
			return
		}
		if extraDirs[convID] == nil {
			extraDirs[convID] = map[string]bool{}
		}
		extraDirs[convID][dir] = true
	}
	for _, a := range active {
		if a.CurrentConvID != "" {
			claimants[a.CurrentConvID] = true
		}
	}
	liveOwners := map[string][]*db.SessionRow{}
	for _, s := range sessions {
		if s.ConvID != "" {
			cur := latestSessions[s.ConvID]
			switch {
			case len(cur) == 0 || compareSessionLaunchRecency(s, cur[0]) > 0:
				latestSessions[s.ConvID] = []*db.SessionRow{s}
			case compareSessionLaunchRecency(s, cur[0]) == 0:
				latestSessions[s.ConvID] = append(cur, s)
			}
		}
		if s.ConvID == "" || s.TmuxSession == "" {
			continue
		}
		if _, ok := alive[s.TmuxSession]; !ok {
			continue
		}
		cur := liveOwners[s.TmuxSession]
		if len(cur) == 0 {
			liveOwners[s.TmuxSession] = []*db.SessionRow{s}
			continue
		}
		switch compareSessionLaunchRecency(s, cur[0]) {
		case 1:
			liveOwners[s.TmuxSession] = []*db.SessionRow{s}
		case 0:
			liveOwners[s.TmuxSession] = append(cur, s)
		}
	}
	for _, owners := range liveOwners {
		for _, s := range owners {
			claimants[s.ConvID] = true
			addExtraDir(s.ConvID, s.Cwd)
			physical, _ := recordedStartupDir(s)
			addExtraDir(s.ConvID, physical)
		}
	}
	for convID, sessions := range latestSessions {
		for _, sess := range sessions {
			physical, _ := recordedStartupDir(sess)
			addExtraDir(convID, physical)
		}
	}

	for convID := range claimants {
		loc := agentwire.ResolveLocation(convID)
		for _, claimDir := range []string{loc.StartupDir, loc.CurrentDir} {
			addExtraDir(convID, claimDir)
		}
		for _, sess := range latestSessions[convID] {
			physical, _ := recordedStartupDir(sess)
			addExtraDir(convID, physical)
		}
		for claimDir := range extraDirs[convID] {
			if snap.dirClaims[claimDir] == nil {
				snap.dirClaims[claimDir] = map[string]bool{}
			}
			snap.dirClaims[claimDir][convID] = true
		}
	}
	snap.timing.claims = time.Since(stage)
	// Managed OpenCode servers. startOpenCodeRuntimeForSpawn launches these with
	// cmd.Dir set to the launch dir BEFORE the pane fork, so between that start
	// and the forked `session new` writing its session row a real process holds
	// the directory with nothing above to claim it. The row is already durable —
	// UpsertOpenCodeRuntime stamps Cwd right after the process starts — so this
	// is a read, not a mechanism (TCL-1027).
	//
	// Liveness is the PID check the runtime manager itself uses. A row alone is
	// not proof: rows outlive a crashed daemon, and an unconditional claim would
	// pin the worktree forever. A namespaced conv-id lets retirement identify
	// and stop its own server without mistaking it for a peer claimant.
	stage = time.Now()
	runtimes, err := db.ListOpenCodeRuntimes()
	snap.timing.runtimes = time.Since(stage)
	if err != nil {
		return snap
	}
	for _, runtime := range runtimes {
		dir := cleanClaimDir(runtime.Cwd)
		if dir == "" || !session.IsProcessAlive(runtime.PID) {
			continue
		}
		if snap.dirClaims[dir] == nil {
			snap.dirClaims[dir] = map[string]bool{}
		}
		snap.dirClaims[dir][openCodeRuntimeClaimant(runtime.ConvID)] = true
	}

	// Live séances last, under a synthetic claimant no retirement can exclude.
	// This is an in-process read, so it cannot fail and never clears complete.
	for _, dir := range heldSeanceWorktrees() {
		if snap.dirClaims[dir] == nil {
			snap.dirClaims[dir] = map[string]bool{}
		}
		snap.dirClaims[dir][seanceClaimant] = true
	}
	snap.complete = true
	return snap
}

// openCodeRuntimeClaimant is the claimant for a live managed OpenCode server.
// Its namespace is load-bearing: generic deletion never excludes the server,
// while retirement may exclude only its target's server from the preview and
// then stops that exact runtime after the pane exits, before removal.
const openCodeRuntimeClaimantPrefix = "opencode-runtime:live:"

func openCodeRuntimeClaimant(convID string) string {
	return openCodeRuntimeClaimantPrefix + convID
}

// openCodeRuntimeSharedNote phrases that outcome. The generic "shared with
// another agent" would send the operator hunting for a peer that does not exist
// and give them no reason to expect a retry to succeed.
const openCodeRuntimeSharedNote = "a managed OpenCode server is still running in it"

// strongerSharedNote ranks the reason a root is held so every surface reports
// the same one. A daemon-owned holder outranks a peer agent: it is the one the
// operator cannot see in the dashboard and would otherwise go looking for.
// current is the note chosen so far; claimant is another holder of the root.
func strongerSharedNote(current, claimant string) string {
	switch {
	case claimant == seanceClaimant:
		return seanceSharedNote
	case strings.HasPrefix(claimant, openCodeRuntimeClaimantPrefix):
		if current == seanceSharedNote {
			return current
		}
		return openCodeRuntimeSharedNote
	default:
		return current
	}
}

// sharedKeptNote phrases every "kept because someone else holds it" outcome.
// note names a non-agent holder (see agentWorktreeView.SharedNote); empty falls
// back to the peer-agent wording. One helper so the surfaces cannot drift into
// telling the operator different stories about the same claim.
func sharedKeptNote(note string) string {
	if note == "" {
		note = "shared with another agent"
	}
	return "worktree kept (" + note + ")"
}

// resolve returns convID's worktree view and marks it shared when a claimant
// outside excluding uses the same root. An incomplete discovery snapshot is
// unsafe for deletion, so every non-empty path fails closed as shared.
func (s agentWorktreeClaimSnapshot) resolve(convID string, excluding map[string]bool) agentWorktreeView {
	wt, ok := s.views[convID]
	if !ok {
		wt = inspectAgentWorktree(convID)
	}
	if wt.Path == "" {
		return wt
	}
	if !s.complete {
		wt.Shared = true
		return wt
	}
	// Scan every matching dir before deciding, and rank the note rather than
	// taking whichever claimant Go's map iteration yields first — a root held by
	// both a peer agent and a daemon-owned process must not report a different
	// reason run to run.
	for claimDir, claimants := range s.dirClaims {
		if !dirContains(wt.Path, claimDir) {
			continue
		}
		for claimant := range claimants {
			if excluding[claimant] {
				continue
			}
			wt.Shared = true
			wt.SharedNote = strongerSharedNote(wt.SharedNote, claimant)
		}
	}
	if wt.Shared {
		return wt
	}
	return wt
}

// cleanClaimDir normalises a stored directory for containment comparisons.
// EvalSymlinks is best-effort: startup roots can already be missing after an
// incident, in which case the lexical absolute path is still the only useful
// identity available to the repair and cleanup guards.
func cleanClaimDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	dir = filepath.Clean(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = filepath.Clean(real)
	}
	return dir
}

// dirContains reports whether deleting root would delete dir too. filepath.Rel
// avoids prefix traps such as /repo-agent matching /repo-agent-2.
func dirContains(root, dir string) bool {
	root, dir = cleanClaimDir(root), cleanClaimDir(dir)
	if root == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// compareSessionLaunchRecency compares rows that share a tmux name. The pane's
// actual owner is the newest launch, not necessarily the newest status or the
// only non-exited row. Returns -1 / 0 / 1 for older / tied / newer.
func compareSessionLaunchRecency(candidate, current *db.SessionRow) int {
	switch {
	case candidate.CreatedAt.After(current.CreatedAt):
		return 1
	case candidate.CreatedAt.Before(current.CreatedAt):
		return -1
	case candidate.UpdatedAt.After(current.UpdatedAt):
		return 1
	case candidate.UpdatedAt.Before(current.UpdatedAt):
		return -1
	default:
		return 0
	}
}

// dashboardAgentWorktree answers GET /api/agents/{conv}/worktree —
// the delete-agent modal reads this to decide whether to show, and
// enable, its "delete worktree" checkbox. shared/removable are
// computed against every OTHER agent, so a worktree another agent
// still works in comes back removable=false.
func dashboardAgentWorktree(w http.ResponseWriter, r *http.Request, convSelector string) {
	started := time.Now()
	convID := convSelector
	if res, _, err := agentwire.ResolveSelector(convSelector); err == nil {
		convID = res.ConvID
	} else if !clcommon.IsValidUUID(convSelector) {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
		return
	}
	selectorDuration := time.Since(started)
	excluding := map[string]bool{convID: true}
	if r.URL.Query().Get("retire") == "1" {
		// Retirement with worktree cleanup also shuts down this agent's managed
		// OpenCode server before removal. It is part of the target, not a peer
		// sharing the worktree, so do not disable the retire option for it.
		excluding[openCodeRuntimeClaimant(convID)] = true
	}
	claimStarted := time.Now()
	snap := captureAgentWorktreeClaims()
	claimDuration := time.Since(claimStarted)
	inspectStarted := time.Now()
	wt := snap.resolve(convID, excluding)
	inspectDuration := time.Since(inspectStarted)
	w.Header().Set("Server-Timing", fmt.Sprintf(
		"selector;dur=%.1f, sessions;dur=%.1f, agents;dur=%.1f, tmux;dur=%.1f, claims;dur=%.1f, runtimes;dur=%.1f, inspect;dur=%.1f",
		durationMillis(selectorDuration), durationMillis(snap.timing.sessions),
		durationMillis(snap.timing.agents), durationMillis(snap.timing.tmux),
		durationMillis(snap.timing.claims), durationMillis(snap.timing.runtimes),
		durationMillis(inspectDuration),
	))
	if total := time.Since(started); total >= 250*time.Millisecond {
		slog.Info("slow agent worktree probe",
			"conv", convID, "duration", total,
			"claim_discovery", claimDuration, "target_inspection", inspectDuration,
			"active_claim_dirs", len(snap.dirClaims))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind":      wt.Kind,
		"path":      wt.Path,
		"branch":    wt.Branch,
		"shared":    wt.Shared,
		"removable": wt.Removable(),
	})
}

func durationMillis(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

// applyWorktreeCleanup removes wt's worktree when the human asked for
// it (requested) and it is safe to do so. It returns a short note for
// the deletion's outcome detail and never returns an error — a
// worktree-removal failure is reported in the note, never propagated,
// so it can't undo or block the agent deletion that already happened.
func applyWorktreeCleanup(wt agentWorktreeView, requested bool) string {
	if !requested {
		return ""
	}
	switch {
	case wt.Kind == "none":
		return "" // no worktree — nothing to report
	case wt.Kind == "main":
		return "worktree kept (main repo)"
	case wt.Shared:
		return sharedKeptNote(wt.SharedNote)
	}
	if _, err := os.Lstat(wt.Path); err == nil || wt.RepoRoot != "" {
		if kept := worktreeNotAsSeen(wt); kept != "" {
			return kept
		}
	}
	// Agent deletion deliberately opens a gap between its request-time claim
	// snapshot and filesystem removal. Re-read ownership at the destructive
	// boundary so an agent that launched or moved into this root during that
	// gap cannot have its cwd removed from underneath it.
	snap := captureAgentWorktreeClaims()
	if !snap.complete {
		return "worktree kept — could not confirm current worktree ownership"
	}
	for claimDir, claimants := range snap.dirClaims {
		if !dirContains(wt.Path, claimDir) {
			continue
		}
		note := ""
		for claimant := range claimants {
			note = strongerSharedNote(note, claimant)
		}
		return sharedKeptNote(note)
	}
	var removed bool
	var err error
	if wt.RepoRoot != "" {
		removed, _, _, err = removeRegisteredWorktreeFn(
			wt.RepoRoot, wt.Path, false, !wt.Unsure,
		)
	} else {
		removed, err = removeWorktreeFn(wt.Path, !wt.Unsure)
	}
	switch {
	case err != nil:
		return "worktree removal failed: " + err.Error()
	case removed:
		return "worktree removed"
	default:
		return worktreeNotRemoved(wt)
	}
}

// applyRetireWorktreeCleanup is the retire-flow sibling of
// applyWorktreeCleanup: it removes wt's worktree AND force-deletes its
// local branch when that branch holds nothing unmerged (main/master are
// always kept — worktree.go's protected-branch guard). A plain delete
// keeps the branch. wt.KeepBranch opts back out of the branch
// half for a caller that removes the directory but must not destroy
// commits — see its field comment.
//
// Same safety rules and never-errors contract as applyWorktreeCleanup:
// a removal failure is reported in the returned note, never propagated,
// so it can't undo the retire that already happened. The caller decides
// WHEN to run this — for a live agent it is deferred until the pane
// exits (see scheduleRetireWorktreeCleanup), since the agent's cwd is
// the worktree being removed.
//
// ok reports whether the cleanup succeeded (or had nothing to do): it is
// false when the git removal errored, or git knew no worktree there. The deferred path
// uses it to decide whether to bother the human — a successful delete is
// silent, a failure is surfaced.
func applyRetireWorktreeCleanup(wt agentWorktreeView, requested bool) (note string, ok bool) {
	if !requested {
		return "", true
	}
	switch {
	case wt.Kind == "none":
		return "", true // no worktree — nothing to report
	case wt.Kind == "main":
		return "worktree kept (main repo)", true
	case wt.Shared:
		return sharedKeptNote(wt.SharedNote), true
	}
	var removed, branchDeleted bool
	var err error
	deleteBranch := !wt.KeepBranch
	// An unconditional delete never takes unmerged work with it: a branch
	// with commits no trunk reaches, or one we cannot check, is kept and
	// only the worktree directory goes. (A BranchTip caller has already
	// proven the tip landed.)
	keptWhy := ""
	if deleteBranch && wt.BranchTip == "" && wt.Branch != "" && !worktree.IsProtectedBranch(wt.Branch) {
		dir := wt.RepoRoot
		if dir == "" {
			dir = wt.Path
		}
		switch n, uerr := unmergedCommitsFn(dir, wt.Branch); {
		case uerr != nil:
			deleteBranch, keptWhy = false, "could not confirm it is merged"
		case n > 0:
			deleteBranch, keptWhy = false, fmt.Sprintf("%d unmerged commit%s", n, pluralSuffix(n))
		}
	}
	switch {
	case deleteBranch && wt.BranchTip != "":
		// One call covers both removal shapes: its anchor argument is
		// wt.RepoRoot, which is exactly the "" / surviving-checkout split the
		// two branches below make.
		removed, branchDeleted, wt.Branch, err = removeWorktreeAtFn(
			wt.RepoRoot, wt.Path, wt.Branch, wt.BranchTip, !wt.Unsure,
		)
	case wt.RepoRoot != "":
		removed, branchDeleted, wt.Branch, err = removeRegisteredWorktreeFn(
			wt.RepoRoot, wt.Path, deleteBranch, !wt.Unsure,
		)
	default:
		// An empty branch is how removeWorktreeBranchFn is told to keep it,
		// which is also the detached-HEAD case: nothing to delete either way.
		branch := wt.Branch
		if !deleteBranch {
			branch = ""
		}
		removed, branchDeleted, err = removeWorktreeBranchFn(wt.Path, branch, !wt.Unsure)
	}
	switch {
	case err != nil:
		if wt.AskedBy != "" {
			return "worktree kept: " + withoutGitsWords(wt.AskedBy, "remove the worktree "+wt.Path, err), false
		}
		return "worktree removal failed: " + err.Error(), false
	case removed && branchDeleted:
		return "worktree + branch " + wt.Branch + " removed", true
	case removed && keptWhy != "":
		return retireBranchKeptPrefix + wt.Branch + " kept: " + keptWhy + ")", true
	case removed && wt.Branch != "" && !worktree.IsProtectedBranch(wt.Branch):
		// Removed the dir but the branch survived (already gone, or git
		// refused) — say so rather than implying a clean sweep.
		return "worktree removed (branch " + wt.Branch + " kept)", true
	case removed:
		return "worktree removed", true
	default:
		note := worktreeNotRemoved(wt)
		return note, note == worktreeGone
	}
}

const worktreeGone = "worktree already gone"

// worktreeNotRemoved is for when git knows no worktree there.
func worktreeNotRemoved(wt agentWorktreeView) string {
	if _, err := os.Lstat(wt.Path); os.IsNotExist(err) {
		return worktreeGone
	}
	return "worktree kept: " + wt.Path + " isn't registered in its repository"
}

// retireBranchKeptPrefix starts the note for a retire that removed the
// worktree but kept its unmerged branch. The deferred path, whose toast fired
// long before, tells the human about it.
const retireBranchKeptPrefix = "worktree removed (branch "

// retireBranchLabel names a branch for a human-facing note, including the
// detached-HEAD case where there is no branch to name.
func retireBranchLabel(branch string) string {
	if branch == "" {
		return "(detached HEAD)"
	}
	return branch
}

// retireWorktreeDrift reports why the identity confirmed for removal no longer
// permits it, or "" when removal may proceed.
//
// The retire request validates its caller's frozen precondition, but the common
// path then soft-exits the pane and removes only once it dies — deliberately
// opening a seconds-long gap. In that window a command already running in the
// pane can switch the checkout to another branch, and another agent can claim
// the directory. Removal is `--force` and deletes the branch with it, so the
// boundary re-confirms the exact frozen identity against the world as it is now
// rather than trusting the request-time snapshot. Anything unexpected — a moved
// branch, a vanished or re-kinded worktree, a new claimant, or an ownership
// snapshot we could not complete — fails closed and keeps the worktree.
func retireWorktreeDrift(convID string, wt agentWorktreeView) string {
	if kept := worktreeNotAsSeen(wt); kept != "" {
		return kept
	}
	// The retiring target is no longer a claimant by this point (retired, and
	// on the deferred path its pane has exited), so anyone else holding the
	// root is a live claimant whose cwd this must not remove.
	snap := captureAgentWorktreeClaims()
	if !snap.complete {
		return "worktree kept — could not confirm current worktree ownership"
	}
	blocked := false
	note := ""
	for claimDir, claimants := range snap.dirClaims {
		if !dirContains(wt.Path, claimDir) {
			continue
		}
		for claimant := range claimants {
			if claimant == convID {
				continue
			}
			blocked = true
			note = strongerSharedNote(note, claimant)
		}
	}
	if blocked {
		return sharedKeptNote(note)
	}
	return ""
}

// worktreeNotAsSeen says why wt isn't to be removed: it's no longer the very
// worktree that was looked at. Whoever asks for a removal, this comes before.
//
// Before git is asked, the repository's files have to be its own, if the agent was
// in a sandbox: it's the one that wrote there.
func worktreeNotAsSeen(wt agentWorktreeView) string {
	if kept := worktreeOfOthers(wt); kept != "" {
		return kept
	}
	st := inspectWorktreeFn(wt.Path)
	if st.Kind == "none" && wt.RepoRoot != "" {
		if wts, err := listWorktreesInFn(wt.RepoRoot); err == nil {
			for _, registered := range wts {
				if registered.Path == wt.Path {
					kind := "linked"
					if registered.IsMain {
						kind = "main"
					}
					st = worktree.WorktreeStatus{
						Root: registered.Path, Branch: registered.Branch, Kind: kind,
						Identity: worktree.IdentityOf(registered.Path),
					}
					break
				}
			}
		}
	}
	switch {
	case st.Root != wt.Path || st.Kind != "linked":
		return "worktree kept — " + wt.Path +
			" is no longer the confirmed linked worktree"
	case !st.Identity.Same(wt.Identity):
		return "worktree kept — " + wt.Path + " is another folder than the one that was confirmed"
	case st.Branch != wt.Branch:
		return "worktree kept — " + wt.Path + " moved to branch " +
			retireBranchLabel(st.Branch) + " since confirmation (confirmed " +
			retireBranchLabel(wt.Branch) + ")"
	}
	return ""
}

func worktreeOfOthers(wt agentWorktreeView) string {
	if !wt.Sandboxed {
		return ""
	}
	root := wt.Path
	if _, err := os.Lstat(root); err != nil {
		root = wt.RepoRoot
	}
	if root == "" {
		return "" // it's gone, and no repository is asked
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitProxyProbeTimeout)
	defer cancel()
	if _, _, fault := othersFilesFn(ctx, root); fault != nil {
		return "worktree kept, remove " + wt.Path + " by hand: " + fault.Msg
	}
	return ""
}

// retireWorktreePlan is the synchronous descriptor the retire handler
// returns for a requested worktree cleanup. Because the removal must
// wait until the agent's pane exits (its cwd is the worktree), the HTTP
// response often reports a *plan* ("scheduled"), not a finished result.
type retireWorktreePlan struct {
	// Action is one of: "none" (no worktree), "kept" (main/shared/still-
	// running), "removed" (done inline — agent was already offline), or
	// "scheduled" (removal deferred until the soft-stopped pane exits).
	Action string `json:"action"`
	Detail string `json:"detail"`
}

// scheduleRetireWorktreeCleanup arranges the worktree+branch removal the
// retire ?delete_worktree option asked for, honouring the hard rule
// that it must run AFTER the agent's process exits — the agent's cwd is
// the very worktree being removed.
//
//   - No removable worktree (none / main / shared) → reported kept now.
//   - Agent already offline → removed inline, synchronously.
//   - Agent soft-stopped this retire (shutdownRequested) → deferred to a
//     background goroutine that waits up to retireWorktreeExitGrace for
//     the pane to die, then removes. An agent that never exits keeps its
//     worktree (logged).
//   - Agent still live and shutdown was declined → kept; we never yank a
//     worktree out from under a running agent.
//
// wt must be resolved by the caller BEFORE any shutdown is issued (the
// shared-worktree check reads sibling sessions, and the agent's recorded
// location must still be intact).
func scheduleRetireWorktreeCleanup(convID string, wt agentWorktreeView, shutdownRequested bool) retireWorktreePlan {
	switch {
	case wt.Kind == "none" || wt.Path == "":
		return retireWorktreePlan{Action: "none", Detail: "no worktree"}
	case wt.Kind == "main":
		return retireWorktreePlan{Action: "kept", Detail: "worktree kept (main repo)"}
	case wt.Shared:
		return retireWorktreePlan{Action: "kept", Detail: sharedKeptNote(wt.SharedNote)}
	}

	// Already offline → safe to remove right now, inline. The outcome
	// (success or failure) rides back in the HTTP response and toast, so
	// the inline path needs no separate human-message notice.
	if pickAliveSession(convID) == nil {
		if shutdownRequested {
			if kept := stopRetiringOpenCodeRuntime(convID); kept != "" {
				return retireWorktreePlan{Action: "kept", Detail: kept}
			}
		}
		if drift := retireWorktreeDrift(convID, wt); drift != "" {
			return retireWorktreePlan{Action: "kept", Detail: drift}
		}
		note, ok := applyRetireWorktreeCleanup(wt, true)
		if !ok {
			return retireWorktreePlan{Action: "kept", Detail: note}
		}
		return retireWorktreePlan{Action: "removed", Detail: note}
	}

	// Still alive but the human declined shutdown — leave the worktree
	// alone; removing it under a running agent is exactly what the
	// "after the agent exits" rule forbids.
	if !shutdownRequested {
		return retireWorktreePlan{Action: "kept",
			Detail: "worktree kept — session still running (retire without shutdown)"}
	}

	// Shutdown was requested: a /exit is in flight. Wait for the pane to
	// die, then remove. Background so the HTTP response returns now. The
	// HTTP response (and toast) already fired with the optimistic
	// "will be removed after the agent exits", so the human is told again
	// ONLY when that promise is NOT kept — the git removal failed, or the
	// agent never exited so the worktree is still there. A clean delete
	// matches the toast and stays silent (no Messages-tab noise).
	title := agentwire.FreshTitle(convID)
	wt.AskedBy = "" // what follows is told to the operator
	goBackground(func() {
		if waitForConvOffline(convID, retireWorktreeExitGrace) {
			if kept := stopRetiringOpenCodeRuntime(convID); kept != "" {
				slog.Warn("retire: worktree kept — OpenCode runtime did not stop",
					"conv", convID, "path", wt.Path, "detail", kept)
				postRetireWorktreeNotice(title, "Retire worktree kept", kept)
				return
			}
			// The pane has exited, but the world moved on while it did. The
			// promise in the toast is only safe to keep if the identity that
			// was confirmed still describes this directory.
			if drift := retireWorktreeDrift(convID, wt); drift != "" {
				slog.Warn("retire: worktree kept — identity drifted before removal",
					"conv", convID, "path", wt.Path, "detail", drift)
				postRetireWorktreeNotice(title, "Retire worktree kept", drift)
				return
			}
			note, ok := applyRetireWorktreeCleanup(wt, true)
			slog.Info("retire: worktree cleanup after exit", "conv", convID, "detail", note, "ok", ok)
			switch {
			case !ok:
				postRetireWorktreeNotice(title, "Retire worktree cleanup failed", note)
			case strings.HasPrefix(note, retireBranchKeptPrefix) && strings.Contains(note, " kept: "):
				// The toast could not know the branch had unmerged work.
				postRetireWorktreeNotice(title, "Retire kept an unmerged branch", note)
			}
		} else {
			note := "worktree kept — agent did not exit within " + retireWorktreeExitGrace.String() +
				"; remove " + wt.Path + " manually"
			slog.Warn("retire: worktree kept — agent did not exit within grace",
				"conv", convID, "path", wt.Path, "grace", retireWorktreeExitGrace)
			postRetireWorktreeNotice(title, "Retire worktree kept", note)
		}
	})
	detail := "worktree will be removed after the agent exits, with its branch if it is merged (an unmerged branch is kept)"
	if wt.KeepBranch {
		detail = "worktree will be removed after the agent exits (branch " +
			retireBranchLabel(wt.Branch) + " kept)"
	}
	return retireWorktreePlan{Action: "scheduled", Detail: detail}
}

// stopRetiringOpenCodeRuntime releases the daemon-owned server belonging to an
// OpenCode conversation. Callers invoke it only after the attached pane is
// offline, so cleanup never pulls the control plane out from under a live agent.
func stopRetiringOpenCodeRuntime(convID string) string {
	runtime, err := db.GetOpenCodeRuntimeByConvID(convID)
	if err != nil {
		return "worktree kept — could not inspect the managed OpenCode server: " + err.Error()
	}
	if runtime == nil {
		return ""
	}
	if err := stopOpenCodeRuntime(runtime.SessionID); err != nil {
		return "worktree kept — could not stop the managed OpenCode server: " + err.Error()
	}
	return ""
}

// postRetireWorktreeNotice records a FAILED deferred retire worktree
// cleanup in the dashboard Messages tab. The deferred path fires its
// optimistic toast ("will be removed after the agent exits") long before
// the removal runs, so when it does NOT succeed — the git removal
// errored, or the agent never exited and the worktree is still there —
// the human needs a signal that the promise wasn't kept; the daemon log
// alone is invisible. A successful delete matches the toast and is never
// posted here. Best-effort: a failed insert is logged, never bubbled.
func postRetireWorktreeNotice(agentTitle, subject, detail string) {
	body := detail
	if agentTitle != "" && agentTitle != agentwire.UnknownTitle {
		body = agentTitle + ": " + detail
	}
	if _, err := db.InsertHumanMessage(&db.HumanMessage{
		FromTitle: "retire cleanup",
		Subject:   subject,
		Body:      body,
	}); err != nil {
		slog.Warn("retire: failed to post worktree cleanup notice", "error", err)
	}
}

// resolveRetireWorktree resolves the worktree view the retire cleanup
// acts on, including the shared-with-another-agent check. Split out so
// the handler can resolve it BEFORE issuing the shutdown that the
// deferred removal then waits on.
func resolveRetireWorktree(convID string) agentWorktreeView {
	return captureAgentWorktreeClaims().resolve(convID, map[string]bool{
		convID:                          true,
		openCodeRuntimeClaimant(convID): true,
	})
}
