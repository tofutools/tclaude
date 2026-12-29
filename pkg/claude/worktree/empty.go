package worktree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
)

// EmptyLinkedWorktree is the first half of removing the worktree at root: its
// folder goes, deleted by a program that can write in this one folder and nowhere
// else. The second half is RemoveLinkedWorktreeFrom at mainPath, which then only
// drops the registration. mainPath is "" when there is nothing to delete.
//
// What git would refuse to remove is refused here, before anything is deleted. id
// is of the folder that was looked at. Without a way to confine a program the
// error is confine.ErrUnavailable, and nothing was deleted.
func EmptyLinkedWorktree(root string, id Identity, force bool) (mainPath string, err error) {
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return "", nil
	}
	wts, err := ListWorktreesIn(root)
	if err != nil {
		return "", fmt.Errorf("list worktrees: %w", err)
	}
	for _, wt := range wts {
		if wt.IsMain {
			mainPath = wt.Path
		}
	}
	if mainPath == "" || sameDir(mainPath, root) {
		return "", fmt.Errorf("refusing to remove the main worktree %s", root)
	}
	own, _, err := registeredAt(mainPath, root)
	if err != nil || own == nil {
		return "", err
	}
	if own.Locked {
		return "", fmt.Errorf("the worktree %s is locked", root)
	}
	if !force {
		if err := nothingToLose(root); err != nil {
			return "", err
		}
	}
	folder, err := confine.Open(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = folder.Close() }()
	if real, err := folder.RealPath(); err != nil || real != root || !IdentityOf(root).Same(id) {
		return "", errors.Join(fmt.Errorf("%s is another folder than the one that was confirmed", root), err)
	}
	// .git goes last: until then it's a worktree, which can be removed once more.
	// What is mounted in there stays, and so does the worktree.
	find := exec.Command("find", ".", "-xdev", "-mindepth", "1", "!", "-path", "./.git", "-delete")
	find.Dir = root
	find.Env = append(os.Environ(), "LC_ALL=C")
	if err := confine.Command(find, folder); err != nil {
		return "", err
	}
	said, findErr := find.CombinedOutput()
	in, err := folder.Root()
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	left, err := fs.ReadDir(in.FS(), ".")
	if err != nil {
		return "", err
	}
	// The Mac's find doesn't say with its exit code that something is left.
	if findErr != nil || slices.ContainsFunc(left, func(e fs.DirEntry) bool { return e.Name() != ".git" }) {
		first, _, _ := strings.Cut(strings.TrimSpace(string(said)), "\n")
		return "", errors.Join(fmt.Errorf("not all of %s could be deleted: %s", root, first), findErr)
	}
	if err := in.Remove(".git"); err != nil {
		return "", err
	}
	return mainPath, os.Remove(root) // only an empty one
}
