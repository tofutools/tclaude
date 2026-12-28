package gitwork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// Worktree is one to be made.
type Worktree struct {
	Root   string // the repository's work tree
	Path   string // absolute, and nothing is there yet
	Branch string
	New    bool   // the branch is made, from Base; without one it has no commit
	Base   string // as git reads it
	// NoTrack: the new branch follows none, whatever Base is.
	NoTrack    bool
	NoLockWait bool // see repogit.Own
}

// Added is a new worktree.
type Added struct {
	Path string
	// LeftOut are the repository's programs that didn't run, as the operator
	// hasn't allowed them. Files of a filter that was left out are as stored.
	LeftOut []gitallow.Note
	Failed  []ProgramFailed
}

// UpstreamError: the worktree is made, but its branch doesn't say yet which one
// it follows.
type UpstreamError struct{ Err error }

func (e *UpstreamError) Error() string {
	return "unable to write upstream branch configuration: " + e.Err.Error()
}

func (e *UpstreamError) Unwrap() error { return e.Err }

// AddWorktree makes a worktree as git worktree add does. Git gets the settings as
// they were read before, and writes only in the repository and the worktree.
// After an UpstreamError the rest is there.
func AddWorktree(ctx context.Context, w Worktree) (Added, error) {
	own, repository, err := repogit.OwnFor(ctx, w.Root, repogit.Options{
		Links: []string{"lfs", "git-crypt", "shallow"}, Folders: []string{"objects", "worktrees"}, Head: true})
	if err != nil {
		return Added{}, err
	}
	defer func() { _ = own.Close() }()
	own.NoLockWait = w.NoLockWait

	revision := "refs/heads/" + w.Branch
	if w.New {
		revision = w.Base
	}
	l, err := look(ctx, repository, revision)
	if err != nil {
		return Added{}, err
	}
	hooks, err := l.hooks(ctx, "post-checkout")
	if err != nil {
		return Added{}, err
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

	programs := &copies{folder: filepath.Join(own.Dir, "programs")}
	if err := l.give(own, programs, allowed[len(hooks):]); err != nil {
		return Added{}, err
	}
	target, err := makeTarget(w.Path)
	if err != nil {
		return Added{}, err
	}
	defer func() { _ = target.Close() }()

	args := []string{"worktree", "add"}
	switch {
	case !w.New:
		args = append(args, "--", w.Path, w.Branch)
	case w.Base == "":
		args = append(args, "--orphan", "-b", w.Branch, "--", w.Path)
	default:
		if w.NoTrack {
			args = append(args, "--no-track")
		}
		args = append(args, "-b", w.Branch, "--", w.Path, w.Base)
	}
	if _, err := own.RunWith(ctx, repogit.RunOptions{Folders: []*confine.Folder{target}, Given: true}, args...); err != nil {
		_ = os.Remove(w.Path) // git has emptied it
		return Added{}, err
	}
	var upstream error
	if w.New && !w.NoTrack {
		if err := own.GiveUpstream(ctx, w.Branch); err != nil {
			upstream = &UpstreamError{err}
		}
	}

	if w.Base != "" || !w.New { // git runs none for a branch without a commit
		args := []string{strings.Repeat("0", len(l.commit)), l.commit, "1"}
		run := &copies{folder: filepath.Join(own.Dir, "hooks-run")}
		configured, err := l.configuredHooks(ctx, "post-checkout")
		if err != nil {
			return added, errors.Join(err, upstream)
		}
		for _, h := range configured {
			if !h.theirs { // the user's own
				if failed := run.runHook(ctx, h.Program, w.Path, args...); failed != nil {
					added.Failed = append(added.Failed, *failed)
				}
			}
		}
		for i, hook := range hooks {
			if allowed[i] {
				if failed := run.runHook(ctx, hook, w.Path, args...); failed != nil {
					added.Failed = append(added.Failed, *failed)
				}
			}
		}
	}
	return added, upstream
}

// makeTarget makes the folder that git is to fill, and opens it: that very one
// is where git may write.
func makeTarget(path string) (*confine.Folder, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%s isn't an absolute path", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return nil, err
	}
	if err := os.Mkdir(path, 0o777); err != nil {
		return nil, err
	}
	target, err := confine.Open(path)
	if err != nil {
		return nil, errors.Join(err, os.Remove(path))
	}
	return target, nil
}

