package repogit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxPath bounds a file of git's that holds one path.
const maxPath = 64 << 10

// Find is the common git directory, without links, of the repository whose work
// tree root or git directory dir is. It's asked of the files and not of git,
// which believes what a .git says, and looks further up where there is none:
// that would be another repository. Here a git directory outside of its work tree
// has to say that it belongs there: a linked work tree's is registered, another
// one's names the work tree in core.worktree, as a submodule's does.
func Find(ctx context.Context, dir string) (common string, err error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("%s isn't an absolute path", dir)
	}
	common = filepath.Join(root, ".git")
	info, err := os.Lstat(common)
	if errors.Is(err, os.ErrNotExist) {
		common = root
	} else if err != nil {
		return "", err
	} else if !info.IsDir() {
		return findElsewhere(ctx, root)
	}
	if !isGitFolder(common) {
		return "", fmt.Errorf("%s isn't the root of a git repository", dir)
	}
	if _, err := os.Lstat(filepath.Join(common, "commondir")); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s names another git directory as its common one", common)
	}
	return common, nil
}

// ElsewhereError: the .git of the work tree Root leads to GitDir, whose repository
// doesn't say that Root belongs to it.
type ElsewhereError struct {
	Root, GitDir string
	// Linked: GitDir is a linked work tree's, of the repository Common.
	Linked bool
	Common string
	// Bare: a bare repository can't name a work tree.
	Bare bool
}

func (e *ElsewhereError) Error() string {
	if e.Linked {
		return fmt.Sprintf("%s isn't registered as a work tree of the repository that its .git names", e.Root)
	}
	problem := fmt.Sprintf("the .git of %s leads to %s, which doesn't name this work tree", e.Root, e.GitDir)
	if !e.Bare {
		problem += "; if it belongs here, say so once: " + e.SayOnce()
	}
	return problem
}

// SayOnce is the command with which the work tree's owner says that it belongs
// there, or "".
func (e *ElsewhereError) SayOnce() string {
	switch {
	case e.Linked:
		return "git --git-dir=" + shellQuoted(e.Common) + " worktree repair " + shellQuoted(e.Root)
	case e.Bare:
		return ""
	}
	return "git -C " + shellQuoted(e.Root) + " config core.worktree " + shellQuoted(e.Root)
}

// findElsewhere is for the work tree root, whose .git is a file or a link.
func findElsewhere(ctx context.Context, root string) (string, error) {
	gitDir, err := filepath.EvalSymlinks(filepath.Join(root, ".git"))
	if err != nil {
		return "", err
	}
	if !isDirectory(gitDir) {
		if gitDir, err = namedGitDir(root); err != nil {
			return "", err
		}
	}
	commonDir, err := readPlain(filepath.Join(gitDir, "commondir"), maxPath, 0)
	if err == nil {
		common := canonical(below(gitDir, strings.TrimRight(string(commonDir), "\r\n")))
		registered, err := readPlain(filepath.Join(gitDir, "gitdir"), maxPath, 0)
		_, more := os.Lstat(filepath.Join(common, "commondir"))
		if err == nil && errors.Is(more, os.ErrNotExist) && isGitFolder(common) && NamesGitDir(root, gitDir) &&
			canonical(filepath.Join(common, "worktrees", filepath.Base(gitDir))) == gitDir &&
			RegistersWorkTree(string(registered), gitDir, root) {
			return common, nil
		}
		return "", &ElsewhereError{Root: root, GitDir: gitDir, Linked: true, Common: common}
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if !isGitFolder(gitDir) {
		return "", fmt.Errorf("the .git of %s leads to %s, and no git directory is there", root, gitDir)
	}
	if strings.HasPrefix(gitDir, root+"/") {
		return gitDir, nil
	}
	for _, name := range []string{"config", "config.worktree"} {
		path := filepath.Join(gitDir, name)
		if !isFile(path) {
			continue
		}
		value, _ := local(ctx, gitDir, "config", "--file", path, "--get", "core.worktree")
		if value = strings.TrimSuffix(value, "\n"); value != "" && isRoot(gitDir, value, root) {
			return gitDir, nil
		}
	}
	bare, _ := local(ctx, gitDir, "config", "--file", filepath.Join(gitDir, "config"), "--type=bool", "--get", "core.bare")
	return "", &ElsewhereError{Root: root, GitDir: gitDir, Bare: strings.TrimSpace(bare) == "true"}
}

func shellQuoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// namedGitDir is what the .git file of the work tree root names, without links.
func namedGitDir(root string) (string, error) {
	content, err := readPlain(filepath.Join(root, ".git"), maxPath, 0)
	if err != nil {
		return "", err
	}
	path, found := strings.CutPrefix(strings.TrimRight(string(content), "\r\n"), "gitdir: ")
	if !found {
		return "", fmt.Errorf("the .git file in %s names no git directory", root)
	}
	return canonical(below(root, path)), nil
}

// WorktreeName is the name that a linked work tree has in its repository, or "".
func WorktreeName(root string) string {
	gitDir, err := namedGitDir(root)
	if err != nil || !isFile(filepath.Join(gitDir, "commondir")) {
		return ""
	}
	return filepath.Base(gitDir)
}

// WorktreeDir is the directory that the work tree root has in the repository, whose
// common directory is common.
func WorktreeDir(root, common string) string {
	if name := WorktreeName(root); name != "" {
		return filepath.Join(common, "worktrees", name)
	}
	return common
}

// Resolve is what a revision means in the work tree root, in a form that means
// the same anywhere in the repository: a branch or tag by its whole name, and
// anything else, HEAD too, as a commit's id. For "" it's "".
func Resolve(ctx context.Context, root, revision string) (string, error) {
	if revision == "" {
		return "", nil
	}
	if revision != "HEAD" && revision != "@" {
		name, err := local(ctx, root, "rev-parse", "--verify", "--symbolic-full-name", "--end-of-options", revision)
		if name = strings.TrimSpace(name); err == nil && strings.HasPrefix(name, "refs/") {
			return name, nil
		}
	}
	id, err := local(ctx, root, "rev-parse", "--verify", "--end-of-options", revision+"^{commit}")
	return strings.TrimSpace(id), err
}

// NamesGitDir: the .git file of the work tree root names gitDir, a path without
// links.
func NamesGitDir(root, gitDir string) bool {
	named, err := namedGitDir(root)
	return err == nil && named == gitDir
}

// RegistersWorkTree: registered, the content of a linked work tree's gitdir file
// in the folder admin, names the .git of the work tree root, a path without
// links.
func RegistersWorkTree(registered, admin, root string) bool {
	folder, found := strings.CutSuffix(below(admin, strings.TrimRight(registered, "\r\n")), "/.git")
	return found && isRoot(admin, folder, root)
}

// isRoot: path, as it's meant in folder, is the work tree root. macOS may spell the
// same folder in another case.
func isRoot(folder, path, root string) bool {
	path = canonical(below(folder, path))
	return path == root || sameFolder(path, root)
}

// below is path as it's meant in folder. It isn't cleaned: that would drop a
// link before a "..".
func below(folder, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return folder + "/" + path
}

// canonical is path without links as far as it's there.
func canonical(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

func isGitFolder(path string) bool {
	head, err := os.Lstat(filepath.Join(path, "HEAD"))
	if err != nil || head.IsDir() {
		return false
	}
	for _, name := range []string{"objects", "refs"} {
		if info, err := os.Stat(filepath.Join(path, name)); err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// sameFolder compares the folders and not the paths, which macOS may spell in
// another case.
func sameFolder(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func isDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
