package gitwork

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	// Shown: it went to Worktree.Terminal already.
	Shown bool `json:"-"`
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
	hooks  surroundings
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

// withCopy is a program's command line, with the copy in place of its file.
func (c *copies) withCopy(line string, p gitallow.Program) (string, error) {
	if p.File == "" {
		return line, nil
	}
	name, err := c.add(p.FileContent)
	if err != nil {
		return "", err
	}
	words := strings.Fields(line) // plain ones; see addFile
	words[fileWord(words)] = shellQuoted(name)
	return strings.Join(words, " "), nil
}

func shellQuoted(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// runHook runs an allowed hook in dir, outside of the sandbox, as git would.
func (c *copies) runHook(ctx context.Context, p gitallow.Program, dir string, args ...string) *ProgramFailed {
	failed := &ProgramFailed{Kind: p.Kind, Name: p.Name, ExitCode: -1}
	var argv []string
	if strings.Contains(p.Name, " ") { // of the configuration: a command line
		line, err := c.withCopy(string(p.Content), p)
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
	return failed.run(ctx, dir, c.hooks, argv)
}

// surroundings are what a hook runs in besides its folder.
type surroundings struct {
	env      []string
	terminal io.Writer // the user's, who sees what it prints as it comes; or nil
}

func commandLine(line string, args []string) []string {
	return append([]string{"/bin/sh", "-c", line + ` "$@"`, line}, args...)
}

// run runs one of the user's own.
func (h usersHook) run(ctx context.Context, dir string, in surroundings, args ...string) *ProgramFailed {
	argv := append([]string{h.file}, args...)
	if h.file == "" {
		argv = commandLine(h.line, args)
	}
	return (&ProgramFailed{Kind: gitallow.Hook, Name: h.name, ExitCode: -1}).run(ctx, dir, in, argv)
}

// run runs a program, and returns failed when it was so.
func (failed *ProgramFailed) run(ctx context.Context, dir string, in surroundings, argv []string) *ProgramFailed {
	if in.terminal == nil { // there the user sees it, and has Ctrl-C
		limited, cancel := context.WithTimeout(ctx, programTime)
		defer cancel()
		ctx = limited
	}
	out := &lastOf{limit: 16 << 10}
	start := func() error {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, in.env
		cmd.Stdout, cmd.Stderr = out, out
		if in.terminal != nil { // where Ctrl-C stops them all
			to := io.MultiWriter(out, in.terminal)
			cmd.Stdout, cmd.Stderr = to, to
		} else {
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // to stop all that it started
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		}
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
	failed.Output, failed.Shown = string(out.text), in.terminal != nil && len(out.text) > 0
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		if failed.Shown {
			failed.Output, failed.Shown = "", false
		}
		failed.Output += "\n" + ctx.Err().Error()
	case errors.As(err, &exit):
		failed.ExitCode = exit.ExitCode()
	default:
		failed.Output, failed.Shown = failed.Output+err.Error(), false
	}
	return failed
}

// network are the variables that lead to a network, as behind a company's proxy.
var network = []string{
	"http_proxy", "https_proxy", "all_proxy", "no_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "GIT_SSL_CAINFO", "GIT_SSL_CAPATH", "NODE_EXTRA_CA_CERTS",
}

// logins are the variables by which a credential helper of the user's finds what it
// keeps. Only the network step has them, where nothing of the repository's runs.
var logins = []string{
	"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "XDG_DATA_HOME", "USER", "LOGNAME",
	"GH_CONFIG_DIR", "GH_HOST", "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN",
	"GNUPGHOME", "PASSWORD_STORE_DIR", "GCM_CREDENTIAL_STORE",
}

// fromEnv are those of these variables that are set here.
func fromEnv(names ...string) (env []string) {
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// language is the user's, in place of the one in which we read git's answers.
func language() (env []string) {
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "LC_") || strings.HasPrefix(entry, "LANG=") || strings.HasPrefix(entry, "LANGUAGE=") {
			env = append(env, entry)
		}
	}
	return env
}

// programEnv is for a program that does something for the user: what they have
// for it, and nothing of the daemon's own.
func programEnv() []string {
	env := slices.DeleteFunc(repogit.Env(), func(entry string) bool { return strings.HasPrefix(entry, "LC_ALL=") })
	return slices.Concat(env, language(), fromEnv("USER", "LOGNAME", "SHELL"), fromEnv(network...))
}

// usersEnv is all that the user has in their terminal, for a program in dir. As
// with git, what says where another repository is stays out.
func usersEnv(dir string) []string {
	return append(slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX", "PWD"}, name)
	}), "PWD="+dir)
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
	env := programEnv()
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
