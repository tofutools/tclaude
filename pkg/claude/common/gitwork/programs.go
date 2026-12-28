// Package gitwork does the work in a repository that writes files of a work
// tree, outside of a sandbox: what the repository names to be run then, runs only
// when the operator allowed exactly that; see gitallow. The settings are read
// beforehand and handed to git as values, so none can change on the way; see
// repogit.Own.
package gitwork

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// ForWorktree names what making a worktree in the repository would run: the
// post-checkout hooks, and the filters of the repository's own configuration that
// its attributes use. root is the repository's work tree, or its git directory
// for a bare one. A new worktree's commit isn't known yet, so it's HEAD's that
// is looked at.
func ForWorktree(ctx context.Context, root string) ([]gitallow.Program, error) {
	return programsOf(ctx, root, false, "post-checkout")
}

func programsOf(ctx context.Context, root string, pull bool, events ...string) (programs []gitallow.Program, err error) {
	repository, err := repogit.Look(ctx, root)
	if err != nil {
		return nil, err
	}
	l, err := look(ctx, repository, "HEAD")
	if err != nil {
		return nil, err
	}
	l.root = root
	if err := l.findFilters(ctx); err != nil {
		return nil, err
	}
	for _, event := range events {
		hooks, err := l.hooks(ctx, event)
		if err != nil {
			return nil, err
		}
		programs = append(programs, hooks...)
	}
	for _, f := range l.filters {
		if f.theirs && !f.lfs {
			programs = append(programs, f.program)
		}
	}
	// Making a worktree fetches only what the repository leaves elsewhere.
	if pull || l.promisor() != "" || slices.ContainsFunc(l.filters, func(f filter) bool { return f.lfs }) {
		ssh, err := l.sshOfRemotes(ctx)
		if err != nil {
			return nil, err
		}
		programs = append(programs, ssh...)
	}
	return programs, nil
}

// looked is a repository as it's found once, and one of its commits.
type looked struct {
	repository repogit.Repository
	root       string // the work tree that was asked in
	fetched    Fetched
	sshNotHeld bool // see holds
	settings   []repogit.Setting
	commit     string                     // "" without any
	others     []string                   // more commits whose filters count
	filters    []filter                   // those in use
	ran        []ran                      // see filterCommand
	notRun     []ProgramFailed            // of the user's, for their nameInCommand
	perTree    []byte                     // the settings for the new worktree alone; see sparseOf
	lockable   bool                       // the attributes name files that LFS keeps read-only
	mayFetch   func(address string) error // see Worktree.MayFetch; nil is a yes
}

// filter is one line of a filter.<name>.
type filter struct {
	name     string
	theirs   bool // from the repository's own configuration
	lfs      bool // Git LFS's usual line, which nobody is asked about
	process  bool // it's .process and not .smudge
	required bool
	program  gitallow.Program
}

// look reads the settings and finds the commit; findFilters needs its files.
func look(ctx context.Context, repository repogit.Repository, revision string) (*looked, error) {
	l := &looked{repository: repository}
	var err error
	if l.settings, err = repository.Settings(ctx); err != nil {
		return nil, err
	}
	// An error is a repository without a commit.
	if id, err := repository.Ask(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", revision+"^{commit}"); err == nil {
		l.commit = strings.TrimSpace(id)
	}
	return l, nil
}

// get is the value of a key that has only one, given in small letters but for a
// middle part.
func (l *looked) get(key string) (found repogit.Setting, ok bool) {
	for _, s := range l.settings {
		if s.Key == key {
			found, ok = s, true
		}
	}
	return found, ok
}

func (l *looked) findFilters(ctx context.Context) error {
	names := []string{}
	for _, s := range l.settings {
		name, isFilter := strings.CutPrefix(s.Key, "filter.")
		at := strings.LastIndex(name, ".")
		if !isFilter || at < 0 || (name[at:] != ".smudge" && name[at:] != ".process") || slices.Contains(names, name[:at]) {
			continue
		}
		names = append(names, name[:at])
	}
	if len(names) == 0 {
		return nil
	}
	used, err := l.usedFilters(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		if used != nil && !used[name] {
			continue
		}
		if found, err := l.addFilter(ctx, name, "process"); err != nil {
			return err
		} else if found { // git asks no other then
			continue
		}
		if found, err := l.addFilter(ctx, name, "smudge"); err != nil {
			return err
		} else if !found { // files are as they're stored
			continue
		}
		// The way in is needed too: git compares files that it has just written with
		// what is stored.
		if _, err := l.addFilter(ctx, name, "clean"); err != nil {
			return err
		}
	}
	return nil
}

