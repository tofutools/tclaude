package repogit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Find is the common git directory of the repository that dir lies in, without
// links. It's asked of the files and not of git, which believes what a .git
// says. Here a git directory that isn't simply in its work tree has to say that
// it belongs there: a linked work tree's is registered, another one's names the
// work tree in core.worktree, as a submodule's does.
func Find(ctx context.Context, dir string) (common string, err error) {
	at, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(at) {
		return "", fmt.Errorf("%s isn't an absolute path", dir)
	}
	for {
		dotGit := filepath.Join(at, ".git")
		info, err := os.Lstat(dotGit)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return "", err
		case info.IsDir():
			if _, err := os.Lstat(filepath.Join(dotGit, "commondir")); !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("%s names another git directory as its common one", dotGit)
			}
			if isGitFolder(dotGit) {
				return dotGit, nil
			}
		default:
			return findElsewhere(ctx, at)
		}
		if isGitFolder(at) { // a bare one, or dir lies in a git directory
			if _, err := os.Lstat(filepath.Join(at, "commondir")); !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("%s names another git directory as its common one", at)
			}
			return at, nil
		}
		if at == filepath.Dir(at) {
			return "", fmt.Errorf("%s isn't in a git repository", dir)
		}
		at = filepath.Dir(at)
	}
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
	commonDir, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err == nil {
		common := canonical(below(gitDir, strings.TrimRight(string(commonDir), "\r\n")))
		registered, err := os.ReadFile(filepath.Join(gitDir, "gitdir"))
		_, more := os.Lstat(filepath.Join(common, "commondir"))
		if err == nil && errors.Is(more, os.ErrNotExist) && isGitFolder(common) && NamesGitDir(root, gitDir) &&
			canonical(filepath.Join(common, "worktrees", filepath.Base(gitDir))) == gitDir &&
			RegistersWorkTree(string(registered), gitDir, root) {
			return common, nil
		}
		return "", fmt.Errorf("%s isn't registered as a work tree of the repository that its .git names", root)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if isGitFolder(gitDir) {
		for _, name := range []string{"config", "config.worktree"} {
			path := filepath.Join(gitDir, name)
			if !isFile(path) {
				continue
			}
			value, _ := local(ctx, gitDir, "config", "--file", path, "--get", "core.worktree")
			if value = strings.TrimSuffix(value, "\n"); value != "" && canonical(below(gitDir, value)) == root {
				return gitDir, nil
			}
		}
	}
	return "", fmt.Errorf("the .git of %s leads to %s, which doesn't name this work tree; if it belongs here, say so there: git config core.worktree %s",
		root, gitDir, root)
}

// namedGitDir is what the .git file of the work tree root names, without links.
func namedGitDir(root string) (string, error) {
	content, err := os.ReadFile(filepath.Join(root, ".git"))
	if err != nil {
		return "", err
	}
	path, found := strings.CutPrefix(strings.TrimRight(string(content), "\r\n"), "gitdir: ")
	if !found {
		return "", fmt.Errorf("the .git file in %s names no git directory", root)
	}
	return canonical(below(root, path)), nil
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
	return found && canonical(folder) == root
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

func isDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
