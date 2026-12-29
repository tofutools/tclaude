package repogit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/gitbound"
	"github.com/tofutools/tclaude/pkg/claude/common/gitstore"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
)

// own.go is for a git that writes in a repository. It gets a git directory of
// our own, in which only the refs and what else it needs are the repository's,
// through links. So nothing of the repository's configuration is read, whoever
// rewrites it meanwhile, and what git writes stays in the repository; see
// confine.

var plainKey = regexp.MustCompile(`^[0-9A-Za-z-]+$`)

// Repository is what has to be known of a repository for that.
type Repository struct {
	Common           string // where its refs are, also for a linked worktree
	Bare             bool
	ObjectFormat     string // "" is sha1
	LogAllRefUpdates string // core.logAllRefUpdates as it's written there
	SharedRepository string // core.sharedRepository
	objects          string // where git shall read them instead; see Options.Borrow
}

// Look reads that from the repository whose root dir is; see Find.
func Look(ctx context.Context, dir string) (Repository, error) {
	common, err := Find(ctx, dir)
	if err != nil {
		return Repository{}, err
	}
	r := Repository{Common: common}
	format, err := r.ask(ctx, "rev-parse", "--show-object-format")
	if err != nil {
		return Repository{}, err
	}
	r.ObjectFormat = strings.TrimSpace(format)
	r.LogAllRefUpdates = r.setting(ctx, "core.logAllRefUpdates")
	r.SharedRepository = r.setting(ctx, "core.sharedRepository")
	switch r.setting(ctx, "core.bare") {
	case "true", "yes", "on", "1":
		r.Bare = true
	case "":
		r.Bare = filepath.Base(common) != ".git"
	}
	return r, nil
}

// ask asks git a local question about this very directory, whatever stands in it
// meanwhile about another one.
func (r Repository) ask(ctx context.Context, args ...string) (string, error) {
	return localIn(ctx, r.Common, r.env(), "", args...)
}

func (r Repository) env() []string {
	env := []string{"GIT_DIR=" + r.Common, "GIT_COMMON_DIR=" + r.Common}
	if r.objects != "" {
		env = append(env, "GIT_OBJECT_DIRECTORY="+r.objects)
	}
	return env
}

// setting is "" when there is none, which is an error to git.
func (r Repository) setting(ctx context.Context, key string) string {
	value, _ := r.ask(ctx, "config", "--get", key)
	return strings.TrimSpace(value)
}

// Own is such a git directory.
type Own struct {
	Dir   string
	Umask string // for new files, as umask(1) reads it; "" is ours
	// NoLockWait: don't wait for somebody who holds the lock on the repository's
	// configuration. Otherwise it's a second, as with git 2.55 and newer.
	NoLockWait bool

	common     string
	repository *confine.Folder
	own        *confine.Folder
	reftable   bool
	made       bool             // the folder around Dir goes with Close
	objects    string           // see Options.Borrow
	stores     []gitstore.Store // with Options.Borrow
}

// Options say what an own git directory is for.
type Options struct {
	// Belongs, if there is one, says whether the repository's directory is the
	// right one, by the path without links of the folder that is open now.
	Belongs func(common string) bool
	Links   []string // what is to be linked, besides the refs and their logs
	Folders []string // those of the links that git may have to make first
	// Borrow, unless it's nil, are the folders of objects that git may read besides
	// the repository's own; when the repository borrows from another one, that's an
	// error. Git can't write single objects then. See gitstore.View.
	Borrow []string
	// Head: git shall see what the repository's own work tree has checked out,
	// also in the middle of a rebase or a bisect.
	Head bool
	// At, for OwnFor: its dir is a path without links, and has to be so still when
	// the repository is open.
	At bool
}

