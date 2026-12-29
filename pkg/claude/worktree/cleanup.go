package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// cleanup.go is the worktree-removal half of agent cleanup. The
// dashboard's "delete agent" / "🧹 cleanup" flows offer to remove the
// git worktree a deleted agent was working in; these are the
// repo-anchored, non-interactive helpers that back that — siblings of
// AddWorktreeIn, kept apart from the chatty CLI runRemove.

// WorktreeStatus classifies a directory for worktree cleanup.
type WorktreeStatus struct {
	// Root is the git working-tree root containing the queried dir,
	// or "" when the dir isn't inside a git repo.
	Root string
	// Branch is the branch checked out at Root ("HEAD" when detached).
	Branch string
	// Kind is "none" (not in a git repo), "main" (the repo's primary
	// checkout — never removed by cleanup), or "linked" (a
	// `git worktree add` checkout, which cleanup may remove).
	Kind string
	// Identity is of the very folder that was looked at.
	Identity Identity
}

// InspectWorktree resolves the git worktree containing dir and
// classifies it. A dir that doesn't exist or isn't inside a git repo
// comes back Kind=="none". Main vs linked is decided by the hard git
// invariant that a linked worktree's `.git` is a gitlink *file* while
// the main worktree's is a *directory* — no extra git call needed.
//
// Its root is the nearest folder with a .git, from dir upwards. Git can name
// another one, by core.worktree: that isn't the one that dir is in, so there is
// none here to clean up.
func InspectWorktree(dir string) WorktreeStatus {
	if strings.TrimSpace(dir) == "" {
		return WorktreeStatus{Kind: "none"}
	}
	root, err := RepoRootForPath(dir)
	if err != nil {
		return WorktreeStatus{Kind: "none"}
	}
	if !isNearestRoot(root, dir) {
		return WorktreeStatus{Kind: "none"}
	}
	st := WorktreeStatus{Root: root, Kind: "main", Identity: IdentityOf(root)}
	if fi, serr := os.Stat(filepath.Join(root, ".git")); serr == nil && !fi.IsDir() {
		st.Kind = "linked"
	}
	if b, berr := gitIn(root, "rev-parse", "--abbrev-ref", "HEAD"); berr == nil {
		st.Branch = b
	}
	return st
}

// Identity tells a worktree's folder and its .git from others at the same path.
type Identity struct{ folder, link os.FileInfo }

// IdentityOf is of no folder when there is none at root.
func IdentityOf(root string) (id Identity) {
	id.folder, _ = os.Lstat(root)
	id.link, _ = os.Lstat(filepath.Join(root, ".git"))
	return id
}

// Same: both are of the same folder, or of none.
func (i Identity) Same(other Identity) bool {
	same := func(a, b os.FileInfo) bool {
		if a == nil || b == nil {
			return a == nil && b == nil
		}
		return os.SameFile(a, b)
	}
	return same(i.folder, other.folder) && same(i.link, other.link)
}

// Inode is the folder's, 0 when there is none.
func (i Identity) Inode() uint64 { return inodeOf(i.folder) }

// Written is when its .git was written last.
func (i Identity) Written() time.Time {
	if i.link == nil {
		return time.Time{}
	}
	return i.link.ModTime()
}

// String is the same for the same folder and .git, as long as the machine runs.
func (i Identity) String() string { return fmt.Sprintf("%d:%d", inodeOf(i.folder), inodeOf(i.link)) }

func inodeOf(info os.FileInfo) uint64 {
	if info == nil {
		return 0
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return stat.Ino
}

// isNearestRoot: root is the first folder with a .git, from dir upwards.
func isNearestRoot(root, dir string) bool {
	at, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	if at, err = filepath.Abs(at); err != nil {
		return false
	}
	for {
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			real, err := filepath.EvalSymlinks(root)
			return err == nil && real == at
		} else if !os.IsNotExist(err) || at == filepath.Dir(at) {
			return false
		}
		at = filepath.Dir(at)
	}
}

