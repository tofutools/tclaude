package gitwork

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// addPlain is AddWorktree for an operator who lets repositories run what they
// name: git does it all by itself, with its own ways and nothing of ours.
func addPlain(ctx context.Context, w Worktree) (Added, error) {
	ctx, cancel := context.WithTimeout(ctx, worktreeTime)
	defer cancel()
	args := []string{"worktree", "add"}
	switch {
	case !w.New:
		args = append(args, "--", w.Path, w.Branch)
	case w.Base == "":
		args = append(args, "--orphan", "-b", w.Branch, "--", w.Path)
	default:
		args = append(args, "-b", w.Branch, "--", w.Path, w.Base)
	}
	said, err := runPlain(ctx, w.Root, w.plainEnv(), args...)
	added := Added{Path: w.Path}
	if err == nil {
		return added, nil
	}
	if ctx.Err() != nil {
		return Added{}, ctx.Err()
	}
	// Git takes back a worktree that it couldn't make, but not for its hook.
	var exit *exec.ExitError
	if _, statErr := os.Lstat(filepath.Join(w.Path, ".git")); statErr == nil && errors.As(err, &exit) {
		added.Failed = []ProgramFailed{{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: exit.ExitCode(), Output: said}}
		return added, nil
	}
	return Added{}, plainError("worktree add", err, said)
}

// runPlain runs git as it is; said is the end of what it and its programs printed.
func runPlain(ctx context.Context, dir string, env []string, args ...string) (said string, err error) {
	text := &lastOf{limit: 16 << 10}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdout, cmd.Stderr = text, text
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // to stop all that it started
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	if err = cmd.Run(); errors.Is(err, exec.ErrWaitDelay) { // what it left running is its own matter
		err = nil
	}
	return string(text.text), err
}

// plainError has only git's own words: what programs printed is for the operator
// alone, and an error goes anywhere.
func plainError(what string, err error, said string, more ...string) error {
	var why []string
	for line := range strings.Lines(said) {
		if slices.ContainsFunc(append(more, "fatal: "), func(prefix string) bool { return strings.HasPrefix(line, prefix) }) {
			why = append(why, strings.TrimSpace(line))
		}
	}
	return fmt.Errorf("git %s: %w: %s", what, err, loginInAddress.ReplaceAllString(strings.Join(why, "; "), "://"))
}

// plain says whether git does it all by itself.
func plain() bool {
	on, err := gitallow.WithoutAsking()
	if err != nil {
		slog.Warn("git: could not read whether repositories may run what they name; asking", "error", err)
	}
	return on && err == nil
}

func defaultPlain(ctx context.Context, root, name string) (string, error) {
	said, err := runPlain(ctx, root, Worktree{}.plainEnv(), "ls-remote", "--symref", "--", name, "HEAD")
	if err != nil {
		return "", plainError("ls-remote", err, said)
	}
	return defaultOf(said)
}

func fetchPlain(ctx context.Context, root, name string, prune bool, options ...string) error {
	args := append([]string{"fetch", "--quiet", "--no-recurse-submodules"}, options...)
	if prune {
		args = append(args, "--prune")
	}
	said, err := runPlain(ctx, root, Worktree{}.plainEnv(), append(args, "--", name)...)
	if err != nil {
		return plainError("fetch", err, said)
	}
	return nil
}

func (u Update) plain(ctx context.Context) (done Updated, err error) {
	ctx, cancel := context.WithTimeout(ctx, worktreeTime)
	defer cancel()
	for _, step := range u.steps() {
		said, err := runPlain(ctx, u.Root, Worktree{}.plainEnv(), step...)
		if err != nil {
			head, askErr := repogit.Ask(ctx, u.Root, "symbolic-ref", "--quiet", "HEAD")
			var exit *exec.ExitError
			if step[0] != "switch" || askErr != nil || strings.TrimSpace(head) != "refs/heads/"+u.Branch || !errors.As(err, &exit) {
				return done, plainError(step[0], err, said, "error: ")
			}
			// It has switched, and only its hook failed.
			done.Failed = append(done.Failed, ProgramFailed{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: exit.ExitCode(), Output: said})
		}
		done.Begun = true
	}
	return done, nil
}

// plainEnv is the user's own on their command line. In the daemon it's what an
// allowed hook has, without its settings for git.
func (w Worktree) plainEnv() []string {
	if w.UsersHooks {
		return os.Environ()
	}
	return slices.DeleteFunc((&looked{}).hookEnv(), func(entry string) bool {
		return strings.HasPrefix(entry, "GIT_CONFIG_") || strings.HasPrefix(entry, "GIT_PROXY_COMMAND=")
	})
}