// Own makes the git directory dir, whose parent is there and ours; what was at
// dir goes.
func (r Repository) Own(dir string, o Options) (own *Own, err error) {
	repository, err := confine.Open(r.Common)
	if err != nil {
		return nil, fmt.Errorf("could not open the repository's git directory: %w", err)
	}
	own = &Own{Dir: dir, Umask: sharedUmask(r.SharedRepository), repository: repository}
	defer func() {
		if err != nil {
			_ = own.Close()
			own = nil
		}
	}()
	if own.common, err = repository.RealPath(); err != nil {
		return own, err
	}
	if o.Belongs != nil && !o.Belongs(own.common) {
		return own, &NotOwnError{own.common}
	}
	for _, name := range o.Folders {
		if err = repository.Mkdir(name); err != nil {
			return own, err
		}
	}
	links := append([]string{"refs"}, append(o.Folders, o.Links...)...)
	head := "ref: refs/heads/none\n" // HEAD can't be a link
	bare := true
	if o.Head {
		bare = r.Bare
		links = append(links, "rebase-merge", "rebase-apply", "BISECT_START", "BISECT_LOG")
		if head, err = readHead(repository); err != nil {
			return own, err
		}
	}
	extensions := ""
	if isDirectory(filepath.Join(own.common, "reftable")) && !isDirectory(filepath.Join(own.common, "refs", "heads")) {
		own.reftable = true
		extensions += "\trefStorage = reftable\n"
		links = append(links, "reftable") // the logs are in there
	} else {
		links = append(links, "logs", "packed-refs")
		// Git can't make this one through a link that leads nowhere yet.
		if err = repository.Mkdir("logs"); err != nil {
			return own, err
		}
	}
	if r.ObjectFormat != "" && r.ObjectFormat != "sha1" && plainSetting.MatchString(r.ObjectFormat) {
		extensions += "\tobjectFormat = " + r.ObjectFormat + "\n"
	}
	settings, version := "", 0
	if extensions != "" {
		settings, version = "[extensions]\n"+extensions, 1
	}
	settings += fmt.Sprintf("[core]\n\tbare = %t\n\trepositoryformatversion = %d\n", bare, version)
	// A bare repository has no logs by default, any other has.
	logs := map[bool]string{false: "true"}[r.Bare]
	if plainSetting.MatchString(r.LogAllRefUpdates) {
		logs = r.LogAllRefUpdates
	}
	if logs != "" {
		settings += "\tlogAllRefUpdates = " + logs + "\n"
	}
	if err = os.RemoveAll(dir); err != nil {
		return own, err
	}
	if err = os.Mkdir(dir, 0o700); err != nil {
		return own, err
	}
	for name, content := range map[string]string{"HEAD": head, "config": settings} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			return own, err
		}
	}
	for _, name := range links {
		if name == "objects" && o.Borrow != nil {
			if own.stores, err = gitstore.View(context.Background(), filepath.Join(dir, name), filepath.Join(own.common, name), o.Borrow); err != nil {
				return own, err
			}
			continue
		}
		if err = os.Symlink(filepath.Join(own.common, name), filepath.Join(dir, name)); err != nil {
			return own, err
		}
	}
	own.own, err = confine.Open(dir)
	return own, err
}

