package gitwork

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// ProgramFailed is an allowed program that didn't do its work. What it was for
// is there all the same: a worktree stays.
type ProgramFailed struct {
	Kind     gitallow.Kind `json:"kind"`
	Name     string        `json:"name"`
	ExitCode int           `json:"exit_code"` // -1: it didn't start, or was stopped
	// Output is for this machine's operator only, whose rights it ran with. So
	// it's in no JSON but OperatorView's.
	Output string `json:"-"`
}

// ProgramFailedOutput is ProgramFailed with what the program printed.
type ProgramFailedOutput struct {
	ProgramFailed
	Output string `json:"output,omitempty"`
}

// OperatorView is for an answer that goes to this machine's operator and nobody
// else: no agent, no linked machine, no log.
func OperatorView(failed []ProgramFailed) []ProgramFailedOutput {
	var out []ProgramFailedOutput
	for _, f := range failed {
		out = append(out, ProgramFailedOutput{ProgramFailed: f, Output: f.Output})
	}
	return out
}

// programTime is the most that a hook gets; it may install what a project needs.
var programTime = 5 * time.Minute

// copies are the allowed programs as files of ours, so that what runs is what
// was allowed, whatever becomes of the repository's.
type copies struct {
	folder string
	count  int
}

func (c *copies) add(content []byte) (string, error) {
	if err := os.MkdirAll(c.folder, 0o700); err != nil {
		return "", err
	}
	c.count++
	name := filepath.Join(c.folder, strconv.Itoa(c.count))
	return name, os.WriteFile(name, content, 0o700)
}

// line is a program's command line, with the copy in place of its file.
func (c *copies) line(p gitallow.Program) (string, error) {
	line := string(p.Content)
	if p.File == "" {
		return line, nil
	}
	name, err := c.add(p.FileContent)
	if err != nil {
		return "", err
	}
	// addFile found it as a word of a line without quotes.
	words := strings.Fields(line)
	for i, word := range words {
		if word == p.File {
			words[i] = "'" + strings.ReplaceAll(name, "'", `'\''`) + "'"
			break
		}
	}
	return strings.Join(words, " "), nil
}

// runHook runs an allowed hook in dir, outside of the sandbox, as git would.
func (c *copies) runHook(ctx context.Context, p gitallow.Program, dir string, args ...string) *ProgramFailed {
	failed := &ProgramFailed{Kind: p.Kind, Name: p.Name, ExitCode: -1}
	var argv []string
	if strings.Contains(p.Name, " ") { // of the configuration: a command line
		line, err := c.line(p)
		if err != nil {
			failed.Output = err.Error()
			return failed
		}
		argv = commandLine(line, args)
	} else {
		name, err := c.add(p.Content)
		if err != nil {
			failed.Output = err.Error()
			return failed
		}
		argv = append([]string{name}, args...)
	}
	return failed.run(ctx, dir, argv)
}

func commandLine(line string, args []string) []string {
	return append([]string{"/bin/sh", "-c", line + ` "$@"`, line}, args...)
}

// run runs one of the user's own.
func (h usersHook) run(ctx context.Context, dir string, args ...string) *ProgramFailed {
	argv := append([]string{h.file}, args...)
	if h.file == "" {
		argv = commandLine(h.line, args)
	}
	return (&ProgramFailed{Kind: gitallow.Hook, Name: h.name, ExitCode: -1}).run(ctx, dir, argv)
}

// run runs a program, and returns failed when it was so.
func (failed *ProgramFailed) run(ctx context.Context, dir string, argv []string) *ProgramFailed {
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	out := &lastOf{limit: 16 << 10}
	start := func() error {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, hookEnv()
		cmd.Stdout, cmd.Stderr = out, out
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // to stop all that it started
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 2 * time.Second
		return cmd.Run()
	}
	err := start()
	if errors.Is(err, syscall.ENOEXEC) { // no #! line: git gives it to the shell
		argv = append([]string{"/bin/sh"}, argv...)
		err = start()
	}
	if err == nil || errors.Is(err, exec.ErrWaitDelay) { // what it left running is its own matter
		return nil
	}
	failed.Output = string(out.text)
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		failed.Output += "\n" + ctx.Err().Error()
	case errors.As(err, &exit):
		failed.ExitCode = exit.ExitCode()
	default:
		failed.Output += err.Error()
	}
	return failed
}

// hookEnv has nothing of the daemon's own, and no GIT_…: git names the hook of a
// new worktree none either.
func hookEnv() []string {
	env := repogit.Env()
	for _, name := range []string{"USER", "LOGNAME", "SHELL", "LANG"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// lastOf keeps the end of what is written.
type lastOf struct {
	limit int
	text  []byte
}

func (l *lastOf) Write(p []byte) (int, error) {
	l.text = append(l.text, p...)
	if over := len(l.text) - l.limit; over > 0 {
		l.text = append(l.text[:0], l.text[over:]...)
	}
	return len(p), nil
}
