// Package repogit runs git in a repository that decides nothing about the
// machine: .git/config, hooks and .gitattributes can each name a program, and
// an agent can write all three. What such a repository may not decide stands
// here once, in Pins, for the git proxy and for every local question.
package repogit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/gitstore"
)

// Pins are the settings, as key=value for git's -c, that no repository
// decides: -c wins over every configuration file. hooksDir is where hooks are
// looked for, an empty directory or os.DevNull.
//
// Not everything has such a setting. A content filter (filter.<name>.clean,
// .smudge, .process) has any name, so a command that reads or writes files of
// the working tree is not safe with Pins alone; HasChanges is there for the
// commonest of them, status.
func Pins(hooksDir string) []string {
	return []string{
		"core.hooksPath=" + hooksDir, // pre-push, reference-transaction, ...
		"core.fsmonitor=false",
		"core.alternateRefsCommand=",
		// core.askPass runs a program to obtain a credential, and git consults
		// it BEFORE the terminal — so GIT_TERMINAL_PROMPT=0 does not close it,
		// and clearing GIT_ASKPASS/SSH_ASKPASS from the environment only
		// removes the env-var route.
		"core.askPass=",
		"core.gitProxy=",
		"core.editor=false",
		"core.pager=cat",
		"gpg.program=false",
		"diff.external=",
		// A submodule has a configuration of its own, which nobody looked at.
		"fetch.recurseSubmodules=no",
		"push.recurseSubmodules=no",
		"submodule.recurse=false",
		// Never start background maintenance inside an agent's repository.
		"gc.auto=0",
		"maintenance.auto=false",
		gitstore.NoMultiPackIndex,
		// An empty value clears the LIST of helpers configured so far. A
		// caller that needs the operator's own adds them after this.
		"credential.helper=",
	}
}

// Env is the environment of such a git, built from scratch rather than
// filtered: that is what guarantees that every GIT_CONFIG_*, GIT_SSH*,
// GIT_ASKPASS, GIT_EXTERNAL_DIFF, GIT_PROXY_COMMAND and GH_* value the daemon
// happens to hold is absent.
func Env() []string {
	env := []string{
		// LC_ALL=C keeps git's porcelain-adjacent output stable for parsing.
		"LC_ALL=C",
		// Never prompt on the daemon's terminal for a username/password.
		"GIT_TERMINAL_PROMPT=0",
		// Nor in a window: Git Credential Manager, if it's the user's helper.
		"GCM_INTERACTIVE=never",
	}
	for _, name := range []string{
		"PATH",   // git needs its helper binaries (git-remote-https, ssh)
		"HOME",   // ~/.gitconfig, ~/.ssh/config — operator-owned
		"TMPDIR", // git writes temporary pack files
		// XDG_CONFIG_HOME must be forwarded for the same reason HOME is: an
		// operator whose git config (and therefore credential.helper) lives
		// under a non-default XDG root would otherwise have it silently
		// dropped.
		"XDG_CONFIG_HOME",
		"SSH_AUTH_SOCK", // the preferred credential path: no secret in the child
	} {
		if v, ok := os.LookupEnv(name); ok && v != "" {
			if name == "PATH" {
				v = absolutePath(v)
			}
			env = append(env, name+"="+v)
		}
	}
	return env
}

// absolutePath leaves out what would be looked for in the folder where a program
// runs, such as ./bin: in a work tree that's the repository's.
func absolutePath(list string) string {
	return strings.Join(slices.DeleteFunc(filepath.SplitList(list), func(folder string) bool {
		return !filepath.IsAbs(folder)
	}), string(filepath.ListSeparator))
}

// Ask is Repository.Ask in the work tree dir: about its HEAD and its files.
func Ask(ctx context.Context, dir string, args ...string) (string, error) {
	return local(ctx, dir, args...)
}

// AskAll is Ask for a command that lists on stderr what it did or would do: it
// gives that back too, also with an error.
func AskAll(ctx context.Context, dir string, args ...string) (out, said string, err error) {
	return localAll(ctx, dir, nil, "", maxSaid, args...)
}

// local asks git something in dir that needs no network, and refuses it one:
// a partial clone would otherwise fetch what it lacks.
func local(ctx context.Context, dir string, args ...string) (string, error) {
	return localWith(ctx, dir, "", args...)
}

func localWith(ctx context.Context, dir, input string, args ...string) (string, error) {
	return localIn(ctx, dir, nil, input, args...)
}

func localIn(ctx context.Context, dir string, env []string, input string, args ...string) (string, error) {
	out, _, err := localAll(ctx, dir, env, input, 4<<10, args...)
	return out, err
}

func localCommand(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	argv := []string{"--no-pager"}
	for _, pin := range append(Pins(os.DevNull), "core.sshCommand=false", "core.untrackedCache=false") {
		argv = append(argv, "-c", pin)
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.Dir = dir
	cmd.Env = append(append(Env(), noTransport, newerNoFetch, "GIT_OPTIONAL_LOCKS=0"), env...)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func localAll(ctx context.Context, dir string, env []string, input string, mostSaid int, args ...string) (answer, said string, err error) {
	cmd := localCommand(ctx, dir, env, args...)
	cmd.Stdin = strings.NewReader(input)
	out, problem := atMost{left: maxOutput}, atMost{left: mostSaid}
	cmd.Stdout, cmd.Stderr = &out, &problem
	err = cmd.Run()
	if err == nil && out.more {
		err = errors.New("too long an answer")
	}
	// Only a warning to git, but then it hasn't seen all.
	if err == nil && strings.Contains(problem.text.String(), "could not open directory") {
		err = errors.New("not everything can be read")
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return "", problem.text.String(), fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(problem.text.String()))
	}
	return out.text.String(), problem.text.String(), nil
}

// noTransport goes before every protocol.<name>.allow. The one transport it
// allows can't be: any name of letters could be a helper, git-remote-<name>,
// which an alias can define, but no key in a configuration has a "_".
const noTransport = "GIT_ALLOW_PROTOCOL=_"

// newerNoFetch says the same to a git that knows it.
var newerNoFetch = "GIT_NO_LAZY_FETCH=1"

// NoFetch is the environment for another program that asks git local questions:
// git then fetches nothing, neither what a partial clone lacks. Not for an
// agent's session, whose git may fetch.
func NoFetch() []string { return []string{noTransport, newerNoFetch} }

const (
	maxOutput = 256 << 20
	maxSaid   = 4 << 20
)

// atMost keeps the beginning of what is written, and whether there was more.
type atMost struct {
	text bytes.Buffer // not embedded: its ReadFrom would go past the limit
	left int
	more bool
}

func (b *atMost) Write(p []byte) (int, error) {
	n := min(len(p), b.left)
	b.left -= n
	b.more = b.more || n < len(p)
	_, _ = b.text.Write(p[:n])
	return len(p), nil
}