// readHead is HEAD's content: a branch's name or a commit's id.
func readHead(repository *confine.Folder) (string, error) {
	file, err := repository.OpenFile("HEAD")
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	head := make([]byte, 4<<10)
	n, err := io.ReadFull(file, head)
	if err == nil {
		return "", errors.New("the repository's HEAD is too long")
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	return string(head[:n]), nil
}

// NotOwnError: the repository's git directory isn't the one that was looked at.
type NotOwnError struct{ Common string }

func (e *NotOwnError) Error() string {
	return "the git directory " + e.Common + " isn't the one of this work tree"
}

var plainSetting = regexp.MustCompile(`^[0-9A-Za-z]{1,16}$`)

// Writes are the folders in which a git with this directory writes, for
// confine.Command.
func (o *Own) Writes() []*confine.Folder { return []*confine.Folder{o.repository, o.own} }

// bindReading makes cmd, which hasn't started, read and write only in the
// folders, and read besides these files and what the repository borrows from.
func (o *Own) bindReading(cmd *exec.Cmd, files []string, folders []*confine.Folder) error {
	if cmd.Err != nil {
		return cmd.Err
	}
	bounds := confine.Reading{Modes: true}
	for _, file := range files {
		bounds.Read = append(bounds.Read, confine.Place{Path: file})
	}
	for _, folder := range folders {
		place, err := folder.Place()
		if err != nil {
			return err
		}
		bounds.Write = append(bounds.Write, place)
	}
	if len(o.stores) > 1 { // the first is the repository's own
		if err := readable(&bounds, o.stores[1:]); err != nil {
			return err
		}
	}
	git, err := bound()
	if err != nil {
		return err
	}
	beside, err := os.MkdirTemp(filepath.Dir(o.Dir), "bounds")
	if err != nil {
		return err
	}
	start, err := gitbound.Start(context.Background(), filepath.Join(beside, "git"), git, bounds)
	if err != nil {
		return err
	}
	cmd.Args = slices.Concat(start, []string{cmd.Path}, cmd.Args[1:])
	cmd.Path = start[0]
	return nil
}

// bound is the git whose children gitbound binds.
func bound() (gitbound.Git, error) {
	path, err := exec.LookPath("git")
	return gitbound.Git{Path: path, Env: Env()}, err
}

func readable(bounds *confine.Reading, stores []gitstore.Store) error {
	for _, store := range stores {
		place, err := store.Place()
		if err != nil {
			return err
		}
		bounds.Read = append(bounds.Read, place)
	}
	return nil
}

// Programs makes git's folder of programs (GIT_EXEC_PATH) for a git directory of
// ours at dir that borrows from Objects: those of its children that read objects
// read only there and in dir. It's "" where the system can't see to that.
func (o *Own) Programs(ctx context.Context, dir string) (string, error) {
	bounds := confine.Reading{Write: []confine.Place{{Path: dir}}, Read: []confine.Place{{Path: o.Dir}}}
	if err := readable(&bounds, o.stores); err != nil {
		return "", err
	}
	git, err := bound()
	if err != nil {
		return "", err
	}
	programs := filepath.Join(dir, "programs")
	err = gitbound.Programs(ctx, programs, git, bounds)
	if errors.Is(err, confine.ErrUnavailable) {
		return "", nil
	}
	return programs, err
}

// OnlyCommit gives this directory a folder of objects with those of one commit,
// without its history, and says which one it is. For what reads there no bounds
// are needed. name is what the commit is asked for by; a tag comes along.
func (o *Own) OnlyCommit(ctx context.Context, commit, name string) (string, error) {
	objects := filepath.Join(o.Dir, "commit-objects")
	for _, name := range []string{"pack", "info"} {
		if err := os.MkdirAll(filepath.Join(objects, name), 0o700); err != nil {
			return "", err
		}
	}
	resolve := func(name string) (string, error) {
		id, err := o.RunWith(ctx, RunOptions{Given: true, Shown: true}, "rev-parse", "--verify", "--quiet", "--end-of-options", name)
		return strings.TrimSpace(id), err
	}
	id, err := resolve(name)
	if err != nil {
		return "", err
	}
	if is, err := resolve(id + "^{commit}"); err != nil || is != commit {
		return "", errors.Join(fmt.Errorf("%s is another commit by now", name), err)
	}
	// Git makes a pack where its objects are and moves it then. So this is where
	// they are, and it borrows from the others until the pack is there.
	borrows := filepath.Join(objects, "info", "alternates")
	if err := os.WriteFile(borrows, []byte(filepath.Join(o.Dir, "objects")+"\n"), 0o600); err != nil {
		return "", err
	}
	_, err = o.RunWith(ctx, RunOptions{Given: true, Shown: true, Env: []string{"GIT_OBJECT_DIRECTORY=" + objects},
		Input: strings.NewReader("--shallow " + commit + "\n" + commit + "\n" + id + "\n")},
		"pack-objects", "-q", "--revs", "--missing=allow-any", "--window=0", filepath.Join(objects, "pack", "pack"))
	return objects, errors.Join(err, os.Remove(borrows))
}

// Written is for after a git that wrote refs: others can read them again where
// the repository is shared.
func (o *Own) Written() error {
	if !o.reftable {
		return nil
	}
	return o.repository.ShareLike("reftable", "tables.list", ".ref")
}

// Close closes the folders, and removes the directory where OwnFor made it.
func (o *Own) Close() error {
	err := o.repository.Close()
	if o.own != nil {
		err = errors.Join(err, o.own.Close())
	}
	if o.made {
		err = errors.Join(err, os.RemoveAll(filepath.Dir(o.Dir)))
	}
	return err
}

// Objects is the folder through which git reads the repository's objects.
func (o *Own) Objects() string {
	if o.objects != "" {
		return o.objects
	}
	return filepath.Join(o.common, "objects")
}

// OwnFor makes one for the repository that dir lies in, among tclaude's private
// data, where no agent reads.
func OwnFor(ctx context.Context, dir string, o Options) (*Own, Repository, error) {
	repository, err := Look(ctx, dir)
	if err != nil {
		return nil, repository, err
	}
	if o.Belongs == nil {
		// Once more, about the folder that is open then.
		o.Belongs = func(common string) bool {
			if o.At {
				if real, err := filepath.EvalSymlinks(dir); err != nil || real != filepath.Clean(dir) {
					return false
				}
			}
			found, err := Find(ctx, dir)
			return err == nil && sameFolder(found, common)
		}
	}
	base := tclcommon.TclaudeDataDir()
	if base == "" {
		return nil, repository, errors.New("could not determine tclaude's private data directory")
	}
	base = filepath.Join(base, "git-own")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, repository, err
	}
	sweep(base)
	parent, err := os.MkdirTemp(base, "o")
	if err != nil {
		return nil, repository, err
	}
	own, err := repository.Own(filepath.Join(parent, "git"), o)
	if err != nil {
		return nil, repository, errors.Join(err, os.RemoveAll(parent))
	}
	own.made = true
	if o.Borrow != nil {
		repository.objects = filepath.Join(own.Dir, "objects")
		own.objects = repository.objects
	}
	return own, repository, nil
}

