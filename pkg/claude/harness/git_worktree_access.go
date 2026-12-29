package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
)

// Repository is the repository that a start folder belongs to: the one that says
// so itself. What the .git in the folder says isn't enough, as whoever works in the
// folder can write that.
type Repository struct {
	// Root is the root of the work tree that the folder is in, without links, or "".
	Root string
	// CommonDir and GitDir are the repository's common git directory and the work
	// tree's own, without links, or "" when no repository knows the folder.
	CommonDir, GitDir string
	// Unknown is why no repository knows the folder although it has a .git, or nil.
	Unknown error

	// start is the folder that was asked for, without links.
	start string
}

// repositoryTime bounds what RepositoryOf asks git. Mostly it asks nothing.
const repositoryTime = 5 * time.Second

// RepositoryOf finds the repository of the folder cwd. What can't be told is no
// repository, and never an error: a start goes on without.
func RepositoryOf(cwd string) Repository {
	if cwd = strings.TrimSpace(cwd); cwd == "" {
		return Repository{}
	}
	start, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return Repository{}
	}
	root, err := repogit.StartRoot(start)
	if err != nil || root == "" {
		return Repository{}
	}
	repository := Repository{Root: root, start: start}
	// setup plants an empty file where no repository is.
	if info, err := os.Lstat(filepath.Join(root, ".git")); err == nil && info.Mode().IsRegular() && info.Size() == 0 {
		return repository
	}
	ctx, cancel := context.WithTimeout(context.Background(), repositoryTime)
	defer cancel()
	common, err := repogit.Find(ctx, root)
	gitDir := repogit.WorktreeDir(root, common)
	if err == nil {
		err = repogit.Trusted(ctx, root, common, gitDir)
	}
	if err != nil {
		repository.Unknown = err
		return repository
	}
	repository.CommonDir, repository.GitDir = common, gitDir
	return repository
}

// WriteDirs are the folders that a start in the repository opens for writing
// beside its own; see GitWorktreeWriteDirs.
func (r Repository) WriteDirs() []string {
	if below, err := filepath.Rel(r.start, r.CommonDir); r.CommonDir != "" && r.CommonDir == r.GitDir && err == nil &&
		filepath.IsLocal(below) && strings.ContainsRune(below, filepath.Separator) {
		// Deeper in the start folder the sandbox's own rules say what is writable.
		return nil
	}
	return GitWorktreeWriteDirsForIdentity(r.start, r.CommonDir, r.GitDir)
}

// GitCommonDir is the common git directory of the repository that cwd belongs to
// (RepositoryOf), or "". For a linked worktree this is the original repository's
// .git directory, rather than the per-worktree metadata directory named by the
// worktree's .git file.
func GitCommonDir(cwd string) string { return RepositoryOf(cwd).CommonDir }

// GitDir is the checkout-specific Git metadata directory of the repository that cwd
// belongs to, or "". For a linked worktree this is <common-dir>/worktrees/<name>.
// Codex protects that exact path with a read-only bind even when a writable parent
// was explicitly granted, so sandbox profiles must name it separately for git
// add/commit.
func GitDir(cwd string) string { return RepositoryOf(cwd).GitDir }

// GitWorktreeWriteDirs returns the repository paths a sandboxed agent needs
// beyond its launch directory in order to use Git there: the original/main
// worktree (which holds the shared Git metadata), and the checkout's exact Git
// admin dir, added separately because Codex's protected-.git mount overrides a
// writable ancestor. For a launch in the main worktree itself the first entry
// is the launch directory, so the only extra grant is its .git.
//
// It deliberately does NOT grant the directory that contains the repository
// (the parent where tclaude's default ../<repo>-<branch> sibling worktrees
// land). That parent is usually a folder of unrelated repositories (~/src,
// ~/git), and granting it gave every sandboxed agent write access to all of
// them. Sibling worktrees are instead created by agentd on the agent's behalf
// (POST /v1/worktrees/prepare, `tclaude agent spawn --worktree`), which needs
// only a proof over the repository itself.
//
// gitCommonDir is the one that was found for cwd; if cwd isn't in that repository
// any more, there are none.
func GitWorktreeWriteDirs(cwd, gitCommonDir string) []string {
	if strings.TrimSpace(cwd) == "" {
		return GitWorktreeWriteDirsForIdentity("", gitCommonDir, "")
	}
	repository := RepositoryOf(cwd)
	if repository.CommonDir == "" || repository.CommonDir != filepath.Clean(strings.TrimSpace(gitCommonDir)) {
		return nil
	}
	return repository.WriteDirs()
}

// GitWorktreeWriteDirsForIdentity derives repository grants from already
// verified metadata paths. Offline resume uses this form so it never follows a
// mutable cwd/.git indirection after validating durable target provenance.
//
// A git directory elsewhere, whose work tree cwd is in, is opened without the
// folder that it lies in.
func GitWorktreeWriteDirsForIdentity(cwd, gitCommonDir, gitDir string) []string {
	gitCommonDir = filepath.Clean(strings.TrimSpace(gitCommonDir))
	if gitCommonDir == "." || !filepath.IsAbs(gitCommonDir) {
		return nil
	}

	var dirs []string
	elsewhere := cwd != "" && gitDir == gitCommonDir && !sandboxpolicy.PathContainsOrEqual(filepath.Dir(gitCommonDir), cwd)
	if filepath.Base(gitCommonDir) != ".git" || elsewhere {
		dirs = []string{gitCommonDir}
	} else {
		// The main worktree is the narrowest root that covers its .git data.
		dirs = []string{filepath.Dir(gitCommonDir)}
	}

	// Codex recursively protects the checkout's exact Git dir even beneath an
	// explicitly writable parent. An exact write rule has higher specificity
	// and restores only the metadata this checkout needs. Failure to resolve it
	// safely retains the existing parent grant; callers already treat a missing
	// Git answer as a non-repository launch.
	gitDir = filepath.Clean(strings.TrimSpace(gitDir))
	if gitDir != "." && filepath.IsAbs(gitDir) {
		for _, dir := range dirs {
			if dir == gitDir {
				return dirs
			}
		}
		dirs = append(dirs, gitDir)
	}
	return dirs
}

// IsDefaultSiblingWorktree reports whether cwd is a linked worktree at the
// exact location AddWorktreeIn chooses by default: a sibling named
// <main-repo>-<branch>. gitCommonDir must have been resolved from cwd, which
// proves the candidate belongs to that repository rather than merely sharing
// its filename prefix.
func IsDefaultSiblingWorktree(cwd, gitCommonDir string) bool {
	cwd = filepath.Clean(strings.TrimSpace(cwd))
	gitCommonDir = filepath.Clean(strings.TrimSpace(gitCommonDir))
	if !filepath.IsAbs(cwd) || !filepath.IsAbs(gitCommonDir) || filepath.Base(gitCommonDir) != ".git" {
		return false
	}
	mainWorktree := filepath.Dir(gitCommonDir)
	if filepath.Dir(cwd) != filepath.Dir(mainWorktree) || cwd == mainWorktree {
		return false
	}
	return strings.HasPrefix(filepath.Base(cwd), filepath.Base(mainWorktree)+"-")
}
