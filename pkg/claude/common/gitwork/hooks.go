package gitwork

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

// lfsHook is what `git lfs install` writes, in its several versions: only the
// words of its message are free, and those can't end their quotes. Nobody is
// asked about it, and it isn't run either: all that it does for a new worktree is
// to make files read-only that LFS can lock. See fetchLFS.
var lfsHook = regexp.MustCompile("^#!/bin/sh\n" +
	"command -v git-lfs >/dev/null 2>&1 \\|\\| \\{ (?:echo|printf) >&2(?: \"(?:[^\"`$\\\\]|\\\\n)*\")+; exit 2; \\}\n" +
	"git lfs [a-z-]+ \"\\$@\"\n?$")

// hooks are the repository's hooks for an event, as git would run them: those of
// its configuration (git 2.54 and newer), then the file in the hooks folder. Git
// runs no file that isn't executable, so it isn't named either.
func (l *looked) hooks(ctx context.Context, event string) ([]gitallow.Program, error) {
	configured, err := l.configuredHooks(ctx, event)
	if err != nil {
		return nil, err
	}
	var programs []gitallow.Program
	for _, h := range configured {
		if h.theirs {
			programs = append(programs, h.Program)
		}
	}
	file, err := l.hookFile(ctx, event)
	if err != nil {
		return nil, err
	}
	if file != nil && !lfsHook.Match(file.Content) {
		programs = append(programs, *file)
	}
	return programs, nil
}

func (l *looked) hookFile(ctx context.Context, event string) (*gitallow.Program, error) {
	p := gitallow.Program{Repo: l.repository.Common, Kind: gitallow.Hook, Name: event}
	named, ok := l.get("core.hookspath")
	if !ok || named.Value == "" {
		p.Origin = path.Join(filepath.Base(l.repository.Common), "hooks", event)
		return readHook(p, filepath.Join(l.repository.Common, "hooks", event))
	}
	folder := named.Value
	if !filepath.IsAbs(folder) && !strings.HasPrefix(folder, "~") {
		// It's meant in the work tree, and so the new one's.
		name := path.Join(folder, event)
		if !filepath.IsLocal(name) {
			return nil, nil
		}
		content, found, tooLong, err := l.file(ctx, name, true)
		if err != nil || !found {
			return nil, err
		}
		p.Origin, p.Content, p.TooLong = name, content, tooLong
		return &p, nil
	}
	if !named.Theirs {
		return nil, nil // see usersHooks
	}
	expanded, err := l.repository.Ask(ctx, "config", "--file", filepath.Join(l.repository.Common, "config"), "--type=path", "--get", "core.hooksPath")
	if err != nil { // it's in a file that this one includes
		if strings.HasPrefix(folder, "~") {
			return nil, errors.New("can't tell which folder core.hooksPath names: " + folder)
		}
		expanded = folder
	}
	p.Origin = filepath.Join(strings.TrimSuffix(expanded, "\n"), event)
	return readHook(p, p.Origin)
}

// usersHooks are the user's own for an event: they run where they are, and nobody
// is asked. A file that git would look for in the work tree isn't among them,
// whoever names the folder: it's the repository's.
func (l *looked) usersHooks(ctx context.Context, event string) ([]usersHook, error) {
	configured, err := l.configuredHooks(ctx, event)
	if err != nil {
		return nil, err
	}
	var hooks []usersHook
	for _, h := range configured {
		if !h.theirs {
			hooks = append(hooks, usersHook{name: h.Name, line: string(h.Content)})
		}
	}
	named, ok := l.get("core.hookspath")
	if !ok || named.Theirs {
		return hooks, nil
	}
	folder := named.Value
	if below, isHome := strings.CutPrefix(folder, "~/"); isHome {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		folder = filepath.Join(home, below)
	}
	if !filepath.IsAbs(folder) {
		return hooks, nil
	}
	name := filepath.Join(folder, event)
	if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		hooks = append(hooks, usersHook{name: event, file: name})
	}
	return hooks, nil
}

// usersHook is one of the user's: a command line, or a file.
type usersHook struct{ name, line, file string }

// readHook reads a hook's file, which may be a link, as git would run it too.
func readHook(p gitallow.Program, name string) (*gitallow.Program, error) {
	// Not to wait for a pipe's other end.
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil, nil
	}
	if p.Content, err = io.ReadAll(io.LimitReader(file, gitallow.MaxContent+1)); err != nil {
		return nil, err
	}
	if len(p.Content) > gitallow.MaxContent {
		p.Content, p.TooLong = p.Content[:gitallow.MaxContent], true
	}
	return &p, nil
}

// configured is a hook of the configuration: the repository's, or the user's own.
type configured struct {
	gitallow.Program
	theirs bool
}

func (l *looked) configuredHooks(ctx context.Context, event string) ([]configured, error) {
	type hook struct {
		name, command, origin string
		theirs, off           bool
		events                []string
	}
	var hooks []*hook
	for _, s := range l.settings {
		name, isHook := strings.CutPrefix(s.Key, "hook.")
		at := strings.LastIndex(name, ".")
		if !isHook || at < 0 {
			continue
		}
		i := slices.IndexFunc(hooks, func(h *hook) bool { return h.name == name[:at] })
		if i < 0 {
			i = len(hooks)
			hooks = append(hooks, &hook{name: name[:at]})
		}
		h := hooks[i]
		switch name[at:] {
		case ".command":
			h.command, h.origin, h.theirs = s.Value, s.Origin, h.theirs || s.Theirs
		case ".enabled":
			h.theirs = h.theirs || (h.off && s.Theirs && isTrue(s.Value))
			h.off = !isTrue(s.Value)
		case ".event":
			h.theirs = h.theirs || s.Theirs // who says when it runs, makes it run
			if s.Value == "" {
				h.events = nil
			} else {
				h.events = append(h.events, s.Value)
			}
		}
	}
	var programs []configured
	for _, h := range hooks {
		if h.command == "" || h.off || !slices.Contains(h.events, event) {
			continue
		}
		h.theirs = h.theirs || l.runsFileOfTheirs(ctx, h.command)
		// With the event, as in a file's name: allowed for one, it isn't for another.
		p := gitallow.Program{Repo: l.repository.Common, Kind: gitallow.Hook, Name: event + " hook." + h.name + ".command",
			Origin: l.origin(h.origin), Content: []byte(h.command)}
		if h.theirs {
			if err := l.addFile(ctx, &p); err != nil {
				return nil, err
			}
		}
		programs = append(programs, configured{p, h.theirs})
	}
	if len(programs) == 0 {
		return nil, nil
	}
	// An older git knows no such hooks, and doesn't run them.
	if known, err := l.gitIsAtLeast(ctx, 2, 54); err != nil || !known {
		return nil, err
	}
	return programs, nil
}

// gitIsAtLeast asks for the version, and not whether git knows a command: one
// that it doesn't know it looks for among the aliases, the repository's too.
func (l *looked) gitIsAtLeast(ctx context.Context, major, minor int) (bool, error) {
	said, err := l.repository.Ask(ctx, "version")
	if err != nil {
		return false, err
	}
	var is, sub int
	if _, err := fmt.Sscanf(said, "git version %d.%d", &is, &sub); err != nil {
		return false, fmt.Errorf("git says of its version %q", strings.TrimSpace(said))
	}
	return is > major || (is == major && sub >= minor), nil
}
