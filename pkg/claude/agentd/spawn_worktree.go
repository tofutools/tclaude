package agentd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

// spawn_worktree.go creates the worktree behind `tclaude agent spawn
// --worktree <branch>` (and the task-force deploy that shares the flag).
//
// Why the daemon and not the caller: the checkout is privileged
// host-level setup performed on the NEW agent's behalf, exactly like the
// session launch that follows it. Run as a subprocess of a sandboxed
// caller instead, it is subject to that caller's filesystem
// restrictions, so a repo tracking even one file under a write-denied
// path (a .claude/commands/ entry, say) fails the checkout half-way and
// takes the whole spawn down with it — for a directory the caller never
// reads or writes. Here the caller's own restrictions are simply not
// part of the operation.
//
// What replaces them is the dir write-proof (spawn_dir_proof.go): an
// AGENT caller must prove it can itself write in the repo before the
// daemon creates a worktree of it. It does not prove the directory the
// worktree is created in: that is the folder holding the repo (often
// ~/src, full of unrelated repositories), which a sandboxed agent is
// deliberately not granted, and the daemon only ever creates the worktree
// at its fixed, repo-derived sibling path. A later spawn into that
// worktree is vouched for by the daemon (daemonPreparedWorktreeDirs).
// This drops the incidental dependency on which nested paths the
// caller's sandbox happens to deny. The
// human operator is the trust root here as everywhere else and passes
// straight through.
//
// This is the agent-reachable sibling of two existing surfaces that
// already resolve worktrees daemon-side: the dashboard's /api/worktrees
// picker and the terminal console's human-only /v1/worktrees
// (tui_worktree.go). The git operations themselves live in the worktree
// package, the single source of truth shared with `tclaude worktree`.

const (
	// worktreePreparePath resolves "the worktree on this branch" into a
	// directory, creating it when it does not exist yet.
	worktreePreparePath = "/v1/worktrees/prepare"

	// worktreeDiscardPath takes back a worktree prepare created, for a
	// caller whose spawn then failed.
	worktreeDiscardPath = "/v1/worktrees/discard"

	// preparedWorktreeTTL bounds how long a discard token stays usable.
	// Long enough to outlive the spawn it was prepared for (including a
	// conv-id poll that runs to its timeout), short enough that a caller
	// that never comes back is forgotten.
	preparedWorktreeTTL = 30 * time.Minute

	// maxPreparedWorktreesPerCaller caps the registry PER CALLER, so a
	// caller looping on prepare cannot grow it without bound and — the
	// reason it is per caller rather than global — cannot evict another
	// agent's discard token and strand that agent's cleanup. Minting past
	// the cap evicts the caller's own oldest entry. An evicted worktree is
	// not removed; it is only no longer addressable by token, exactly like
	// an expired one.
	maxPreparedWorktreesPerCaller = 16
)

// preparedWorktree records a worktree this daemon created for a spawn,
// so the caller can hand it back if the spawn fails. branchCreated
// distinguishes a branch we cut for it — which the discard deletes, so a
// retry cuts a fresh one from the requested base — from one that already
// existed and must outlive the teardown.
//
// The registry is in memory: a daemon restart between prepare and a
// failed spawn forgets the token, and the worktree survives as an
// orphan the operator prunes like any other. Persisting it would trade
// that rare case for a durable record of paths to delete, which is the
// worse thing to get wrong.
type preparedWorktree struct {
	caller       string // conv-id, or "" for the human
	group        string
	path         string
	resolvedPath string            // path, symlink-resolved at creation
	identity     worktree.Identity // of the folder that was made, if resolvedPath is there
	// resolvedGitDir is the worktree's own Git admin dir
	// (<common>/worktrees/<name>), symlink-resolved at creation. A launch in
	// the worktree is granted it, and it did not exist before the daemon
	// created it, so it is vouched for alongside the worktree.
	resolvedGitDir string
	branch         string
	branchCreated  bool
	expires        time.Time
}