// RemoveLinkedWorktree removes the linked git worktree rooted at root.
//
// It is idempotent and never errors on an already-clean state:
//   - root whose directory is already gone → (false, nil); git prunes
//     the stale registration on its own gc.
//   - root that git no longer knows as a worktree → (false, nil).
//
// force removes the worktree even with uncommitted or untracked
// changes — the branch and its commits are left intact,
// only the working directory goes. The main worktree is refused: a
// non-nil error comes back rather than nuking the user's primary
// checkout.
func RemoveLinkedWorktree(root string, force bool) (bool, error) {
	removed, _, err := removeLinkedWorktree(root, "" /* keep branch */, "", force)
	return removed, err
}

// RemoveLinkedWorktreeAndBranch removes the linked worktree rooted at
// root AND force-deletes its local branch. It is the retire-time
// cleanup: where RemoveLinkedWorktree keeps the branch, retiring an
// agent wants its whole git footprint gone — working directory and the
// throwaway feature branch alike.
//
// Both steps are anchored at the repo's MAIN worktree (resolved once,
// before removal): a branch checked out in a worktree can't be deleted,
// and `git worktree remove` is unreliable run from inside the worktree
// being removed.
//
// The branch is deleted with `git branch -D` (force) — the team
// squash-merges via PRs, so a safe `-d` would refuse the common case
// and leave the branch behind. main/master are NEVER deleted (a
// defence-in-depth guard: the trunk must survive even if it is somehow
// the branch checked out in a linked worktree). The worktree directory
// is still removed in that case; only the branch is kept.
//
// Returns:
//   - removed: whether the worktree directory was removed (false when it
//     was already gone or git no longer knew it — the same idempotent
//     contract as RemoveLinkedWorktree).
//   - branchDeleted: whether the branch was deleted. False when the
//     worktree wasn't removed, the branch is empty / "HEAD" / protected,
//     or git reports it already gone.
//   - err: a real git failure on either step, or the main-worktree
//     refusal.
func RemoveLinkedWorktreeAndBranch(root, branch string, force bool) (removed, branchDeleted bool, err error) {
	return removeLinkedWorktree(root, branch, "", force)
}

// RemoveLinkedWorktreeAndBranchAt is the conditional form of the two removals
// above, for a caller that has PROVEN something about the branch and must not
// act on a branch that moved since.
//
// The branch is deleted with `git update-ref -d refs/heads/<branch> <expectTip>`
// — a compare-and-swap. Git refuses the delete when the ref no longer points at
// expectTip, and the refusal is reported as a kept branch rather than an error.
// Reading the tip and then running `git branch -D` would be a different thing
// entirely: the window between the two is exactly where a branch that gained a
// commit gets destroyed anyway, and a branch carrying unpushed commits is the
// one loss in worktree cleanup that nothing can undo.
//
// anchorPath, when non-empty, is a surviving checkout of the same repository to
// run from, which also lets root already be absent (the out-of-band-deleted
// case RemoveLinkedWorktreeFrom serves). Empty resolves the repository's main
// worktree from root, like RemoveLinkedWorktreeAndBranch does.
//
// resolvedBranch is the branch Git reports for the worktree when anchorPath
// supplied it, and the caller's own branch otherwise — the same contract as the
// two functions this one generalises.
//
// A note on parity with `git branch -D`: update-ref removes the ref and its
// reflog but not a `branch.<name>.*` config section, so a branch that had an
// upstream configured leaves that section behind. It describes a branch that no
// longer exists and git ignores it; removing it by name is not safely
// expressible for a branch whose name contains a dot.
func RemoveLinkedWorktreeAndBranchAt(
	anchorPath, root, branch, expectTip string, force bool,
) (removed, branchDeleted bool, resolvedBranch string, err error) {
	if strings.TrimSpace(anchorPath) == "" {
		removed, branchDeleted, err = removeLinkedWorktree(root, branch, expectTip, force)
		return removed, branchDeleted, branch, err
	}
	return removeLinkedWorktreeFrom(anchorPath, root, true, expectTip, force)
}

