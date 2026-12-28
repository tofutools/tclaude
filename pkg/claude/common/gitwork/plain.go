package gitwork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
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
	said := &lastOf{limit: 16 << 10}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = w.Root, w.plainEnv()
	cmd.Stdout, cmd.Stderr = said, said
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // to stop all that it started
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	added := Added{Path: w.Path}
	if err == nil || errors.Is(err, exec.ErrWaitDelay) { // what it left running is its own matter
		return added, nil
	}
	if ctx.Err() != nil {
		return Added{}, ctx.Err()
	}
	// Git takes back a worktree that it couldn't make, but not for its hook.
	var exit *exec.ExitError
	if _, statErr := os.Lstat(filepath.Join(w.Path, ".git")); statErr == nil && errors.As(err, &exit) {
		added.Failed = []ProgramFailed{{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: exit.ExitCode(), Output: string(said.text)}}
		return added, nil
	}
	// What programs printed is for the operator alone, and an error goes anywhere.
	var why []string
	for line := range strings.Lines(string(said.text)) {
		if strings.HasPrefix(line, "fatal: ") {
			why = append(why, strings.TrimSpace(line))
		}
	}
	return Added{}, fmt.Errorf("git worktree add: %w: %s", err, strings.Join(why, "; "))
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
