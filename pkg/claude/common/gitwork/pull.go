package gitwork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// A pull is made in the same steps as a worktree: what needs the network happens
// in a folder of ours, and then git writes in the repository without one.

// remote is a repository's one, reached from a folder of ours.
func remote(ctx context.Context, root, name string, do func(*looked, *transfer) error) (Fetched, error) {
	own, repository, err := repogit.OwnFor(ctx, root, repogit.Options{Folders: []string{"objects"}, Links: []string{"shallow"}})
	if err != nil {
		return Fetched{}, err
	}
	defer func() { _ = own.Close() }()
	l, err := look(ctx, repository, "HEAD")
	if err != nil {
		return Fetched{}, err
	}
	l.root = root
	t := l.transfer(own)
	t.whole = l.promisor() != name
	err = do(l, t)
	return l.fetched, err
}

// DefaultBranch asks a remote for its default branch.
func DefaultBranch(ctx context.Context, root, name string) (branch string, fetched Fetched, err error) {
	if plain() {
		branch, err = defaultPlain(ctx, root, name)
		return branch, Fetched{}, err
	}
	fetched, err = remote(ctx, root, name, func(_ *looked, t *transfer) error {
		if err := t.prepare(ctx, name); err != nil {
			return err
		}
		out, err := t.ask(ctx, "", "ls-remote", "--symref", "--", "here", "HEAD")
		if err != nil {
			return err
		}
		branch, err = defaultOf(out)
		return err
	})
	return branch, fetched, err
}

func defaultOf(listed string) (branch string, err error) {
	for line := range strings.Lines(listed) {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "ref:" && fields[2] == "HEAD" && strings.HasPrefix(fields[1], "refs/heads/") {
			return strings.TrimPrefix(fields[1], "refs/heads/"), nil
		}
	}
	return "", errors.New("remote default branch could not be determined")
}

// Fetch gets what is new at a remote, as git fetch does with the repository's
// own remote.<name>.fetch.
func Fetch(ctx context.Context, root, name string, prune bool) (Fetched, error) {
	return fetchWith(ctx, root, name, prune)
}

func fetchWith(ctx context.Context, root, name string, prune bool, options ...string) (Fetched, error) {
	if plain() {
		return Fetched{}, fetchPlain(ctx, root, name, prune, options...)
	}
	return remote(ctx, root, name, func(l *looked, t *transfer) error { return t.fetch(ctx, l, name, prune, options...) })
}

func (t *transfer) fetch(ctx context.Context, l *looked, name string, prune bool, options ...string) error {
	more := []repogit.Setting{{Key: "fetch.unpackLimit", Value: "1"}} // packs, never single objects
	for _, s := range l.settings {
		setting, isRemotes := strings.CutPrefix(s.Key, "remote."+name+".")
		switch {
		case isRemotes && slices.Contains([]string{"fetch", "tagopt", "prune", "prunetags"}, setting): // the user's, too
			more = append(more, repogit.Setting{Key: "remote.here." + setting, Value: s.Value})
		case s.Theirs && (s.Key == "fetch.prune" || s.Key == "fetch.prunetags"):
			more = append(more, s)
		case s.Theirs && isRemotes && setting == "partialclonefilter" && !t.whole:
			more = append(more, repogit.Setting{Key: "remote.here.partialclonefilter", Value: s.Value},
				repogit.Setting{Key: "remote.here.promisor", Value: "true"})
		}
	}
	if err := t.prepare(ctx, name, more...); err != nil {
		return err
	}
	had, err := t.seed(ctx)
	if err != nil {
		return err
	}
	shallow := filepath.Join(t.dir, "shallow")
	if err := t.own.Copy(filepath.Join("..", filepath.Base(t.dir), "shallow"), "shallow"); err != nil {
		return err
	}
	ends, _ := os.ReadFile(shallow)

	args := append([]string{"fetch", "--quiet", "--no-write-fetch-head", "--no-recurse-submodules"}, options...)
	if prune {
		args = append(args, "--prune")
	}
	// Also when git couldn't get all, the rest is worth having.
	fetched := t.run(ctx, "", append(args, "--", "here")...)
	if ctx.Err() != nil {
		return fetched
	}
	if err := t.givePacks(ctx); err != nil {
		return errors.Join(fetched, err)
	}
	if now, _ := os.ReadFile(shallow); string(now) != string(ends) {
		if err := t.own.Put("shallow", ends, now); err != nil {
			return errors.Join(fetched, err)
		}
	}
	return errors.Join(fetched, t.giveRefs(ctx, name, had))
}