// RemoveLinkedWorktreeFrom removes root while anchored at a surviving
// worktree of the same repo. Unlike RemoveLinkedWorktree, root itself need not
// exist: Git retains enough administrative state for `git worktree remove` to
// forget a worktree whose directory was deleted out-of-band.
//
// The current registration is re-read from repoPath before removal. This both
// refuses the main worktree and supplies the authoritative branch name. When
// deleteBranch is true, a non-detached, non-protected branch is force-deleted
// after its worktree registration is removed.
func RemoveLinkedWorktreeFrom(
	repoPath, root string,
	deleteBranch, force bool,
) (removed, branchDeleted bool, branch string, err error) {
	return removeLinkedWorktreeFrom(repoPath, root, deleteBranch, "", force)
}

func removeLinkedWorktreeFrom(
	repoPath, root string,
	deleteBranch bool, expectTip string, force bool,
) (removed, branchDeleted bool, branch string, err error) {
	repoPath = strings.TrimSpace(repoPath)
	root = strings.TrimSpace(root)
	if repoPath == "" || root == "" {
		return false, false, "", nil
	}
	wts, listErr := ListWorktreesIn(repoPath)
	if listErr != nil {
		return false, false, "", fmt.Errorf("list worktrees: %w", listErr)
	}
	mainPath := ""
	var target *WorktreeInfo
	for i := range wts {
		if wts[i].IsMain {
			mainPath = wts[i].Path
		}
		if sameDir(wts[i].Path, root) {
			target = &wts[i]
		}
	}
	if target == nil {
		return false, false, "", nil
	}
	if target.IsMain || mainPath == "" || sameDir(mainPath, root) {
		return false, false, target.Branch,
			fmt.Errorf("refusing to remove the main worktree %s", root)
	}
	branch = target.Branch
	removeBranch := ""
	if deleteBranch {
		removeBranch = branch
	}
	removed, branchDeleted, err = removeLinkedWorktreeAt(
		mainPath, root, removeBranch, expectTip, force,
	)
	return removed, branchDeleted, branch, err
}

// removeLinkedWorktree is the shared core behind RemoveLinkedWorktree
// (branch == "") and RemoveLinkedWorktreeAndBranch (branch set). It
// removes the linked worktree at root and, when branch is a non-empty
// non-protected name, force-deletes it afterwards from the same main
// anchor. branchDeleted is always false when branch == "".
func removeLinkedWorktree(root, branch, expectTip string, force bool) (removed, branchDeleted bool, err error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return false, false, nil
	}
	if _, statErr := os.Stat(root); statErr != nil {
		// Directory already gone — nothing to remove.
		return false, false, nil
	}
	// Anchor the removal at the MAIN worktree: `git worktree remove`
	// run from inside the worktree being removed is unreliable, and the
	// branch deletion below must run from a checkout that isn't the one
	// being deleted.
	wts, listErr := ListWorktreesIn(root)
	if listErr != nil {
		return false, false, fmt.Errorf("list worktrees: %w", listErr)
	}
	mainPath := ""
	for _, wt := range wts {
		if wt.IsMain {
			mainPath = wt.Path
			break
		}
	}
	if mainPath == "" || sameDir(mainPath, root) {
		return false, false, fmt.Errorf("refusing to remove the main worktree %s", root)
	}
	return removeLinkedWorktreeAt(mainPath, root, branch, expectTip, force)
}