func (l *looked) addFilter(ctx context.Context, name, way string) (found bool, err error) {
	key := "filter." + name + "." + way
	line, ok := l.get(key)
	if !ok || line.Value == "" {
		return false, nil
	}
	required, _ := l.get("filter." + name + ".required")
	f := filter{name: name, theirs: line.Theirs, process: way == "process", required: isTrue(required.Value),
		lfs: slices.Contains(lfsLines, line.Value)}
	f.program = gitallow.Program{Repo: l.repository.Common, Kind: gitallow.Filter, Name: key,
		Origin: l.origin(line.Origin), Content: []byte(line.Value)}
	f.program.NameInCommand = !f.process && nameInCommand(line.Value)
	if f.theirs && !f.lfs {
		if err := l.addFile(ctx, &f.program); err != nil {
			return false, err
		}
	}
	l.filters = append(l.filters, f)
	return true, nil
}

// lfsLines are what `git lfs install` writes.
var lfsLines = []string{
	"git-lfs filter-process", "git-lfs filter-process --skip",
	"git-lfs smudge -- %f", "git-lfs smudge --skip -- %f", "git-lfs clean -- %f",
}

func isTrue(value string) bool {
	switch strings.ToLower(value) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}

func (l *looked) origin(origin string) string {
	name := strings.TrimPrefix(origin, "file:")
	if relative, err := filepath.Rel(l.repository.Common, name); err == nil && filepath.IsAbs(name) && filepath.IsLocal(relative) {
		name = relative
	}
	if !filepath.IsAbs(name) {
		return path.Join(filepath.Base(l.repository.Common), name)
	}
	return name
}

var (
	namesFilter   = regexp.MustCompile(`(?:^|\s)filter=(\S+)`)
	namesLockable = regexp.MustCompile(`\slockable(?:\s|$)`)
	// simpleLine has nothing by which a shell makes something else of a word.
	simpleLine = regexp.MustCompile(`^[\w \t./%@:=,+-]+$`)
	// quotedName is the usual way to give the file's name.
	quotedName = strings.NewReplacer(`"%f"`, `%f`, `'%f'`, `%f`)
)

const (
	maxAttributeFiles = 2000
	maxAttributes     = 4 << 20
)

// usedFilters are the filters that the attributes name: those of the commit, of
// the repository and of the user. Nil is any: there is too much to look at.
func (l *looked) usedFilters(ctx context.Context) (map[string]bool, error) {
	used := map[string]bool{}
	add := func(text string) {
		l.lockable = l.lockable || namesLockable.MatchString(text)
		for _, found := range namesFilter.FindAllStringSubmatch(text, -1) {
			used[found[1]] = true
		}
	}
	own := []string{filepath.Join(l.repository.Common, "info", "attributes")}
	// The user's. One that the repository's configuration names isn't used: it can
	// be any file, and git tells what it can't read as attributes.
	users := &looked{settings: l.users()}
	if s, ok := users.get("core.attributesfile"); ok {
		name := s.Value
		if below, isHome := strings.CutPrefix(name, "~/"); isHome {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			name = filepath.Join(home, below)
		}
		if filepath.IsAbs(name) {
			own = append(own, name)
		}
	} else if folder, err := os.UserConfigDir(); err == nil {
		own = append(own, filepath.Join(folder, "git", "attributes"))
		if home, err := os.UserHomeDir(); err == nil {
			own = append(own, filepath.Join(home, ".config", "git", "attributes"))
		}
	}
	for _, name := range own {
		text, whole, err := readSmall(name)
		if err != nil {
			return nil, err
		}
		if !whole {
			return nil, nil
		}
		add(text)
	}
	if l.commit == "" {
		return used, nil
	}
	files, err := l.repository.Ask(ctx, "ls-tree", "-r", "-z", l.commit)
	if err != nil {
		return nil, err
	}
	for _, other := range l.others {
		more, err := l.repository.Ask(ctx, "ls-tree", "-r", "-z", other)
		if err != nil {
			return nil, err
		}
		files += more
	}
	ids, count := strings.Builder{}, 0
	for entry := range strings.SplitSeq(files, "\x00") {
		about, name, _ := strings.Cut(entry, "\t")
		if path.Base(name) != ".gitattributes" {
			continue
		}
		if fields := strings.Fields(about); len(fields) == 3 && fields[1] == "blob" {
			ids.WriteString(fields[2] + "\n")
			count++
		}
	}
	if count > maxAttributeFiles {
		return nil, nil
	}
	if count > 0 {
		text, err := l.repository.AskWith(ctx, ids.String(), "cat-file", "--batch")
		if err != nil {
			return nil, err
		}
		add(text)
	}
	return used, nil
}