const seeded = "refs/tclaude-seed/"

const listRefs = "--format=%(objectname) %(refname) %(symref)"

// refsOf are the refs of a list; those that name another are in links.
func refsOf(list string) (refs map[string]string, links map[string]bool) {
	refs, links = map[string]string{}, map[string]bool{}
	for line := range strings.Lines(list) {
		if fields := strings.Fields(line); len(fields) == 2 {
			refs[fields[1]] = fields[0]
		} else if len(fields) == 3 {
			links[fields[1]] = true
		}
	}
	return refs, links
}

// notFetched: a ref of the repository's own work, or of one work tree.
func notFetched(ref string) bool {
	return ref == "refs/stash" || slices.ContainsFunc([]string{"refs/heads/", "refs/bisect/", "refs/worktree/", "refs/rewritten/"},
		func(folder string) bool { return strings.HasPrefix(ref, folder) })
}

// seed tells git what the repository has: its refs under their names, for git to
// change, but its own work under others.
func (t *transfer) seed(ctx context.Context) (map[string]string, error) {
	list, err := t.repository.Ask(ctx, "for-each-ref", listRefs)
	if err != nil {
		return nil, err
	}
	had, _ := refsOf(list)
	var text strings.Builder
	for name, id := range had {
		if notFetched(name) {
			delete(had, name)
			name = seeded + strings.TrimPrefix(name, "refs/")
		}
		text.WriteString(id + " " + name + "\n")
	}
	return had, os.WriteFile(filepath.Join(t.dir, "packed-refs"), []byte(text.String()), 0o600)
}

// giveRefs changes the repository's refs as git has changed ours, each only if
// it's still what it was.
func (t *transfer) giveRefs(ctx context.Context, name string, had map[string]string) error {
	list, err := t.ask(ctx, "", "for-each-ref", listRefs)
	if err != nil {
		return err
	}
	has, _ := refsOf(list)
	if list, err = t.repository.Ask(ctx, "for-each-ref", listRefs); err != nil {
		return err
	}
	now, links := refsOf(list)
	var gone, changed strings.Builder
	var others []string
	for ref, id := range has {
		if had[ref] == id || strings.HasPrefix(ref, seeded) || now[ref] == id || links[ref] {
			continue
		}
		if notFetched(ref) {
			others = append(others, ref)
			continue
		}
		old := had[ref]
		if old == "" {
			old = strings.Repeat("0", len(id)) // it must not be there
		}
		changed.WriteString("update " + ref + "\x00" + id + "\x00" + old + "\x00")
	}
	for ref, id := range had {
		if has[ref] == "" {
			gone.WriteString("delete " + ref + "\x00" + id + "\x00")
		}
	}
	// First those that go: a new one can need the name of its folder.
	for _, commands := range []string{gone.String(), changed.String()} {
		if commands == "" {
			continue
		}
		if _, err := t.own.RunWith(ctx, repogit.RunOptions{Given: true, Input: strings.NewReader(commands)},
			"update-ref", "-m", "fetch "+name, "--no-deref", "--stdin", "-z"); err != nil {
			return err
		}
	}
	if len(others) > 0 {
		slices.Sort(others)
		return fmt.Errorf("the remote's fetch setting names the repository's own branches or work, which stay as they were: %s", others[0])
	}
	return nil
}

// ForPull names what a pull in the work tree root can run, as ForWorktree does.
func ForPull(ctx context.Context, root string) ([]gitallow.Program, error) {
	return programsOf(ctx, root, true, "post-merge", "post-checkout")
}