// sweep removes what a daemon left there that was stopped in between.
func sweep(base string) {
	entries, _ := os.ReadDir(base)
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(base, entry.Name()))
		}
	}
}

// Run runs git there, without a network. The error holds what git said.
func (o *Own) Run(ctx context.Context, args ...string) (string, error) {
	return o.RunWith(ctx, RunOptions{}, args...)
}

// RunOptions are for a git that does more than change refs.
type RunOptions struct {
	Folders []*confine.Folder // where it may write besides
	// Given: the user's and the system's settings are in the git directory's own
	// configuration already, so git reads no other.
	Given bool
	Input io.Reader
	Env   []string
	// GitDir is a work tree's own directory in the repository, where git has its
	// HEAD and index. All that is common is this one's, the configuration too.
	GitDir string
	// Program is run in git's place, with the same bounds.
	Program string
	// Shown: git reads only in the folders of this directory and the repository,
	// and in those that the repository borrows from; see Options.Borrow.
	Shown bool
	// Reads are files that it may read as well then.
	Reads []string
}

// RunWith is Run with options.
func (o *Own) RunWith(ctx context.Context, options RunOptions, args ...string) (string, error) {
	gitDir := o.Dir
	if options.GitDir != "" {
		gitDir = options.GitDir
	}
	argv := []string{"--no-pager", "--git-dir", gitDir}
	for _, pin := range append(Pins(os.DevNull), "core.sshCommand=false") {
		argv = append(argv, "-c", pin)
	}
	program := "git"
	if options.Program != "" {
		program, argv = options.Program, nil
	}
	cmd := exec.CommandContext(ctx, program, append(argv, args...)...)
	cmd.Dir, cmd.Stdin = o.Dir, options.Input
	// The first says so to the git that this one starts, too.
	cmd.Env = append(Env(), "GIT_COMMON_DIR="+o.Dir, noTransport, newerNoFetch)
	if options.Given {
		cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	}
	cmd.Env = append(cmd.Env, options.Env...)
	cmd.WaitDelay = 2 * time.Second
	if o.Umask != "" {
		if err := confine.Umask(cmd, o.Umask); err != nil {
			return "", err
		}
	}
	// Where it isn't possible at all, git runs all the same; the doctor says so.
	bind := confine.Command
	if options.Shown {
		bind = func(cmd *exec.Cmd, folders ...*confine.Folder) error {
			return o.bindReading(cmd, options.Reads, folders)
		}
	}
	if err := bind(cmd, append(o.Writes(), options.Folders...)...); err != nil && !errors.Is(err, confine.ErrUnavailable) {
		return "", err
	}
	out, problem := atMost{left: maxOutput}, atMost{left: 4 << 10}
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// Where this directory is, and the programs beside it, is nobody's business.
		said := strings.ReplaceAll(problem.text.String(), o.Dir, o.common)
		lines := slices.DeleteFunc(strings.Split(said, "\n"), func(line string) bool { return strings.Contains(line, filepath.Dir(o.Dir)) })
		said = strings.TrimSpace(strings.Join(lines, "\n"))
		return "", fmt.Errorf("%s %s: %w: %s", program, args[0], err, said)
	}
	if err := o.Written(); err != nil {
		// It has happened; at worst others can't read the refs.
		slog.Warn("git: could not share the updated refs", "repo", o.common, "error", err)
	}
	return out.text.String(), nil
}