var (
	preparedWorktreesMu sync.Mutex
	preparedWorktrees   = map[string]preparedWorktree{}

	// prepareWorktreeMu serializes the create half of prepare — see the
	// call site for why the branch snapshot and the checkout must not
	// interleave with another prepare's. One for each repository, by its
	// root: what one names must not keep the others waiting.
	prepareWorktreeMu sync.Map
)

// registerPreparedWorktree stores wt under a fresh single-use token and
// returns it. "" on the crypto/rand failure path — the worktree is still
// created and returned, it just cannot be discarded by token.
func registerPreparedWorktree(wt preparedWorktree) string {
	token := newDirWriteProofToken()
	if token == "" {
		return ""
	}
	wt.expires = time.Now().Add(preparedWorktreeTTL)

	preparedWorktreesMu.Lock()
	defer preparedWorktreesMu.Unlock()
	purgeExpiredPreparedWorktreesLocked()
	oldest, mine := "", 0
	for tok, entry := range preparedWorktrees {
		if entry.caller != wt.caller {
			continue
		}
		mine++
		if oldest == "" || entry.expires.Before(preparedWorktrees[oldest].expires) {
			oldest = tok
		}
	}
	if mine >= maxPreparedWorktreesPerCaller {
		delete(preparedWorktrees, oldest)
	}
	preparedWorktrees[token] = wt
	return token
}

// restorePreparedWorktree puts a consumed entry back under its own
// token. Used when the teardown it was consumed for failed: the
// worktree is still there, so the caller (or the operator, retrying)
// must still be able to address it.
func restorePreparedWorktree(token string, wt preparedWorktree) {
	preparedWorktreesMu.Lock()
	defer preparedWorktreesMu.Unlock()
	preparedWorktrees[token] = wt
}

// takePreparedWorktree consumes the entry token addresses, if it exists,
// has not expired, and belongs to caller. Single-use: a token is spent
// whether or not the teardown that follows succeeds, so a retry loop
// cannot re-enter the removal path with the same token.
func takePreparedWorktree(token, caller string) (preparedWorktree, bool) {
	preparedWorktreesMu.Lock()
	defer preparedWorktreesMu.Unlock()
	purgeExpiredPreparedWorktreesLocked()
	entry, ok := preparedWorktrees[token]
	if !ok || entry.caller != caller {
		return preparedWorktree{}, false
	}
	delete(preparedWorktrees, token)
	return entry, true
}

func peekPreparedWorktree(token string) (preparedWorktree, bool) {
	preparedWorktreesMu.Lock()
	defer preparedWorktreesMu.Unlock()
	purgeExpiredPreparedWorktreesLocked()
	entry, ok := preparedWorktrees[token]
	return entry, ok
}

// daemonPreparedWorktreeDirs returns the members of dirs (symlink-resolved)
// that are worktrees this daemon created for caller and still has registered,
// or those worktrees' own Git admin dirs.
// The dir write-proof treats them as proved: the caller proved the repository
// to get them, and the daemon created the directory itself. Only a worktree
// the daemon CREATED qualifies — a reused one, or one merely registered in a
// repository the caller can write, could point anywhere.
func daemonPreparedWorktreeDirs(caller string, dirs []string) []string {
	if caller == "" || len(dirs) == 0 {
		return nil
	}
	preparedWorktreesMu.Lock()
	defer preparedWorktreesMu.Unlock()
	purgeExpiredPreparedWorktreesLocked()
	var out []string
	for _, entry := range preparedWorktrees {
		if entry.caller != caller || entry.resolvedPath == "" {
			continue
		}
		for _, dir := range []string{entry.resolvedPath, entry.resolvedGitDir} {
			if dir != "" && slices.Contains(dirs, dir) && !slices.Contains(out, dir) {
				out = append(out, dir)
			}
		}
	}
	return out
}

