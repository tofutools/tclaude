package gitwork

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// Worktree is one to be made.
type Worktree struct {
	Root   string // the repository's work tree, a path without links
	Path   string // absolute, and nothing is there yet
	Branch string
	New    bool   // the branch is made, from Base; without one it has no commit
	Base   string // as git reads it
	// Borrow, unless it's nil, are the folders of objects that git may read besides
	// the repository's own; see repogit.Options.
	Borrow []string
	// MayFetch says whether what the repository lacks may be fetched from this
	// address, which is the one that git is really given. With Borrow and without
	// it nothing is fetched.
	MayFetch func(address string) error
	// UsersHooks: the user's own post-checkout hooks run too, as with git. That's
	// for their own command line; the daemon has never run them.
	UsersHooks bool
	// Terminal gets what hooks print as it comes: the user's own, or nil.
	Terminal io.Writer
}

// Added is a new worktree.
type Added struct {
	Path string
	// LeftOut are the repository's programs that didn't run, as the operator
	// hasn't allowed them. Files of a filter that was left out are as stored.
	LeftOut []gitallow.Note
	// Failed are hooks and filters, a filter's files are as stored.
	Failed []ProgramFailed
	// NoUpstream is why the branch doesn't say yet which one it follows, though it
	// should: mostly that somebody holds the lock on the configuration.
	NoUpstream error
	// NotFetched is why files that the repository keeps elsewhere, with Git LFS,
	// aren't there. What git has in their place is.
	NotFetched error
}

// worktreeTime is the most that all of it takes.
const worktreeTime = 40 * time.Minute

// AddWorktree makes a worktree as git worktree add does. Git gets the settings as
// they were read before, and writes only in the repository and the worktree.
func AddWorktree(ctx context.Context, w Worktree) (Added, error) {
	if plain() {
		return addPlain(ctx, w)
	}
	ctx, cancel := context.WithTimeout(ctx, worktreeTime)
	defer cancel()
	own, repository, err := repogit.OwnFor(ctx, w.Root, repogit.Options{
		Links: []string{"git-crypt", "shallow"}, Folders: []string{"objects", "worktrees"}, Head: true, At: true, Borrow: w.Borrow})
	if err != nil {
		return Added{}, err
	}
	defer func() { _ = own.Close() }()

	var revision string
	if w.New {
		// Asked where the caller is: a linked worktree has a HEAD of its own.
		if revision, err = repogit.Resolve(ctx, w.Root, w.Base); err != nil {
			return Added{}, err
		}
		w.Base = revision
	} else {
		if revision, err = existing(ctx, repository, w.Branch); err != nil {
			return Added{}, err
		}
	}
	l, err := look(ctx, repository, revision)
	if err != nil {
		return Added{}, err
	}
	if l.mayFetch = w.MayFetch; l.mayFetch == nil && w.Borrow != nil {
		l.mayFetch = func(string) error { return errors.New("nothing is fetched for this worktree") }
	}
	if err := l.sparseOf(ctx, own, w.Root); err != nil {
		return Added{}, err
	}
	if err := l.fetchObjects(ctx, own); err != nil {
		return Added{LeftOut: l.fetched.LeftOut, Failed: l.fetched.Failed}, err // why it couldn't
	}
	if err := l.findFilters(ctx); err != nil {
		return Added{}, err
	}
	hooks, err := l.hooks(ctx, "post-checkout")
	if err != nil {
		return Added{}, err
	}
	var usersHooks []usersHook
	if w.UsersHooks {
		if usersHooks, err = l.usersHooks(ctx, "post-checkout"); err != nil {
			return Added{}, err
		}
	}
	asked := slices.Clone(hooks)
	for _, f := range l.filters {
		if f.theirs && !f.lfs {
			asked = append(asked, f.program)
		}
	}
	allowed, leftOut, err := gitallow.Check(asked)
	if err != nil {
		return Added{}, err
	}
	added := Added{Path: w.Path, LeftOut: leftOut}

	// Beside our git directory, so that no filter can write there.
	programs := &copies{folder: filepath.Join(filepath.Dir(own.Dir), "programs"), hooks: surroundings{l.hookEnv(), w.Terminal}}
	if err := l.give(own, programs, allowed[len(hooks):], strings.TrimPrefix(w.Base, "refs/heads/")); err != nil {
		return Added{}, err
	}
	notes, notFetched := l.fetchLFS(ctx, own, w.Base)
	added.LeftOut, added.NotFetched = append(added.LeftOut, notes...), notFetched
	added.LeftOut, added.Failed = append(added.LeftOut, l.fetched.LeftOut...), l.fetched.Failed
	if err := ctx.Err(); err != nil {
		return Added{}, err
	}
	// From here on nobody's leaving stops it: a git that is stopped in between
	// leaves the branch taken by a worktree that isn't there.
	ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), worktreeTime)
	defer cancel()
	options := repogit.RunOptions{Given: true}
	if w.Borrow != nil {
		// Git reads only what was shown. A filter may need anything of the
		// machine's, so where one runs git gets the commit's objects alone. Without
		// a commit there is no file, and no filter runs.
		if options.Shown = len(l.ran) == 0 || l.commit == ""; !options.Shown {
			objects, err := own.OnlyCommit(ctx, l.commit, revision)
			if err != nil {
				return Added{}, err
			}
			options.Env = []string{"GIT_OBJECT_DIRECTORY=" + objects}
		}
		if s, ok := l.get("core.attributesfile"); ok && !s.Theirs {
			options.Reads = append(options.Reads, usersFile(s.Value))
		}
	}
	target, parent, err := makeTarget(w.Path)
	if err != nil {
		return Added{}, err
	}
	defer func() { _ = errors.Join(target.Close(), parent.Close()) }()

	options.Folders = []*confine.Folder{target}
	args := []string{"worktree", "add"}
	switch {
	case !w.New:
		args = append(args, "--", w.Path, w.Branch)
	case w.Base == "":
		args = append(args, "--orphan", "-b", w.Branch, "--", w.Path)
	default:
		args = append(args, "-b", w.Branch, "--", w.Path, w.Base)
	}
	if _, err := own.RunWith(ctx, options, args...); err != nil {
		// Git has emptied it, but for one that was stopped.
		_ = parent.RemoveAll(filepath.Base(w.Path))
		return Added{}, withFilters(err, l.failedFilters())
	}
	added.Failed = append(added.Failed, l.failedFilters()...)
	if err := l.giveWorktreeSettings(own, w.Path); err != nil {
		slog.Warn("git: the new worktree doesn't have the settings of the one it's made from", "worktree", w.Path, "error", err)
	}
	added.NoUpstream = own.GiveUpstream(ctx, w.Branch)

	if l.commit != "" { // git runs none for a branch without a commit
		args := []string{strings.Repeat("0", len(l.commit)), l.commit, "1"}
		for _, hook := range usersHooks {
			if failed := hook.run(ctx, w.Path, surroundings{usersEnv(w.Path), w.Terminal}, args...); failed != nil {
				added.Failed = append(added.Failed, *failed)
			}
		}
		for i, hook := range hooks {
			if allowed[i] {
				if failed := programs.runHook(ctx, hook, w.Path, args...); failed != nil {
					added.Failed = append(added.Failed, *failed)
				}
			}
		}
	}
	return added, nil
}