// registeredAt finds the linked worktree root in the repository of mainPath, nil
// when it isn't registered there, and the repository's other ones. A folder that
// is there has to name this repository, and be the one that the repository names.
func registeredAt(mainPath, root string) (own *WorktreeInfo, others []WorktreeInfo, err error) {
	listed, err := ListWorktreesIn(mainPath)
	if err != nil {
		return nil, nil, fmt.Errorf("list worktrees: %w", err)
	}
	for _, wt := range listed {
		if !wt.IsMain && own == nil && sameDir(wt.Path, root) {
			own = &wt
		} else {
			others = append(others, wt)
		}
	}
	if own == nil {
		return nil, others, nil
	}
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return own, others, nil
	}
	refused := fmt.Errorf("refusing to remove %s: it and the repository at %s don't name each other", root, mainPath)
	// A link in the path, also further up, leads to another one than was meant.
	if real, err := filepath.EvalSymlinks(root); err != nil || real != filepath.Clean(root) {
		return nil, nil, refused
	}
	common, err := gitIn(mainPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, nil, err
	}
	admin, err := namedIn(filepath.Join(root, ".git"), "gitdir: ")
	if err != nil {
		return nil, nil, refused
	}
	back, err := namedIn(filepath.Join(admin, "gitdir"), "")
	if err != nil || !sameDir(filepath.Dir(back), root) || filepath.Base(back) != ".git" || !sameDir(filepath.Dir(filepath.Dir(admin)), common) {
		return nil, nil, refused
	}
	return own, others, nil
}

// PhysicalPath is where a worktree really is that git lists at a path with links
// in it: git goes on naming the old one when a folder above was moved, and a link
// left there. It's the listed path itself when what is there is another worktree.
func PhysicalPath(listed string) string {
	real, err := filepath.EvalSymlinks(listed)
	if err != nil || real == listed {
		return listed
	}
	admin, err := namedIn(filepath.Join(real, ".git"), "gitdir: ")
	if err != nil {
		return listed
	}
	if back, err := namedIn(filepath.Join(admin, "gitdir"), ""); err != nil || filepath.Dir(back) != filepath.Clean(listed) {
		return listed
	}
	return real
}

// namedIn is the path that the file says after prefix, seen from its folder.
func namedIn(file, prefix string) (string, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return "", fmt.Errorf("%s isn't a file of git's", file)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	path, ok := strings.CutPrefix(strings.TrimRight(string(content), "\r\n"), prefix)
	if !ok || path == "" {
		return "", fmt.Errorf("%s isn't a file of git's", file)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(file), path)
	}
	return path, nil
}

// removeLinkedWorktreeAt performs the mutation from the surviving main
// checkout. root may already be absent as long as Git still has a linked
// worktree registration for it.
func removeLinkedWorktreeAt(mainPath, root, branch, expectTip string, force bool) (removed, branchDeleted bool, err error) {
	own, others, err := registeredAt(mainPath, root)
	if err != nil || own == nil {
		return false, false, err
	}
	// Only the branch that is checked out there, and nowhere else.
	if own.Branch != strings.TrimSpace(branch) || slices.ContainsFunc(others, func(wt WorktreeInfo) bool { return wt.Branch == own.Branch }) {
		branch = ""
	}
	if !force {
		if err := nothingToLose(root); err != nil {
			return false, false, err
		}
	}
	// Once more forced would also remove a locked one.
	if _, rmErr := gitIn(mainPath, "worktree", "remove", "--force", "--", root); rmErr != nil {
		if isNotAWorktreeErr(rmErr) {
			return false, false, nil
		}
		return false, false, rmErr
	}
	removed = true

	// Optional branch deletion (retire only). The worktree is gone now,
	// so the branch is no longer checked out and `git branch -D` works
	// from the main anchor.
	branch = strings.TrimSpace(branch)
	if branch == "" || branch == "HEAD" || IsProtectedBranch(branch) {
		return removed, false, nil
	}
	if expectTip = strings.TrimSpace(expectTip); expectTip != "" {
		deleted, casErr := deleteBranchAt(mainPath, branch, expectTip)
		return removed, deleted, casErr
	}
	deleted, brErr := deleteBranch(mainPath, branch, "")
	return removed, deleted, brErr
}