// clockTick is longer than the kernel takes to the next time that a file can have.
const clockTick = 20 * time.Millisecond

// Update brings a clean work tree to a remote's branch, forward only.
type Update struct {
	Root     string // the work tree
	Branch   string // to be on afterwards
	Upstream string // refs/remotes/…, to go forward to
	Switch   bool   // it's on another now
	Create   bool   // there is no such branch yet
	Discard  bool   // what isn't committed goes first, but for ignored files
}

// Updated is what an Update did.
type Updated struct {
	Fetched
	Begun      bool // something was changed, also when there is an error
	NotFetched error
	NoUpstream error
}

// steps are git's commands for it.
func (u Update) steps() [][]string {
	var steps [][]string
	if u.Discard {
		steps = append(steps, []string{"reset", "--quiet", "--hard", "HEAD"}, []string{"clean", "--quiet", "-fd"})
	}
	if u.Switch && u.Create {
		steps = append(steps, []string{"switch", "--quiet", "--no-overwrite-ignore", "--create", u.Branch, "--track", u.Upstream})
	} else if u.Switch {
		steps = append(steps, []string{"switch", "--quiet", "--no-overwrite-ignore", "--no-guess", "--", u.Branch})
	}
	steps = append(steps, []string{"merge", "--quiet", "--no-stat", "--no-overwrite-ignore", "--ff-only", "--no-edit", "--", u.Upstream})
	return steps
}

// Add adds what an earlier step had to say.
func (d *Updated) Add(f Fetched) { d.add(f) }

// beforeTarget is for a test, between the look at the repository and at the work tree.
var beforeTarget func()

