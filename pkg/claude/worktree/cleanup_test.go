package worktree

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// A folder's worktree is the one that it's in, whatever core.worktree names.
func TestInspectWorktree_itsOwn(t *testing.T) {
	repo, _ := setupTestRepo(t)
	runGit := func(dir string, args ...string) {
		_, err := gitIn(dir, args...)
		require.NoError(t, err)
	}
	other := filepath.Join(t.TempDir(), "other")
	runGit(repo, "worktree", "add", "-q", "-b", "other", other)

	apart, within := filepath.Join(t.TempDir(), "apart"), filepath.Join(other, "within")
	for _, dir := range []string{apart, within} {
		runGit(repo, "init", "-q", dir)
		assert.Equal(t, "main", InspectWorktree(dir).Kind)
		runGit(dir, "config", "core.worktree", other)
		assert.Equal(t, "none", InspectWorktree(dir).Kind)
	}
	assert.Equal(t, "linked", InspectWorktree(other).Kind)

	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(other, link))
	assert.Equal(t, "linked", InspectWorktree(link).Kind, "through a link")
}

// What is removed is what the repository has registered at this very path, and no
// branch that is checked out elsewhere.
func TestRemoveLinkedWorktree_onlyItsOwn(t *testing.T) {
	repo, _ := setupTestRepo(t)
	at := func(name string) string {
		path, err := addedPath(repo, name, "", filepath.Join(testutil.CanonicalTempDir(t), name))
		require.NoError(t, err)
		return path
	}
	one, two := at("one"), at("two")
	link := func(path string) string {
		content, err := os.ReadFile(filepath.Join(path, ".git"))
		require.NoError(t, err)
		return string(content)
	}
	ones := link(one)
	require.NoError(t, os.WriteFile(filepath.Join(one, ".git"), []byte(link(two)), 0o600))
	_, err := RemoveLinkedWorktree(one, true)
	require.ErrorContains(t, err, "don't name each other")
	assert.DirExists(t, one)
	assert.DirExists(t, two)
	require.NoError(t, os.WriteFile(filepath.Join(one, ".git"), []byte(ones), 0o600))

	aside := one + "-aside"
	require.NoError(t, os.Rename(one, aside))
	require.NoError(t, os.Symlink(two, one))
	_, err = RemoveLinkedWorktree(one, true)
	require.Error(t, err)
	_, _, _, err = RemoveLinkedWorktreeFrom(repo, one, true, true)
	require.Error(t, err)
	assert.DirExists(t, two)
	require.NoError(t, os.Remove(one))
	require.NoError(t, os.Rename(aside, one))

	// Also when the link is further up.
	up := filepath.Join(testutil.CanonicalTempDir(t), "up")
	require.NoError(t, os.Symlink(filepath.Dir(two), up))
	_, err = RemoveLinkedWorktree(filepath.Join(up, "two"), true)
	require.ErrorContains(t, err, "refusing to remove")
	assert.DirExists(t, two)

	removed, deleted, err := RemoveLinkedWorktreeAndBranch(one, "two", true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.False(t, deleted)
	assert.True(t, BranchExistsIn(repo, "two"))
	assert.True(t, BranchExistsIn(repo, "one"))

	removed, deleted, err = RemoveLinkedWorktreeAndBranch(two, "two", true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.True(t, deleted)
}

func TestPhysicalPath(t *testing.T) {
	repo, _ := setupTestRepo(t)
	root := testutil.CanonicalTempDir(t)
	at := func(name string) string {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		_, err := addedPath(repo, filepath.Base(name), "", path)
		require.NoError(t, err)
		return path
	}
	listed, other := at("home/one"), at("other/two")
	assert.Equal(t, listed, PhysicalPath(listed))
	assert.Equal(t, filepath.Join(root, "none"), PhysicalPath(filepath.Join(root, "none")))

	// The folder above was moved to another disk.
	require.NoError(t, os.Rename(filepath.Join(root, "home"), filepath.Join(root, "disk")))
	require.NoError(t, os.Symlink("disk", filepath.Join(root, "home")))
	real := filepath.Join(root, "disk", "one")
	assert.Equal(t, real, PhysicalPath(listed))
	assert.Equal(t, real, InspectWorktree(real).Root)
	removed, err := RemoveLinkedWorktree(real, true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.NoDirExists(t, real)

	// Another worktree is there.
	require.NoError(t, os.Symlink(other, listed))
	assert.Equal(t, listed, PhysicalPath(listed))
}

func TestInspectWorktree(t *testing.T) {
	repoPath, _ := setupTestRepo(t)

	// The repo's primary checkout classifies as "main".
	main := InspectWorktree(repoPath)
	assert.Equal(t, "main", main.Kind)
	assert.Equal(t, normalizePath(repoPath), normalizePath(main.Root))
	assert.Equal(t, "main", main.Branch)

	// A `git worktree add` checkout classifies as "linked".
	linkedPath, err := addedPath(repoPath, "feature-x", "", "")
	require.NoError(t, err)
	linked := InspectWorktree(linkedPath)
	assert.Equal(t, "linked", linked.Kind)
	assert.Equal(t, normalizePath(linkedPath), normalizePath(linked.Root))
	assert.Equal(t, "feature-x", linked.Branch)

	// A subdir of the linked worktree still resolves to its root.
	sub := filepath.Join(linkedPath, "nested")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	assert.Equal(t, "linked", InspectWorktree(sub).Kind)

	// A path outside any git repo is "none".
	assert.Equal(t, "none", InspectWorktree(t.TempDir()).Kind)
	assert.Equal(t, "none", InspectWorktree("").Kind)
	assert.Equal(t, "none", InspectWorktree(filepath.Join(repoPath, "no-such")).Kind)
}

func TestRemoveLinkedWorktree(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-x", "", "")
	require.NoError(t, err)

	// First removal succeeds and the directory is gone.
	removed, err := RemoveLinkedWorktree(linkedPath, true)
	require.NoError(t, err)
	assert.True(t, removed, "linked worktree should be removed")
	_, statErr := os.Stat(linkedPath)
	assert.True(t, os.IsNotExist(statErr), "worktree dir should be gone")

	// The branch survives — only the working directory went.
	assert.True(t, branchExistsIn(repoPath, "feature-x"), "branch must outlive its worktree")

	// Re-removing is a silent no-op (idempotent).
	removed, err = RemoveLinkedWorktree(linkedPath, true)
	require.NoError(t, err)
	assert.False(t, removed, "second removal is a no-op")

	// An empty path is a no-op, not an error.
	removed, err = RemoveLinkedWorktree("", true)
	require.NoError(t, err)
	assert.False(t, removed)
}

func TestRemoveLinkedWorktree_RefusesMain(t *testing.T) {
	repoPath, _ := setupTestRepo(t)

	removed, err := RemoveLinkedWorktree(repoPath, true)
	assert.Error(t, err, "removing the main worktree must be refused")
	assert.False(t, removed)
	_, statErr := os.Stat(repoPath)
	assert.NoError(t, statErr, "main repo dir must be untouched")
}

func TestRemoveLinkedWorktree_ForceClearsDirtyTree(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-dirty", "", "")
	require.NoError(t, err)

	// Leave both an untracked file and an uncommitted edit — a
	// non-force `git worktree remove` would refuse both.
	require.NoError(t, os.WriteFile(filepath.Join(linkedPath, "scratch.txt"),
		[]byte("untracked\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(linkedPath, "README.md"),
		[]byte("# edited\n"), 0o644))

	removed, err := RemoveLinkedWorktree(linkedPath, true)
	require.NoError(t, err, "force removal must clear a dirty worktree")
	assert.True(t, removed)
}

func TestRemoveLinkedWorktreeAndBranch(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-x", "", "")
	require.NoError(t, err)

	// The retire path removes the directory AND the branch.
	removed, branchDeleted, err := RemoveLinkedWorktreeAndBranch(linkedPath, "feature-x", true)
	require.NoError(t, err)
	assert.True(t, removed, "linked worktree should be removed")
	assert.True(t, branchDeleted, "branch should be deleted")
	_, statErr := os.Stat(linkedPath)
	assert.True(t, os.IsNotExist(statErr), "worktree dir should be gone")
	assert.False(t, branchExistsIn(repoPath, "feature-x"),
		"branch must be gone after RemoveLinkedWorktreeAndBranch")
}

func TestRemoveLinkedWorktreeAndBranch_ForceDeletesUnmergedBranch(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-unmerged", "", "")
	require.NoError(t, err)

	// Commit work on the feature branch that never lands on the trunk —
	// a safe `git branch -d` would refuse this; the force path must not.
	require.NoError(t, os.WriteFile(filepath.Join(linkedPath, "new.txt"),
		[]byte("unmerged work\n"), 0o644))
	_, err = gitIn(linkedPath, "add", ".")
	require.NoError(t, err)
	_, err = gitIn(linkedPath, "commit", "-m", "unmerged commit")
	require.NoError(t, err)

	removed, branchDeleted, err := RemoveLinkedWorktreeAndBranch(linkedPath, "feature-unmerged", true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.True(t, branchDeleted, "force delete must remove an unmerged branch")
	assert.False(t, branchExistsIn(repoPath, "feature-unmerged"))
}

func TestRemoveLinkedWorktreeAndBranch_NeverDeletesProtectedBranch(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-y", "", "")
	require.NoError(t, err)

	// Even if asked to delete a branch literally named "main"/"master",
	// the worktree goes but the protected branch is kept.
	for _, protected := range []string{"main", "master", "Main", "MASTER"} {
		removed, branchDeleted, derr := removeLinkedWorktree(linkedPath, protected, "", true)
		// Only the first iteration actually removes the (now-once) dir;
		// the point is the protected branch is never deleted.
		_ = removed
		require.NoError(t, derr)
		assert.False(t, branchDeleted, "%q must never be deleted", protected)
		assert.True(t, branchExistsIn(repoPath, "main"),
			"the trunk branch must survive a request to delete %q", protected)
		// Recreate the worktree for the next iteration.
		if removed {
			linkedPath, err = addedPath(repoPath, "feature-y", "", "")
			require.NoError(t, err)
		}
	}
}

func TestRemoveLinkedWorktreeAndBranch_IdempotentOnGoneBranch(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-z", "", "")
	require.NoError(t, err)

	// Delete the branch out from under the call; removal should still
	// succeed for the directory and report branchDeleted=false rather
	// than erroring on the missing branch.
	removed, branchDeleted, err := RemoveLinkedWorktreeAndBranch(linkedPath, "no-such-branch", true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.False(t, branchDeleted, "a missing branch is a silent no-op")
	assert.True(t, branchExistsIn(repoPath, "feature-z"),
		"the real branch is untouched when a wrong name is passed")
}

func TestRemoveLinkedWorktreeFrom_RemovesMissingDirectoryAndBranch(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-stale", "", "")
	require.NoError(t, err)
	unselectedPath, err := addedPath(repoPath, "feature-unselected", "", "")
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(linkedPath), "simulate an out-of-band directory deletion")
	require.NoError(t, os.RemoveAll(unselectedPath), "simulate a second stale registration")

	removed, branchDeleted, branch, err := RemoveLinkedWorktreeFrom(
		repoPath, linkedPath, true, true,
	)
	require.NoError(t, err)
	assert.True(t, removed, "the stale worktree registration should be removed")
	assert.True(t, branchDeleted, "the registered branch should be deleted when requested")
	assert.Equal(t, "feature-stale", branch)
	assert.False(t, branchExistsIn(repoPath, "feature-stale"))

	wts, err := ListWorktreesIn(repoPath)
	require.NoError(t, err)
	require.Len(t, wts, 2, "targeted removal must preserve an unselected stale registration")
	assert.True(t, wts[0].IsMain)
	assert.Equal(t, normalizePath(unselectedPath), normalizePath(wts[1].Path))
	assert.Equal(t, "feature-unselected", wts[1].Branch)
	assert.True(t, branchExistsIn(repoPath, "feature-unselected"))
}

func TestRemoveLinkedWorktreeFrom_RemovesMissingDetachedWorktree(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-detached", "", "")
	require.NoError(t, err)
	_, err = gitIn(linkedPath, "checkout", "--detach")
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(linkedPath), "simulate an out-of-band directory deletion")

	removed, branchDeleted, branch, err := RemoveLinkedWorktreeFrom(
		repoPath, linkedPath, true, true,
	)
	require.NoError(t, err)
	assert.True(t, removed, "the detached registration should be removed")
	assert.False(t, branchDeleted, "detached HEAD has no branch to delete")
	assert.Empty(t, branch)
	assert.True(t, branchExistsIn(repoPath, "feature-detached"),
		"the branch detached from before deletion remains untouched")
}

// The conditional retire removal deletes the branch when it still points at the
// proven commit, and reports a branch that moved since as kept rather than
// deleting it anyway. That distinction is the whole reason the call exists.
func TestRemoveLinkedWorktreeAndBranchAt(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-x", "", "")
	require.NoError(t, err)
	tip, err := gitIn(repoPath, "rev-parse", "refs/heads/feature-x")
	require.NoError(t, err)

	removed, branchDeleted, branch, err := RemoveLinkedWorktreeAndBranchAt(
		"", linkedPath, "feature-x", tip, true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.True(t, branchDeleted)
	assert.Equal(t, "feature-x", branch)
	assert.False(t, branchExistsIn(repoPath, "feature-x"))
}

func TestRemoveLinkedWorktreeAndBranchAt_KeepsAMovedBranch(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-moved", "", "")
	require.NoError(t, err)
	stale, err := gitIn(repoPath, "rev-parse", "refs/heads/feature-moved")
	require.NoError(t, err)
	_, err = gitIn(linkedPath, "commit", "--allow-empty", "-m", "committed after the proof")
	require.NoError(t, err)

	removed, branchDeleted, _, err := RemoveLinkedWorktreeAndBranchAt(
		"", linkedPath, "feature-moved", stale, true)
	require.NoError(t, err, "a branch that moved is a kept branch, not a failure")
	assert.True(t, removed, "the working directory still goes")
	assert.False(t, branchDeleted)
	assert.True(t, branchExistsIn(repoPath, "feature-moved"),
		"the commit made after the proof must survive")
}

func TestRemoveLinkedWorktreeAndBranchAt_AnchoredAtSurvivingCheckout(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-gone", "", "")
	require.NoError(t, err)
	tip, err := gitIn(repoPath, "rev-parse", "refs/heads/feature-gone")
	require.NoError(t, err)
	// The directory disappears out-of-band; only Git's registration survives.
	require.NoError(t, os.RemoveAll(linkedPath))

	removed, branchDeleted, branch, err := RemoveLinkedWorktreeAndBranchAt(
		repoPath, linkedPath, "", tip, true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.True(t, branchDeleted)
	assert.Equal(t, "feature-gone", branch, "the anchor supplies the authoritative branch name")
	assert.False(t, branchExistsIn(repoPath, "feature-gone"))
}

func TestRemoveLinkedWorktreeAndBranchAt_RefusesANonCommitExpectation(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-bad-tip", "", "")
	require.NoError(t, err)

	_, branchDeleted, _, err := RemoveLinkedWorktreeAndBranchAt(
		"", linkedPath, "feature-bad-tip", "--not-a-commit", true)
	assert.ErrorContains(t, err, "is not a commit id")
	assert.False(t, branchDeleted)
	assert.True(t, branchExistsIn(repoPath, "feature-bad-tip"))
}

func TestRemoveLinkedWorktreeAndBranchAt_NeverDeletesProtectedBranch(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	trunk, err := gitIn(repoPath, "rev-parse", "HEAD")
	require.NoError(t, err)
	linkedPath, err := addedPath(repoPath, "feature-detour", "", "")
	require.NoError(t, err)

	// The guard is on the NAME, so a caller that hands over a trunk name is
	// refused even with a matching tip.
	removed, branchDeleted, _, err := RemoveLinkedWorktreeAndBranchAt(
		"", linkedPath, "main", trunk, true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.False(t, branchDeleted)
	assert.True(t, branchExistsIn(repoPath, "main"))
}

func TestRemoveLinkedWorktree_UnforcedKeepsWhatIsNotCommitted(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	for name, change := range map[string]func(dir string) error{
		"untracked": func(dir string) error { return os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0o644) },
		"edited": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "README.md"), []byte("# edited\n"), 0o644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			linkedPath, err := addedPath(repoPath, "feature-"+name, "", "")
			require.NoError(t, err)
			require.NoError(t, change(linkedPath))
			removed, err := RemoveLinkedWorktree(linkedPath, false)
			require.ErrorContains(t, err, "modified or untracked files")
			assert.False(t, removed)
			assert.DirExists(t, linkedPath)
		})
	}
}

func TestRemoveLinkedWorktree_KeepsALockedOne(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-locked", "", "")
	require.NoError(t, err)
	_, err = gitIn(repoPath, "worktree", "lock", linkedPath)
	require.NoError(t, err)
	for _, force := range []bool{false, true} {
		_, err = RemoveLinkedWorktree(linkedPath, force)
		require.ErrorContains(t, err, "locked", "force %v", force)
		assert.DirExists(t, linkedPath)
	}
}

func TestRemoveLinkedWorktree_RunsNoFilter(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-filter", "", "")
	require.NoError(t, err)
	ran := filepath.Join(t.TempDir(), "ran")
	_, err = gitIn(repoPath, "config", "filter.x.clean", "touch '"+ran+"'; cat")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(linkedPath, ".gitattributes"), []byte("*.md filter=x\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(linkedPath, "README.md"), []byte("# edited\n"), 0o644))

	_, err = RemoveLinkedWorktree(linkedPath, false)
	require.ErrorContains(t, err, "modified or untracked files")
	_, err = RemoveLinkedWorktree(linkedPath, true)
	require.NoError(t, err)
	assert.NoFileExists(t, ran)
}

func TestRemoveLinkedWorktree_UnforcedKeepsASubmodule(t *testing.T) {
	repoPath, _ := setupTestRepo(t)
	linkedPath, err := addedPath(repoPath, "feature-submodule", "", "")
	require.NoError(t, err)
	// Made in place, so its repository lies in its own folder.
	inside := filepath.Join(linkedPath, "sub")
	require.NoError(t, os.Mkdir(inside, 0o755))
	for _, step := range []struct {
		dir  string
		args []string
	}{
		{inside, []string{"init", "-q"}},
		{inside, []string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one"}},
		{linkedPath, []string{"add", "sub"}},
		{linkedPath, []string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "sub"}},
	} {
		_, err := gitIn(step.dir, step.args...)
		require.NoError(t, err)
	}
	_, err = RemoveLinkedWorktree(linkedPath, false)
	require.ErrorContains(t, err, "submodules")
	assert.DirExists(t, inside)
}