// nothingToLose refuses what git refuses to remove unforced, changes and
// submodules, without the content filters that git's own look at the files runs.
func nothingToLose(root string) error {
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), removeLookTimeout)
	defer cancel()
	changed, err := repogit.HasChanges(ctx, root)
	if err != nil {
		return fmt.Errorf("could not tell whether %s has uncommitted changes: %w", root, err)
	}
	if changed {
		return fmt.Errorf("%s contains modified or untracked files, use --force to delete it", root)
	}
	// A submodule's own repository goes with the work tree's data.
	gitDir, err := gitIn(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	submodules := fmt.Errorf("%s contains submodules, use --force to delete it", root)
	if inside, err := os.ReadDir(filepath.Join(gitDir, "modules")); err == nil && len(inside) > 0 {
		return submodules
	}
	// Or it lies in the submodule's own folder.
	index, err := gitIn(root, "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(index, "\x00") {
		if about, name, _ := strings.Cut(entry, "\t"); strings.HasPrefix(about, "160000 ") {
			if _, err := os.Lstat(filepath.Join(root, name, ".git")); err == nil {
				return submodules
			}
		}
	}
	return nil
}

const removeLookTimeout = time.Minute

// deleteBranchAt deletes branch from the repository at mainPath only while it
// still points at expectTip. A branch that has moved (or is already gone) comes
// back (false, nil): not an error, just a branch this cleanup no longer has
// permission to destroy.
//
// A failure is classified by re-reading the ref rather than by matching git's
// message, because "the old value does not match" and "the ref is locked" are
// the same exit status with wording that has changed across git versions. If the
// ref still reads expectTip after a failed delete, something other than a moved
// branch went wrong and the caller is told.
func deleteBranchAt(mainPath, branch, expectTip string) (bool, error) {
	if !isHexOID(expectTip) {
		return false, fmt.Errorf("delete branch %s: %q is not a commit id", branch, expectTip)
	}
	ref := "refs/heads/" + branch
	deleted, err := deleteBranch(mainPath, branch, expectTip)
	if err != nil {
		now, readErr := gitIn(mainPath, "rev-parse", "--verify", "--quiet", ref)
		if readErr != nil || strings.TrimSpace(now) == "" {
			// The ref is gone: somebody else deleted it, which is the outcome
			// this call wanted anyway. Report it as not deleted BY US.
			return false, nil
		}
		if !strings.EqualFold(strings.TrimSpace(now), expectTip) {
			return false, nil
		}
		return false, fmt.Errorf("delete branch %s at %s: %w", branch, expectTip, err)
	}
	return deleted, nil
}

// isHexOID guards the compare-and-swap value before it reaches argv. A commit id
// is the only thing update-ref's old-value slot may carry here, and a value that
// cannot begin with "-" cannot be read as a flag either.
func isHexOID(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

// IsProtectedBranch reports whether branch is the repo trunk that
// cleanup must never delete. Compared case-insensitively so a stray
// "Main"/"MASTER" is caught too — erring toward keeping a branch is
// always the safe direction here.
func IsProtectedBranch(branch string) bool {
	switch strings.ToLower(strings.TrimSpace(branch)) {
	case "main", "master":
		return true
	}
	return false
}

// sameDir reports whether two paths point at the same directory,
// tolerant of symlinks (macOS /var → /private/var) and trailing
// separators.
func sameDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}

// isNotAWorktreeErr recognises the git failures that mean "there is
// nothing here to remove" — treated as a successful no-op so cleanup
// stays idempotent.
func isNotAWorktreeErr(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "is not a working tree") ||
		strings.Contains(msg, "not a working tree") ||
		strings.Contains(msg, "no such file or directory")
}