// SetConfig sets a value in the repository's own configuration.
func (o *Own) SetConfig(ctx context.Context, key, value string) error {
	return o.editConfig(ctx, "--replace-all", key, value)
}

// editConfig runs `git config` with this option and these operands on a copy of
// the repository's configuration, under the lock that git takes for it, and puts
// the copy in its place. Git itself would open the file by its path, which may
// have become a link to another one meanwhile.
func (o *Own) editConfig(ctx context.Context, option string, operands ...string) error {
	// Beside our git directory: in there a filter can have put a link by now.
	folder, err := os.MkdirTemp(filepath.Dir(o.Dir), "edit")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(folder) }()
	may, err := confine.Open(folder)
	if err != nil {
		return err
	}
	defer func() { _ = may.Close() }()
	copied := filepath.Join(folder, "config")
	edit := func(old []byte) ([]byte, error) {
		if err := os.WriteFile(copied, old, 0o600); err != nil {
			return nil, err
		}
		if _, err := o.RunWith(ctx, RunOptions{Folders: []*confine.Folder{may}}, append([]string{"config", "--file", copied, option, "--"}, operands...)...); err != nil {
			return nil, err
		}
		return os.ReadFile(copied)
	}
	for until := time.Now().Add(time.Second); ; {
		err := o.repository.Edit("config", 0o644, edit)
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if o.NoLockWait || time.Now().After(until) {
			// As git says it; worktree.IsConfigLockError knows it by that.
			return fmt.Errorf("could not lock config file %s: File exists", filepath.Join(o.common, "config"))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// CopyTracking copies the settings by which git finds what a branch follows: what
// the remotes' branches are called here (remote.<name>.fetch), and whether a new
// one is rebased.
func (o *Own) CopyTracking(ctx context.Context, r Repository) error {
	text := ""
	switch rebase := r.setting(ctx, "branch.autoSetupRebase"); rebase {
	case "never", "local", "remote", "always":
		text = "[branch]\n\tautoSetupRebase = " + rebase + "\n"
	}
	// With none it's an error to git.
	found, _ := r.ask(ctx, "config", "--null", "--get-regexp", `^remote\..*\.fetch$`)
	seen := map[string]bool{}
	for entry := range strings.SplitSeq(found, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		if seen[entry] || value == "" || strings.ContainsAny(value, "\r\n") {
			continue
		}
		seen[entry] = true
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".fetch")
		text += "[remote " + quoted(name) + "]\n\tfetch = " + quoted(value) + "\n"
	}
	return appendTo(filepath.Join(o.Dir, "config"), text)
}

func appendTo(name, text string) error {
	file, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	return errors.Join(err, file.Close())
}

// Give writes settings into the git directory's own configuration, or into
// another of its files, such as config.worktree.
func (o *Own) Give(name string, settings []Setting) error {
	return WriteSettings(filepath.Join(o.Dir, name), settings)
}

// WriteSettings writes settings at the end of a configuration file of ours.
func WriteSettings(file string, settings []Setting) error {
	var text strings.Builder
	for _, s := range settings {
		first, last := strings.Index(s.Key, "."), strings.LastIndex(s.Key, ".")
		if first <= 0 || !plainKey.MatchString(s.Key[:first]) || !plainKey.MatchString(s.Key[last+1:]) || strings.ContainsAny(s.Key, "\n\x00") {
			return fmt.Errorf("%q isn't the name of a setting", s.Key)
		}
		text.WriteString("[" + s.Key[:first])
		if last > first {
			text.WriteString(" " + quoted(s.Key[first+1:last]))
		}
		value := strings.NewReplacer("\n", `\n`, "\t", `\t`, "\b", `\b`).Replace(quoted(s.Value))
		text.WriteString("]\n\t" + s.Key[last+1:] + " = " + value + "\n")
	}
	return appendTo(file, text.String())
}

// Common is the repository's directory, a path without links.
func (o *Own) Common() string { return o.common }

// Mkdir makes a folder directly in the repository's directory.
func (o *Own) Mkdir(name string) error { return o.repository.Mkdir(name) }

// Put writes a file directly in the repository's directory, if it's still as old
// is; without one that's empty.
func (o *Own) Put(name string, old, content []byte) error {
	return o.repository.Edit(name, 0o644, func(now []byte) ([]byte, error) {
		if !bytes.Equal(old, now) {
			return nil, fmt.Errorf("%s has changed meanwhile", name)
		}
		return content, nil
	})
}

// IsOf: the work tree root, a path without links, is one of this repository.
func (o *Own) IsOf(ctx context.Context, root string) bool {
	found, err := Find(ctx, root)
	return err == nil && sameFolder(found, o.common)
}

// GiveWorktree puts a file into the repository's directory for one of its linked
// work trees.
func (o *Own) GiveWorktree(worktree, name string, content []byte) error {
	folder, err := o.repository.OpenFolder("worktrees", worktree)
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	return folder.Edit(name, 0o644, func([]byte) ([]byte, error) { return content, nil })
}

// LinkFile is confine.Folder.LinkFile for the repository's directory.
func (o *Own) LinkFile(target string, names ...string) error {
	return o.repository.LinkFile(target, names...)
}

// Copy takes a small file over from the repository's git directory, if it's
// there, to the place to in this one.
func (o *Own) Copy(to string, names ...string) error {
	file, err := o.repository.OpenFile(names...)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(io.LimitReader(file, maxAttributes+1))
	if err != nil {
		return err
	}
	if len(content) > maxAttributes {
		return fmt.Errorf("%s is too long", filepath.Join(names...))
	}
	target := filepath.Join(o.Dir, to)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return os.WriteFile(target, content, 0o600)
}

func quoted(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`
}

// GiveUpstream writes into the repository's configuration what git has written
// here for a branch: whose branch it follows.
func (o *Own) GiveUpstream(ctx context.Context, branch string) error {
	for _, name := range []string{"remote", "merge", "rebase"} {
		key := "branch." + branch + "." + name
		value, err := o.Run(ctx, "config", "--file", filepath.Join(o.Dir, "config"), "--default", "", "--get", key)
		if err != nil {
			return err
		}
		if value = strings.TrimSuffix(value, "\n"); value != "" {
			if err := o.SetConfig(ctx, key, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// ErrNoBranch: there is no such branch.
var ErrNoBranch = errors.New("the branch isn't there")

// DeleteBranch deletes a branch, merged or not, unless a work tree has it
// checked out. With a tip it does so only while the branch points there.
func DeleteBranch(ctx context.Context, dir, branch, tip string) error {
	return deleteBranch(ctx, dir, branch, tip, false)
}

// DeleteBranchAt is DeleteBranch for a dir that has to be where it was; see
// Options.At.
func DeleteBranchAt(ctx context.Context, dir, branch string) error {
	return deleteBranch(ctx, dir, branch, "", true)
}

func deleteBranch(ctx context.Context, dir, branch, tip string, at bool) error {
	own, repository, err := OwnFor(ctx, dir, Options{Links: []string{"objects", "worktrees"}, Head: true, At: at})
	if err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	ref := "refs/heads/" + branch
	found, err := repository.ask(ctx, "for-each-ref", "--format=%(refname)", ref)
	if err != nil {
		return err
	}
	// The pattern also finds what lies below it.
	if !strings.Contains("\n"+found, "\n"+ref+"\n") {
		return ErrNoBranch
	}
	if tip != "" {
		_, err = own.Run(ctx, "update-ref", "-d", ref, tip)
		return err
	}
	if _, err := own.Run(ctx, "branch", "-D", "--", branch); err != nil {
		return err
	}
	// As with git, it's no failure when there are none or they stay behind.
	_ = own.editConfig(ctx, "--remove-section", "branch."+branch)
	return nil
}

// SetUpstream says which branch this one follows, as git branch
// --set-upstream-to does.
func SetUpstream(ctx context.Context, dir, branch, upstream string, noLockWait bool) error {
	own, repository, err := OwnFor(ctx, dir, Options{Links: []string{"objects", "worktrees"}, Head: true})
	if err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	own.NoLockWait = noLockWait
	if err := own.CopyTracking(ctx, repository); err != nil {
		return err
	}
	if _, err := own.Run(ctx, "branch", "--set-upstream-to="+upstream, "--", branch); err != nil {
		return err
	}
	return own.GiveUpstream(ctx, branch)
}