// readSmall reads a file that may be missing; whole is false when it's something
// else than a file of a usual size.
func readSmall(name string) (text string, whole bool, err error) {
	// Not to wait for a pipe's other end.
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxAttributes {
		return "", false, nil
	}
	content, err := io.ReadAll(io.LimitReader(file, maxAttributes+1))
	return string(content), len(content) <= maxAttributes, err
}

// addFile puts in the file of the repository that a command line runs, as it is in
// the commit, whose files are what a new worktree has. Without one the line stands
// alone: what of the repository it may run besides isn't known, nor held fast.
func (l *looked) addFile(ctx context.Context, p *gitallow.Program) error {
	line := string(p.Content)
	if l.commit == "" || !simpleLine.MatchString(strings.ReplaceAll(quotedName.Replace(line), "~", "")) {
		return nil
	}
	words := strings.Fields(line)
	at := fileWord(words)
	if at < 0 {
		return nil
	}
	name := path.Clean(words[at])
	if path.IsAbs(name) || !filepath.IsLocal(name) || name == "." {
		return nil
	}
	content, found, tooLong, err := l.file(ctx, name, false)
	if found {
		p.File, p.FileContent, p.TooLong = words[at], content, tooLong
	}
	return err
}

// interpreters are programs whose first word is the file that they run.
var interpreters = []string{"sh", "bash", "dash", "ksh", "zsh", "python", "node", "ruby", "perl"}

func isInterpreter(word string) bool {
	return slices.Contains(interpreters, strings.TrimRight(path.Base(word), "0123456789.")) &&
		(path.IsAbs(word) || !strings.Contains(word, "/"))
}

// fileWord is the word of a command line that is the file it runs: the first when
// it's a path, or the one after an interpreter. It's -1 when that can't be told,
// or the shell looks for a program of that name. No other word is guessed at: it
// would show one file while another runs.
func fileWord(words []string) int {
	if len(words) == 0 {
		return -1
	}
	if isInterpreter(words[0]) {
		if len(words) > 1 && !strings.HasPrefix(words[1], "-") {
			return 1
		}
		return -1
	}
	if strings.Contains(words[0], "/") && !strings.HasPrefix(words[0], "~") && !strings.Contains(words[0], "=") {
		return 0
	}
	return -1
}

// file is a file of the commit, or its beginning; an executable one only, if
// asked so.
func (l *looked) file(ctx context.Context, name string, executable bool) (content []byte, found, tooLong bool, err error) {
	if l.commit == "" {
		return nil, false, false, nil
	}
	entry, err := l.repository.Ask(ctx, "--literal-pathspecs", "ls-tree", "-z", "-l", l.commit, "--", name)
	if err != nil {
		return nil, false, false, err
	}
	fields := strings.Fields(entry)
	if len(fields) < 5 || (fields[0] != "100755" && (executable || fields[0] != "100644")) {
		return nil, false, false, nil
	}
	if len(fields[3]) > 8 { // more than 99 MB, which isn't read at all
		return nil, true, true, nil
	}
	text, err := l.repository.Ask(ctx, "cat-file", "blob", fields[2])
	if err != nil {
		return nil, false, false, err
	}
	if len(text) > gitallow.MaxContent {
		return []byte(text[:gitallow.MaxContent]), true, true, nil
	}
	return []byte(text), true, false, nil
}
