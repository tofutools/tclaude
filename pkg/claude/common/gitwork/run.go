package gitwork

import (
	"context"
	"errors"
	"io"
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
	env    []string // for hooks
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
	words := strings.Fields(line) // of a line without quotes; see addFile
	words[fileWord(words)] = shellQuoted(name)
	return strings.Join(words, " "), nil
}

func shellQuoted(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// alone is a filter that runs outside of the work tree, and where it says that it
// failed, and why.
type alone struct{ name, exit, said string }

// runAlone makes a line, a filter of the user's own, run in an empty folder of
// ours. Nobody was asked about it, and in the new worktree a name in it could be
// a file of the repository's. Git's answers are the same there, as it tells its
// programs where the repository is.
func (l *looked) runAlone(own *repogit.Own, name, line string) (string, error) {
	// Beside our git directory, so that no filter can put something there.
	parent := filepath.Dir(own.Dir)
	empty := filepath.Join(parent, "empty")
	if len(l.alone) == 0 {
		if err := os.Mkdir(empty, 0o500); err != nil {
			return "", err
		}
	}
	out := filepath.Join(own.Dir, "alone")
	if err := os.MkdirAll(out, 0o700); err != nil {
		return "", err
	}
	at := filepath.Join(out, strconv.Itoa(len(l.alone)))
	a := alone{name: name, exit: at + ".exit", said: at + ".said"}
	l.alone = append(l.alone, a)
	return "cd " + shellQuoted(empty) + " && (" + line + "\n) 2>>" + shellQuoted(a.said) +
		" || { echo $? >" + shellQuoted(a.exit) + "; exit 1; }", nil
}

// failedAlone are those of them that failed. Their files are as stored.
func (l *looked) failedAlone() (failed []ProgramFailed) {
	for _, a := range l.alone {
		exit, err := os.ReadFile(a.exit)
		if err != nil {
			continue
		}
		f := ProgramFailed{Kind: gitallow.Filter, Name: a.name, ExitCode: -1,
			Output: "This filter runs in an empty folder, not in the worktree.\n"}
		if code, err := strconv.Atoi(strings.TrimSpace(string(exit))); err == nil {
			f.ExitCode = code
		}
		if said, err := os.Open(a.said); err == nil {
			end := &lastOf{limit: 16 << 10}
			_, _ = io.Copy(end, said)
			_ = said.Close()
			f.Output += string(end.text)
		}
		failed = append(failed, f)
	}
	return failed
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
	return failed.run(ctx, dir, c.env, argv)
}

func commandLine(line string, args []string) []string {
	return append([]string{"/bin/sh", "-c", line + ` "$@"`, line}, args...)
}

// run runs one of the user's own.
func (h usersHook) run(ctx context.Context, dir string, env []string, args ...string) *ProgramFailed {
	argv := append([]string{h.file}, args...)
	if h.file == "" {
		argv = commandLine(h.line, args)
	}
	return (&ProgramFailed{Kind: gitallow.Hook, Name: h.name, ExitCode: -1}).run(ctx, dir, env, argv)
}

// run runs a program, and returns failed when it was so.
func (failed *ProgramFailed) run(ctx context.Context, dir string, env, argv []string) *ProgramFailed {
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	out := &lastOf{limit: 16 << 10}
	start := func() error {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, env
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

// programSettings are the settings with one value that name a program which a git
// may start in a hook, and what holds when the user has none.
var programSettings = [][2]string{
	{"core.fsmonitor", "false"}, {"core.sshcommand", "ssh"}, {"core.askpass", ""},
	{"core.pager", "cat"}, {"core.editor", "false"}, {"sequence.editor", "false"}, {"core.alternaterefscommand", ""},
	{"interactive.difffilter", ""}, {"gpg.program", "gpg"}, {"gpg.openpgp.program", "gpg"},
	{"gpg.x509.program", "gpgsm"}, {"gpg.ssh.program", "ssh-keygen"}, {"gpg.ssh.defaultkeycommand", ""},
	{"gc.recentobjectshook", ""}, {"gc.auto", "0"}, {"maintenance.auto", "false"},
}

// hookEnv has nothing of the daemon's own, and none of the GIT_… that tell where
// the repository is: git names the hook of a new worktree none either.
//
// A git that the hook starts reads the repository's configuration, and asks
// nobody. The usual programs that this can name are the user's for it, or none.
// That's a help and no bound: whoever allows a hook allows what it calls, also
// the repository's other hooks, its scripts and its filters.
func (l *looked) hookEnv() []string {
	env := repogit.Env()
	for _, name := range []string{"USER", "LOGNAME", "SHELL", "LANG"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	count := 0
	set := func(key, value string) {
		n := strconv.Itoa(count)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+key, "GIT_CONFIG_VALUE_"+n+"="+value)
		count++
	}
	users := &looked{settings: l.users()}
	for _, p := range programSettings {
		value := p[1]
		if s, ok := users.get(p[0]); ok {
			value = s.Value
		}
		set(p[0], value)
	}
	// Git has no value for "none", and fails with an empty one.
	if s, ok := users.get("diff.external"); ok {
		set("diff.external", s.Value)
	} else if _, ok := l.get("diff.external"); ok {
		set("diff.external", "")
	}
	set("credential.helper", "") // forgets the ones before
	for _, s := range users.settings {
		if strings.HasPrefix(s.Key, "credential.") && strings.HasSuffix(s.Key, ".helper") {
			set(s.Key, s.Value)
		}
	}
	// Of this one git takes the first that it finds, so no setting goes before the
	// repository's.
	proxy, _ := users.get("core.gitproxy")
	return append(env, "GIT_PROXY_COMMAND="+proxy.Value, "GIT_CONFIG_COUNT="+strconv.Itoa(count))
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