// usersFile is a file that a setting of the user's names.
func usersFile(path string) string {
	if below, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, below)
		}
	}
	return path
}

// withFilters names those that failed: a required one stops git, and what it said
// is for the operator.
func withFilters(err error, failed []ProgramFailed) error {
	for _, f := range failed {
		err = fmt.Errorf("%w (%s failed)", err, f.Name)
	}
	return err
}

// existing is what a new worktree of something that is there begins with: the
// ref of the branch, or of the remote's branch from which git makes one. A tag or
// a commit stays as it is; git makes a worktree without a branch then.
func existing(ctx context.Context, repository repogit.Repository, branch string) (string, error) {
	out, err := repository.Ask(ctx, "for-each-ref", "--format=%(refname)", "refs/heads/"+branch, "refs/remotes/*/"+branch)
	if err != nil {
		return "", err
	}
	refs := strings.Fields(out)
	if slices.Contains(refs, "refs/heads/"+branch) {
		return "refs/heads/" + branch, nil
	}
	if len(refs) == 0 {
		return branch, nil
	}
	return refs[0], nil // git refuses when it can't choose
}

// makeTarget makes the folder that git is to fill, and opens it: that very one
// is where git may write. parent is the folder it's in, to remove it from there.
func makeTarget(path string) (target *confine.Folder, parent *os.Root, err error) {
	if !filepath.IsAbs(path) {
		return nil, nil, fmt.Errorf("%s isn't an absolute path", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return nil, nil, err
	}
	in, err := confine.Open(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = in.Close() }()
	if parent, err = in.Root(); err != nil {
		return nil, nil, err
	}
	if target, err = in.MakeFolder(filepath.Base(path), 0o777); err != nil {
		return nil, nil, errors.Join(err, parent.Close())
	}
	return target, parent, nil
}

// harmless are the settings of a repository by which git makes a work tree and
// that name nothing to be run.
var harmless = map[string]bool{
	"core.autocrlf": true, "core.eol": true, "core.safecrlf": true, "core.checkroundtripencoding": true,
	"core.symlinks": true, "core.filemode": true, "core.ignorecase": true, "core.precomposeunicode": true,
	"core.protecthfs": true, "core.protectntfs": true, "core.longpaths": true,
	"core.bigfilethreshold": true, "core.compression": true, "core.loosecompression": true,
	"core.checkstat": true, "core.trustctime": true, "core.sparsecheckout": true, "core.sparsecheckoutcone": true,
	"index.version": true, "index.skiphash": true, "index.sparse": true, "index.threads": true,
	"checkout.workers": true, "checkout.thresholdforparallelism": true, "checkout.defaultremote": true,
	"core.excludesfile": true, "user.name": true, "user.email": true,
	"branch.autosetupmerge": true, "branch.autosetuprebase": true,
	"lfs.fetchinclude": true, "lfs.fetchexclude": true,
}

// notGiven are the settings of the user that aren't for a git directory of ours:
// those about a repository, and those that are looked after here. The files that
// one includes are in the list already.
func notGiven(s repogit.Setting) bool {
	section, _, _ := strings.Cut(s.Key, ".")
	switch section {
	case "include", "includeif", "extensions", "hook", "filter":
		return true
	}
	switch s.Key {
	case "core.bare", "core.worktree", "core.repositoryformatversion", "core.logallrefupdates", "core.sharedrepository", "lfs.storage",
		"worktree.userelativepaths": // it goes with an extension of the repository
		return true
	}
	return false
}

// give writes into our git directory what git needs of the settings: the user's,
// those of the repository that are harmless, and the filters that may run.
// allowed has an entry for each filter that was asked about.
//
// extensions.worktreeConfig isn't given: git would read the new worktree's file in
// the repository then, which anybody can have written by that time. See
// giveWorktreeSettings.
func (l *looked) give(own *repogit.Own, programs *copies, allowed []bool, base string) error {
	var settings []repogit.Setting
	for _, s := range l.settings {
		section, _, _ := strings.Cut(s.Key, ".")
		switch {
		case s.Theirs:
			fetch := section == "remote" && strings.HasSuffix(s.Key, ".fetch")
			// With branch.autoSetupMerge=inherit the new branch follows what its base does.
			follows := s.Key == "branch."+base+".remote" || s.Key == "branch."+base+".merge"
			if !harmless[s.Key] && !fetch && !follows {
				continue
			}
		case notGiven(s):
			continue
		}
		settings = append(settings, s)
	}
	// Of a filter all runs or nothing. Git doesn't know it then, and leaves the
	// files as stored.
	out := map[string]bool{}
	for _, f := range l.filters {
		if f.theirs && !f.lfs {
			out[f.name] = out[f.name] || !allowed[0]
			allowed = allowed[1:]
		} else if f.program.NameInCommand {
			out[f.name] = true
		}
	}
	for _, f := range l.filters {
		if f.program.NameInCommand && (!f.theirs || f.lfs) {
			l.notRun = append(l.notRun, ProgramFailed{Kind: gitallow.Filter, Name: f.program.Name, ExitCode: -1, Output: gitallow.NameInCommandText})
		}
		if out[f.name] {
			continue
		}
		line, err := l.filterCommand(own, programs, f)
		if err != nil {
			return err
		}
		settings = append(settings, repogit.Setting{Key: f.program.Name, Value: line})
		if f.theirs && !f.lfs && f.required { // the others never stop a worktree; see failedFilters
			settings = append(settings, repogit.Setting{Key: "filter." + f.name + ".required", Value: "true"})
		}
	}
	for _, name := range []string{"attributes", "exclude"} {
		if err := own.Copy("info/"+name, "info", name); err != nil {
			return err
		}
	}
	// While files are written there is no network, for LFS neither: it has no
	// address then, and leaves alone what isn't here.
	// Its storage is named, as it would find the repository's through the worktree;
	// see linkLFS.
	settings = append(settings, repogit.Setting{Key: "lfs.storage", Value: filepath.Join(own.Dir, "lfs")},
		repogit.Setting{Key: "lfs.url", Value: "https://not-now.invalid"},
		repogit.Setting{Key: "lfs.skipdownloaderrors", Value: "true"}, repogit.Setting{Key: "lfs.transfer.maxretries", Value: "1"})
	return own.Give("config", settings)
}