func requireSpawnWorktreePermission(w http.ResponseWriter, r *http.Request, group string) (string, bool) {
	group = strings.TrimSpace(group)
	ctx := ActionContext{Group: group}
	if group != "" {
		g, err := db.GetAgentGroupByName(group)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", "look up spawn group: "+err.Error())
			return "", false
		}
		if g != nil && !g.IsArchived() {
			// The worktree is the launch-directory half of the spawn that
			// follows, so it has to describe the same sandbox_profile the spawn
			// gate will. A prepare request names no profile of its own, which
			// leaves the inherited assignment as the value — without it a grant
			// scoped to the group's own default is refused here and then admitted
			// one call later, so `spawn --worktree` fails at step one.
			ctx.SandboxProfile = ambientSandboxProfileName(g)
			return requireGroupPermission(w, r, PermGroupsMembersSpawn, g, ctx)
		}
	}
	return requirePermission(w, r, PermGroupsMembersSpawn, ctx)
}

func purgeExpiredPreparedWorktreesLocked() {
	now := time.Now()
	for tok, entry := range preparedWorktrees {
		if now.After(entry.expires) {
			delete(preparedWorktrees, tok)
		}
	}
}

// For tests: between a caller's proof and what follows it, and between making the
// worktree and vouching for it.
var afterRepoProof, afterWorktreeAdded func()

