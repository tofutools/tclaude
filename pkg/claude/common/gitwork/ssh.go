package gitwork

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

// A repository's own core.sshCommand is the usual way to have another key for it.
// It's a command line like a filter's: used only when the operator has allowed it,
// and only to reach a remote with ssh. It runs in the work tree, as git does it.

// Fetched is what there is to say about a fetch, also about one that failed.
type Fetched struct {
	LeftOut []gitallow.Note
	Failed  []ProgramFailed
}

func (f *Fetched) add(more Fetched) {
	for _, note := range more.LeftOut {
		if !slices.Contains(f.LeftOut, note) { // one pull fetches several times
			f.LeftOut = append(f.LeftOut, note)
		}
	}
	f.Failed = append(f.Failed, more.Failed...)
}

// sshAlways: it can't ask anybody, and lends no server the user's keys, which
// their own configuration may do for all of them.
const sshAlways = " -o BatchMode=yes -o ForwardAgent=no"

// isSSH: git reaches this address with ssh.
func isSSH(address string) bool {
	scheme, _, found := strings.Cut(address, "://")
	if found {
		return slices.Contains([]string{"ssh", "git+ssh", "ssh+git"}, scheme)
	}
	host, _, colon := strings.Cut(address, ":")
	return colon && !strings.Contains(host, "/")
}

// sshProgram is the repository's own command, if it has one.
func (l *looked) sshProgram(ctx context.Context) (p gitallow.Program, ok bool, err error) {
	s, ok := l.get("core.sshcommand")
	if !ok || !s.Theirs || s.Value == "" {
		return p, false, nil
	}
	p = gitallow.Program{Repo: l.repository.Common, Kind: gitallow.SSHCommand, Name: "core.sshCommand",
		Origin: l.origin(s.Origin), Content: []byte(s.Value)}
	if err = l.addFile(ctx, &p); err != nil {
		return p, false, err
	}
	if l.sshNotHeld = !l.holds(p); l.sshNotHeld {
		return p, false, nil
	}
	return p, true, nil
}

// holds: what was allowed can't become something else, as far as the line's own
// words tell. A script of the repository is run from a copy; one that isn't in the
// commit has none, nor has a file of settings, which can name programs, too.
func (l *looked) holds(p gitallow.Program) bool {
	words := strings.Fields(strings.NewReplacer(`"`, "", "'", "").Replace(string(p.Content)))
	if at := fileWord(words); at >= 0 && p.File == "" && l.isOurs(words[at]) {
		return false
	}
	for i, word := range words {
		name, isSettings := strings.CutPrefix(word, "-F")
		if isSettings && name == "" && i+1 < len(words) {
			name = words[i+1]
		}
		if isSettings && l.isOurs(name) {
			return false
		}
	}
	return true
}

// isOurs: name is a file of the repository or its work tree.
func (l *looked) isOurs(name string) bool {
	if strings.HasPrefix(name, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return true
		}
		name = filepath.Join(home, strings.TrimPrefix(name, "~"))
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(l.root, name)
	}
	for _, folder := range []string{l.root, l.repository.Common} {
		if relative, err := filepath.Rel(folder, name); err == nil && filepath.IsLocal(relative) {
			return true
		}
	}
	return false
}

// sshOfRemotes is sshProgram when a remote is reached with ssh.
func (l *looked) sshOfRemotes(ctx context.Context) ([]gitallow.Program, error) {
	p, ok, err := l.sshProgram(ctx)
	if !ok || err != nil {
		return nil, err
	}
	for _, s := range l.settings {
		if name, isRemote := strings.CutPrefix(s.Key, "remote."); isRemote && strings.HasSuffix(name, ".url") {
			address, err := l.repository.Ask(ctx, "remote", "get-url", "--", strings.TrimSuffix(name, ".url"))
			if err == nil && isSSH(strings.TrimSuffix(address, "\n")) {
				return []gitallow.Program{p}, nil
			}
		}
	}
	return nil, nil
}

// useSSH finds out whether the repository's command may be used for this address.
func (t *transfer) useSSH(ctx context.Context, address string) error {
	t.ssh, t.sshWaits = nil, false
	if !isSSH(address) {
		return nil
	}
	t.sshNotHeld = false
	p, ok, err := t.sshProgram(ctx)
	if !ok || err != nil {
		return err
	}
	allowed, notes, err := gitallow.Check([]gitallow.Program{p})
	if err != nil {
		return err
	}
	if !allowed[0] {
		t.fetched.add(Fetched{LeftOut: notes})
		t.sshWaits = true
		return nil
	}
	line, err := (&copies{folder: filepath.Join(filepath.Dir(t.own.Dir), "ssh")}).withCopy(string(p.Content), p)
	if err != nil {
		return err
	}
	t.ssh = sshEnv(string(p.Content), line, t.root)
	if s, ok := t.get("ssh.variant"); ok {
		t.ssh = append(t.ssh, "GIT_SSH_VARIANT="+s.Value)
	}
	return nil
}

// onlyWords is a line to which an option can be added.
var onlyWords = regexp.MustCompile(`^[\w \t./%@:=,+~"'-]+$`)

// sshEnv has the command as git takes it: in the folder where git would run it.
// Git tells by the first word how the program wants a port, so it's said here.
func sshEnv(configured, line, root string) []string {
	program := ""
	if words := strings.Fields(configured); len(words) > 0 {
		program = strings.ToLower(path.Base(strings.Trim(words[0], `"'`)))
	}
	if program == "ssh" && onlyWords.MatchString(configured) {
		line += sshAlways
	}
	env := []string{"GIT_SSH_COMMAND=cd " + shellQuoted(root) + " && " + line}
	if program == "ssh" || program == "plink" || program == "tortoiseplink" {
		env = append(env, "GIT_SSH_VARIANT="+program)
	}
	return env
}

// sshFailed keeps what the command printed for the operator, as it ran with their
// rights; an error can go to others.
func (t *transfer) sshFailed(err error, said string) string {
	failed := ProgramFailed{Kind: gitallow.SSHCommand, Name: "core.sshCommand", ExitCode: -1, Output: said}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		failed.ExitCode = exit.ExitCode()
	}
	t.fetched.add(Fetched{Failed: []ProgramFailed{failed}})
	return "it was reached with this repository's core.sshCommand"
}
