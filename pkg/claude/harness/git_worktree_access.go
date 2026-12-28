package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// GitCommonDir resolves the repository-wide Git metadata directory for cwd.
// For a linked worktree this is the original repository's .git directory,
// rather than the per-worktree metadata directory named by the worktree's
// .git file.
func GitCommonDir(cwd string) (string, error) {
	return gitRevParseDir(cwd, "--git-common-dir")
}

// GitDir resolves the checkout-specific Git metadata directory for cwd. For a
// linked worktree this is <common-dir>/worktrees/<name>. Codex protects that
// exact path with a read-only bind even when a writable parent was explicitly
// granted, so sandbox profiles must name it separately for git add/commit.
func GitDir(cwd string) (string, error) {
	return gitRevParseDir(cwd, "--git-dir")
}

func gitRevParseDir(cwd, field string) (string, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return "", nil
	}
	out, err := repogit.Ask(context.Background(), cwd, "rev-parse", "--path-format=absolute", field)
	if err != nil {
		// A folder that is gone or can't be entered is in no repository either.
		var exit *exec.ExitError
		var folder *fs.PathError
		full := errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.ENOMEM)
		if errors.As(err, &exit) || errors.As(err, &folder) && !full {
			return "", nil
		}
		return "", fmt.Errorf("resolve git metadata dir for %q: %w", cwd, err)
	}
	dir := strings.TrimSpace(out)
	if dir == "" {
		return "", nil
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("git metadata dir for %q resolved to non-absolute path %q", cwd, dir)
	}
	return filepath.Clean(dir), nil
}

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
func GitWorktreeWriteDirs(cwd, gitCommonDir string) []string {
	gitDir, _ := GitDir(cwd)
	return GitWorktreeWriteDirsForIdentity(gitCommonDir, gitDir)
}

// GitWorktreeWriteDirsForIdentity derives repository grants from already
// verified metadata paths. Offline resume uses this form so it never follows a
// mutable cwd/.git indirection after validating durable target provenance.
func GitWorktreeWriteDirsForIdentity(gitCommonDir, gitDir string) []string {
	gitCommonDir = filepath.Clean(strings.TrimSpace(gitCommonDir))
	if gitCommonDir == "." || !filepath.IsAbs(gitCommonDir) {
		return nil
	}

	var dirs []string
	if filepath.Base(gitCommonDir) != ".git" {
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