// handleWorktreePrepare answers POST /v1/worktrees/prepare.
//
// Gated on groups.members.spawn — the worktree is the launch-directory half of
// a spawn the caller is about to make. The request carries that target group so
// the central permission resolver can apply the same group-scoped grant or
// ownership source as the spawn itself. It must not accept the old, overbroad
// "owns any group" shortcut.
func handleWorktreePrepare(w http.ResponseWriter, r *http.Request) {
	var body agentwire.WorktreePrepareRequest
	if err := decodeKeepingBody(w, r, maxApprovalRestoreBody, &body); err != nil {
		writeError(w, http.StatusBadRequest, "json", err.Error())
		return
	}
	caller, ok := requireSpawnWorktreePermission(w, r, body.Group)
	if !ok {
		return
	}
	branch := strings.TrimSpace(body.Branch)
	if err := validateTUIWorktreeBranch(branch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	// The base reaches `git worktree add … <base>` positionally too, so
	// it passes the same refname gate as the branch itself.
	base := strings.TrimSpace(body.Base)
	if base != "" {
		if err := validateTUIWorktreeBranch(base); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "base branch: "+err.Error())
			return
		}
	}
	launchDir := blankSpawnLaunchDir(body.Group, body.CallerCwd)
	root, status, err := spawnWorktreeRepoRoot(cmp.Or(strings.TrimSpace(body.Repo), launchDir))
	if err != nil {
		writeError(w, status, "invalid_worktree", err.Error())
		return
	}

	// Reuse an existing worktree already checked out on this branch —
	// the equivalent of picking it from the dashboard's list. No proof
	// is needed to be told a path that already exists; the spawn that
	// follows proves the launch dir itself.
	//
	// Note what the lookup above and this scan do concede: they answer
	// "does this path exist, is it inside a repo, what is checked out
	// there" for a path the caller named, and they answer it as the
	// daemon rather than inside the caller's sandbox. That is a read
	// capability an agent did not have while the resolution ran
	// in-process. It is accepted deliberately — the answer is a path the
	// caller must still pass the spawn's own write-proof to use — but it
	// is a capability, not nothing, so keep the failure messages to what
	// a caller needs to fix its own request.
	if caller != "" {
		if fault := requireOwnRepository(r.Context(), caller, root); fault != nil {
			writeProxyFault(w, fault)
			return
		}
	}
	wts, err := worktree.ListWorktreesIn(root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "worktree",
			withoutGitsWords(caller, "list worktrees in "+root, err))
		return
	}
	for _, wt := range wts {
		if wt.Branch == branch {
			writeJSON(w, http.StatusOK, agentwire.WorktreePrepareResponse{Path: wt.Path, Branch: branch, LaunchDir: launchDir})
			return
		}
	}

	// None yet, so this request creates one. An agent caller proves the
	// repo (which `git worktree add` writes registration data into). It does
	// NOT prove the parent directory the default `../<repo>-<branch>` path
	// lands in: that is typically a folder of unrelated repositories (~/src)
	// which a sandboxed agent is deliberately not granted. Creating the
	// sibling is privileged setup the daemon does on the caller's behalf, and
	// only at that fixed, repo-derived location. A later spawn into the new
	// worktree is vouched for by the daemon (daemonPreparedWorktreeDirs).
	var proofToken string
	var proofDirs, borrow []string
	if caller != "" {
		if borrow, ok = requireRepositoryRead(w, r, caller, body.WriteProofToken, root); !ok {
			return
		}
		dirs := []string{root}
		resolved, proofOK := requireDirWriteProof(w, r, caller, body.WriteProofToken, dirs)
		if !proofOK || !borrowShown(w, resolved != nil, borrow) {
			return
		}
		if resolved != nil {
			proofToken = strings.TrimSpace(body.WriteProofToken)
			if v := resolved[root]; v != "" {
				root = v
			}
			for _, raw := range dirs {
				proofDirs = appendUniqueDirs(proofDirs, resolved[raw])
			}
		}
	}
	defer cleanupDirWriteProofMarkers(proofToken, proofDirs)

	// Serialize creation so two concurrent prepares for the same new
	// branch cannot interleave the branch-existed snapshot below with
	// each other's `git worktree add`: the loser would otherwise see a
	// branch that appeared since it looked and roll back the WINNER's
	// branch.
	lock, _ := prepareWorktreeMu.LoadOrStore(root, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	if afterRepoProof != nil {
		afterRepoProof()
	}
	// From here on root has to be the very repository that was proved.
	branchExisted := worktree.BranchExistsIn(root, branch)
	added, addErr := worktree.AddWorktreeAt(root, branch, base, "", borrow, fetchedFor(borrow))
	if addErr != nil {
		// `git worktree add -b` creates the branch ref before it
		// populates the checkout, so a checkout that fails half-way
		// leaves the branch behind while the directory rolls back. Left
		// there, the next attempt takes the reuse-an-existing-branch
		// path and silently ignores the base it was asked to cut from —
		// handing the agent a tree without the code its brief assumes.
		// Roll the branch back with the checkout.
		if !branchExisted && worktree.BranchExistsIn(root, branch) {
			if _, delErr := worktree.DeleteBranchAt(root, branch); delErr != nil {
				slog.Warn("worktree prepare: could not roll back the branch a failed checkout left behind",
					"repo", root, "branch", branch, "error", delErr)
			}
		}
		writeError(w, http.StatusBadRequest, "worktree", addErr.Error())
		return
	}
	warnNoUpstream(root, branch, added)
	path := added.Path
	if afterWorktreeAdded != nil {
		afterWorktreeAdded()
	}
	// root has no links in it, so neither has a path beside it. One that leads
	// elsewhere by now isn't what was made here, and isn't vouched for.
	resolvedPath, _ := filepath.EvalSymlinks(path)
	var identity worktree.Identity
	if resolvedPath != path {
		resolvedPath = ""
	} else {
		identity = worktree.IdentityOf(path)
	}
	// The admin dir is vouched for only inside the proved repository: its .git
	// may be a gitfile pointing into another repository, whose metadata the
	// caller never proved.
	var resolvedGitDir string
	if gitDir, gerr := harness.GitDir(path); gerr == nil && gitDir != "" {
		if real, rerr := filepath.EvalSymlinks(gitDir); rerr == nil && pathWithin(real, root) {
			resolvedGitDir = real
		}
	}
	token := registerPreparedWorktree(preparedWorktree{
		caller: caller, group: strings.TrimSpace(body.Group), path: path, resolvedPath: resolvedPath, identity: identity,
		resolvedGitDir: resolvedGitDir, branch: branch, branchCreated: !branchExisted,
	})
	recordWorktreeMade(root, branch, path, caller)
	writeJSON(w, http.StatusOK, agentwire.WorktreePrepareResponse{
		Path: path, Branch: branch, Created: true, DiscardToken: token, LaunchDir: launchDir,
		GitOutcome: gitOutcomeFor(r, added),
	})
}