// Do does it, with git's own commands and all that they refuse.
func (u Update) Do(ctx context.Context) (done Updated, err error) {
	if plain() {
		return u.plain(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, worktreeTime)
	defer cancel()
	own, repository, err := repogit.OwnFor(ctx, u.Root, repogit.Options{
		Links: []string{"git-crypt", "shallow", "worktrees"}, Folders: []string{"objects"}, Head: true})
	if err != nil {
		return done, err
	}
	defer func() { _ = own.Close() }()
	if beforeTarget != nil {
		beforeTarget()
	}
	target, err := confine.Open(u.Root)
	if err != nil {
		return done, err
	}
	defer func() { _ = target.Close() }()
	// It's the one that is open now that has to be the repository's.
	if u.Root, err = target.RealPath(); err != nil {
		return done, err
	}
	if !own.IsOf(ctx, u.Root) {
		return done, fmt.Errorf("%s isn't a work tree of the repository any more", u.Root)
	}

	before := "" // a branch without a commit yet
	if _, err := repogit.Ask(ctx, u.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		if before, err = repogit.Resolve(ctx, u.Root, "HEAD"); err != nil {
			return done, err
		}
	} else if ctx.Err() != nil {
		return done, err
	}
	branch, to := "refs/heads/"+u.Branch, u.Upstream
	if !u.Create {
		if _, err := repository.Ask(ctx, "merge-base", "--is-ancestor", u.Upstream, branch); err == nil {
			to = branch // it has all of it already
		}
	}
	l, err := look(ctx, repository, to)
	if err != nil {
		return done, err
	}
	defer func() { done.Add(l.fetched) }()
	if l.commit == "" {
		return done, fmt.Errorf("%s isn't a commit", to)
	}
	after := l.commit
	if before == after && !u.Switch && !u.Discard {
		return done, nil // no file is written, so no filter is missing either
	}
	if err := l.sparseOf(ctx, own, u.Root); err != nil {
		return done, err
	}
	from := before // where it goes forward from
	if u.Switch {
		if from = after; !u.Create {
			if from, err = repogit.Resolve(ctx, u.Root, branch+"^{commit}"); err != nil {
				return done, err
			}
		}
	}
	// The commits whose files git writes, one after the other.
	var written []string
	if u.Discard && before != "" {
		written = append(written, before)
	}
	if u.Switch {
		written = append(written, from)
	}
	written = slices.Compact(append(written, after))
	for _, commit := range written {
		l.commit = commit
		if err := l.fetchObjects(ctx, own); err != nil {
			return done, err
		}
	}
	if l.others = written[:len(written)-1]; before != "" {
		l.others = append(slices.Clone(l.others), before)
	}
	if err := l.findFilters(ctx); err != nil {
		return done, err
	}

	type run struct {
		program gitallow.Program
		after   string // which step
		args    []string
	}
	var runs []run
	var asked []gitallow.Program
	add := func(after, event string, args ...string) error {
		hooks, err := l.hooks(ctx, event)
		for _, h := range hooks {
			runs, asked = append(runs, run{h, after, args}), append(asked, h)
		}
		return err
	}
	if u.Switch {
		old := before
		if old == "" {
			old = strings.Repeat("0", len(after))
		}
		if err := add("switch", "post-checkout", old, from, "1"); err != nil {
			return done, err
		}
	}
	if from != after && (before != "" || u.Switch) { // git runs none when nothing is new
		if err := add("merge", "post-merge", "0"); err != nil {
			return done, err
		}
	}
	for _, f := range l.filters {
		if f.theirs && !f.lfs {
			asked = append(asked, f.program)
		}
	}
	allowed, leftOut, err := gitallow.Check(asked)
	if err != nil {
		return done, err
	}
	done.LeftOut = leftOut
	programs := &copies{folder: filepath.Join(filepath.Dir(own.Dir), "programs"), hooks: surroundings{env: l.hookEnv()}}
	if err := l.give(own, programs, allowed[len(runs):], ""); err != nil {
		return done, err
	}
	for _, commit := range written {
		l.commit = commit
		notes, notFetched := l.fetchLFS(ctx, own, u.Upstream)
		if commit == after {
			done.LeftOut = append(done.LeftOut, notes...)
		}
		done.NotFetched = errors.Join(done.NotFetched, notFetched)
	}
	if err := ctx.Err(); err != nil {
		return done, err
	}

	// From here on nobody's leaving stops it half way.
	ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), worktreeTime)
	defer cancel()
	options := repogit.RunOptions{Folders: []*confine.Folder{target}, Given: true,
		GitDir: repogit.WorktreeDir(u.Root, own.Common()), Env: []string{"GIT_WORK_TREE=" + u.Root}}
	made := map[string]bool{}
	for _, step := range u.steps() {
		if _, err = own.RunWith(ctx, options, step...); err != nil {
			break // what was made before stays, with all that belongs to it
		}
		made[step[0]] = true
	}
	done.Failed = l.failedFilters()
	if err != nil {
		err = withFilters(err, done.Failed)
	}
	// A filter that has to work stops git in the middle.
	done.Begun = len(made) > 0 || len(done.Failed) > 0
	if slices.ContainsFunc(l.filters, func(f filter) bool { return !f.lfs }) {
		// The index is to be younger than the files, and not of the same tick of the
		// clock: otherwise repogit.HasChanges, which runs no filter, takes them for
		// changed. Git writes it again as it does for git status.
		time.Sleep(clockTick)
		_, _ = own.RunWith(ctx, options, "update-index", "-q", "--refresh") // an error is a changed file
	}
	if u.Create && made["switch"] {
		done.NoUpstream = own.GiveUpstream(ctx, u.Branch)
	}
	for i, r := range runs {
		if allowed[i] && made[r.after] {
			if failed := programs.runHook(ctx, r.program, u.Root, r.args...); failed != nil {
				done.Failed = append(done.Failed, *failed)
			}
		}
	}
	return done, err
}

// SetRemoteHead writes down which branch a remote's default one is.
func SetRemoteHead(ctx context.Context, root, name, branch string) error {
	own, _, err := repogit.OwnFor(ctx, root, repogit.Options{Links: []string{"objects"}})
	if err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	_, err = own.Run(ctx, "symbolic-ref", "refs/remotes/"+name+"/HEAD", "refs/remotes/"+name+"/"+branch)
	return err
}