// harmless are the settings of a repository by which git makes a work tree and
// that name nothing to be run.
var harmless = map[string]bool{
	"core.autocrlf": true, "core.eol": true, "core.safecrlf": true, "core.checkroundtripencoding": true,
	"core.symlinks": true, "core.filemode": true, "core.ignorecase": true, "core.precomposeunicode": true,
	"core.protecthfs": true, "core.protectntfs": true, "core.longpaths": true, "core.attributesfile": true,
	"core.bigfilethreshold": true, "core.compression": true, "core.loosecompression": true,
	"core.checkstat": true, "core.trustctime": true, "core.sparsecheckout": true, "core.sparsecheckoutcone": true,
	"index.version": true, "index.skiphash": true, "index.sparse": true, "index.threads": true,
	"checkout.workers": true, "checkout.thresholdforparallelism": true, "checkout.defaultremote": true,
	"branch.autosetupmerge": true, "branch.autosetuprebase": true,
}

// give writes into our git directory what git needs of the settings: the user's,
// those of the repository that are harmless, and the filters that may run.
// allowed has an entry for each filter that was asked about.
func (l *looked) give(own *repogit.Own, programs *copies, allowed []bool) error {
	var settings []repogit.Setting
	sparse, perWorktree := false, false
	for _, s := range l.settings {
		section, _, _ := strings.Cut(s.Key, ".")
		switch {
		case s.Theirs && s.Key == "extensions.worktreeconfig":
			perWorktree = isTrue(s.Value)
			continue
		case s.Theirs:
			fetch := section == "remote" && strings.HasSuffix(s.Key, ".fetch")
			if !harmless[s.Key] && !fetch {
				continue
			}
			if s.Key == "core.sparsecheckout" {
				sparse = isTrue(s.Value)
			}
		// The included files are in the list; the others are about a repository.
		case section == "include" || section == "includeif" || section == "extensions" || section == "hook" || section == "filter",
			s.Key == "core.bare", s.Key == "core.worktree", s.Key == "core.repositoryformatversion",
			s.Key == "core.logallrefupdates", s.Key == "core.sharedrepository",
			s.Key == "worktree.userelativepaths": // it goes with an extension of the repository
			continue
		}
		settings = append(settings, s)
	}
	for _, f := range l.filters {
		if f.theirs && !f.lfs {
			ok := allowed[0]
			if allowed = allowed[1:]; !ok {
				continue // git doesn't know it then, and leaves the files as stored
			}
		}
		line, err := programs.line(f.program)
		if err != nil {
			return err
		}
		settings = append(settings, repogit.Setting{Key: f.program.Name, Value: line})
		if f.required {
			settings = append(settings, repogit.Setting{Key: "filter." + f.name + ".required", Value: "true"})
		}
	}
	if sparse {
		if err := own.Copy("info", "sparse-checkout"); err != nil {
			return err
		}
		if perWorktree {
			settings = append(settings, repogit.Setting{Key: "core.repositoryformatversion", Value: "1"},
				repogit.Setting{Key: "extensions.worktreeConfig", Value: "true"})
			var perTree []repogit.Setting
			settings = slices.DeleteFunc(settings, func(s repogit.Setting) bool {
				if s.Key == "core.sparsecheckout" || s.Key == "core.sparsecheckoutcone" {
					perTree = append(perTree, s)
					return true
				}
				return false
			})
			if err := own.Give("config.worktree", perTree); err != nil {
				return err
			}
		}
	}
	if err := own.Copy("info", "attributes"); err != nil {
		return err
	}
	return own.Give("config", settings)
}