// handleWorktreeDiscard answers POST /v1/worktrees/discard: the spawn a
// worktree was prepared for failed, so take the worktree back down.
//
// Only a worktree THIS daemon prepared, addressed by the token it was
// prepared under and by the caller that prepared it, can be discarded —
// the endpoint removes a directory, so it deliberately cannot be pointed
// at an arbitrary path.
func handleWorktreeDiscard(w http.ResponseWriter, r *http.Request) {
	var body agentwire.WorktreeDiscardRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "json", err.Error())
		return
	}
	token := strings.TrimSpace(body.Token)
	if token == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a discard token is required")
		return
	}
	prepared, _ := peekPreparedWorktree(token)
	caller, ok := requireSpawnWorktreePermission(w, r, prepared.group)
	if !ok {
		return
	}
	entry, found := takePreparedWorktree(token, caller)
	if !found {
		writeError(w, http.StatusNotFound, "not_found",
			"no worktree is registered under that token — it may have expired, already been "+
				"discarded, or have been prepared by someone else")
		return
	}
	if _, err := os.Lstat(entry.path); err == nil && !entry.identity.Same(worktree.IdentityOf(entry.path)) {
		writeError(w, http.StatusConflict, "worktree_changed", "what is at "+entry.path+" isn't the worktree that was made there; it's kept")
		return
	}
	var removed, branchDeleted bool
	var err error
	if entry.branchCreated {
		removed, branchDeleted, err = worktree.RemoveLinkedWorktreeAndBranch(entry.path, entry.branch, true)
	} else {
		removed, err = worktree.RemoveLinkedWorktree(entry.path, true)
	}
	if err != nil {
		// The teardown failed, so the worktree is still there: put the
		// token back rather than spending it on a removal that did not
		// happen, and leave the caller (or the operator) able to retry.
		restorePreparedWorktree(token, entry)
		writeError(w, http.StatusInternalServerError, "worktree", withoutGitsWords(caller, "remove the worktree "+entry.path, err))
		return
	}
	forgetIfGone(entry.path)
	writeJSON(w, http.StatusOK, agentwire.WorktreeDiscardResponse{Removed: removed, BranchDeleted: branchDeleted})
}

// withoutGitsWords says that what failed. What git said about it is for the
// operator: it can repeat lines of the files that it read.
func withoutGitsWords(caller, what string, err error) string {
	if caller == "" {
		return what + ": " + err.Error()
	}
	slog.Warn("worktree: git failed for an agent", "agent", caller, "what", what, "error", err)
	return "could not " + what + "; the reason is in the daemon's log"
}

// blankSpawnLaunchDir is where a spawn with a blank cwd lands, the group's
// default before the caller's cwd, and so where a prepare naming no repo is cut.
func blankSpawnLaunchDir(group, callerCwd string) string {
	if g, err := db.GetAgentGroupByName(strings.TrimSpace(group)); err == nil && g != nil && g.DefaultCwd != "" {
		return g.DefaultCwd
	}
	return strings.TrimSpace(callerCwd)
}

// spawnWorktreeRepoRoot resolves any path inside the target repo up to
// its root. A blank repo falls back to the daemon's own working
// directory — where a spawn with no directory of its own would land.
// status is the HTTP code the failure deserves: anything the caller can
// fix by editing a field is a 400, a daemon-side read failure is a 500.
func spawnWorktreeRepoRoot(repo string) (root string, status int, err error) {
	dir, err := resolveSpawnCwd(repo)
	if err != nil {
		return "", http.StatusBadRequest, err
	}
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return "", http.StatusInternalServerError,
				fmt.Errorf("read the daemon's working directory: %w", err)
		}
	}
	root, err = worktree.RepoRootForPath(dir)
	if err != nil {
		return "", http.StatusBadRequest, fmt.Errorf("--worktree needs a git repo: %w", err)
	}
	return root, http.StatusOK, nil
}
