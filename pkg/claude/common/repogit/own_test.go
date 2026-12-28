package repogit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

type ownWorld struct {
	t                *testing.T
	root, repo, seen string
}

// newOwnWorld is a repository with a remote, whose hooks and configured hooks
// leave a file when they run.
func newOwnWorld(t *testing.T, prepare func(w ownWorld)) ownWorld {
	t.Helper()
	root := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	w := ownWorld{t: t, root: root, repo: filepath.Join(root, "repo"), seen: filepath.Join(root, "seen")}
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitconfig"),
		[]byte("[user]\n\tname = t\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n"), 0o600))
	w.git(root, "init", "-q", w.repo)
	w.git(w.repo, "commit", "-q", "--allow-empty", "-m", "one")
	w.git(w.repo, "remote", "add", "origin", filepath.Join(root, "nowhere"))
	w.git(w.repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	w.git(w.repo, "branch", "gone")
	w.git(w.repo, "branch", "kept")
	if prepare != nil {
		prepare(w)
	}
	hook := filepath.Join(w.repo, ".git", "hooks", "reference-transaction")
	require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\necho hook >> '"+w.seen+"'\n"), 0o755))
	config, err := os.OpenFile(w.config(), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = fmt.Fprintf(config, "[hook \"mine\"]\n\tevent = reference-transaction\n\tcommand = echo configured >> '%s'\n", w.seen)
	require.NoError(t, err)
	require.NoError(t, config.Close())
	require.NoError(t, os.Chmod(w.config(), 0o600))
	_ = os.Remove(w.seen)
	return w
}

func (w ownWorld) config() string { return filepath.Join(w.repo, ".git", "config") }

func (w ownWorld) try(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (w ownWorld) git(dir string, args ...string) string {
	w.t.Helper()
	out, err := w.try(dir, args...)
	require.NoError(w.t, err, "git %v: %s", args, out)
	return out
}

func (w ownWorld) checkUntouched() {
	w.t.Helper()
	assert.NoFileExists(w.t, w.seen, "nothing of the repository's has run")
	info, err := os.Stat(w.config())
	require.NoError(w.t, err)
	assert.Equal(w.t, os.FileMode(0o600), info.Mode().Perm(), "the configuration keeps its mode")
	left, err := filepath.Glob(filepath.Join(w.root, ".tclaude", "data", "git-own", "*"))
	require.NoError(w.t, err)
	assert.Empty(w.t, left)
}

var refKinds = map[string]func(w ownWorld){
	"loose":  nil,
	"packed": func(w ownWorld) { w.git(w.repo, "pack-refs", "--all") },
	"reftable": func(w ownWorld) {
		if out, err := w.try(w.repo, "refs", "migrate", "--ref-format=reftable"); err != nil {
			w.t.Skip("this git can't: " + out)
		}
	},
}

func TestDeleteBranch(t *testing.T) {
	ctx := context.Background()
	for name, prepare := range refKinds {
		t.Run(name, func(t *testing.T) {
			w := newOwnWorld(t, func(w ownWorld) {
				w.git(w.repo, "branch", "tip")
				if prepare != nil {
					prepare(w) // git converts only a repository without linked worktrees
				}
				w.git(w.repo, "worktree", "add", "-q", "-b", "linked", filepath.Join(w.root, "linked"))
				w.git(w.repo, "config", "branch.gone.description", "text")
			})
			require.NoError(t, DeleteBranch(ctx, w.repo, "gone", ""))
			assert.ErrorIs(t, DeleteBranch(ctx, w.repo, "gone", ""), ErrNoBranch)
			assert.ErrorIs(t, DeleteBranch(ctx, w.repo, "never", ""), ErrNoBranch)
			for _, held := range []string{"main", "linked"} {
				err := DeleteBranch(ctx, w.repo, held, "")
				require.Error(t, err, held)
				assert.NotErrorIs(t, err, ErrNoBranch)
			}
			assert.Error(t, DeleteBranch(ctx, w.repo, "tip", strings.Repeat("1", 40)), "it points elsewhere")
			w.checkUntouched()
			assert.Equal(t, "kept linked main tip", strings.Join(strings.Fields(
				w.git(w.repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/")), " "))
			_ = os.Remove(w.seen)
			require.NoError(t, DeleteBranch(ctx, filepath.Join(w.root, "linked"), "tip", w.git(w.repo, "rev-parse", "HEAD")))
			w.checkUntouched()
			_, err := w.try(w.repo, "config", "--get-regexp", `^branch\.gone\.`)
			assert.Error(t, err, "its settings go with it")
		})
	}
}

func TestSetUpstream(t *testing.T) {
	ctx := context.Background()
	for name, prepare := range refKinds {
		t.Run(name, func(t *testing.T) {
			w := newOwnWorld(t, func(w ownWorld) {
				w.git(w.repo, "config", `remote.o"d\d.fetch`, `+refs/heads/*:refs/remotes/odd/*`)
				w.git(w.repo, "update-ref", "refs/remotes/odd/x", "HEAD")
				if prepare != nil {
					prepare(w)
				}
			})
			for upstream, want := range map[string][2]string{
				"refs/remotes/origin/main": {"origin", "refs/heads/main"},
				"origin/main":              {"origin", "refs/heads/main"},
				"odd/x":                    {`o"d\d`, "refs/heads/x"},
				"main":                     {".", "refs/heads/main"},
			} {
				require.NoError(t, SetUpstream(ctx, w.repo, "kept", upstream, false), upstream)
				assert.Equal(t, want[0], w.git(w.repo, "config", "branch.kept.remote"))
				assert.Equal(t, want[1], w.git(w.repo, "config", "branch.kept.merge"))
			}
			assert.Error(t, SetUpstream(ctx, w.repo, "kept", "origin/none", false))
			w.checkUntouched()
			require.NoError(t, os.WriteFile(w.config()+".lock", nil, 0o600))
			err := SetUpstream(ctx, w.repo, "kept", "main", true)
			require.ErrorContains(t, err, "could not lock config file")
			assert.ErrorContains(t, err, "File exists")
		})
	}
}

func TestOwn_onlyTheRightRepository(t *testing.T) {
	w := newOwnWorld(t, nil)
	repository, err := Look(context.Background(), w.repo)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(w.repo, ".git"), repository.Common)
	asked := ""
	_, err = repository.Own(filepath.Join(w.root, "own"), Options{Belongs: func(common string) bool { asked = common; return false }})
	var other *NotOwnError
	require.ErrorAs(t, err, &other)
	assert.Equal(t, repository.Common, asked)
	assert.NoDirExists(t, filepath.Join(w.root, "own"))
}

func TestOwn_neverAnotherRepository(t *testing.T) {
	ctx := context.Background()
	w := newOwnWorld(t, nil)
	mine := filepath.Join(w.root, "mine")
	w.git(w.root, "init", "-q", mine)
	w.git(mine, "commit", "-q", "--allow-empty", "-m", "one")
	theirs, err := os.ReadFile(w.config())
	require.NoError(t, err)
	refused := func(dir string) {
		t.Helper()
		err := DeleteBranch(ctx, dir, "gone", "")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNoBranch)
		require.Error(t, SetUpstream(ctx, dir, "kept", "main", false))
		assert.NotEmpty(t, w.git(w.repo, "for-each-ref", "refs/heads/gone"))
		now, err := os.ReadFile(w.config())
		require.NoError(t, err)
		assert.Equal(t, string(theirs), string(now))
	}

	commonDir := filepath.Join(mine, ".git", "commondir")
	require.NoError(t, os.WriteFile(commonDir, []byte(filepath.Join(w.repo, ".git")+"\n"), 0o600))
	refused(mine)
	require.NoError(t, os.Remove(commonDir))

	named := filepath.Join(w.root, "named")
	require.NoError(t, os.Mkdir(named, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(named, ".git"), []byte("gitdir: "+filepath.Join(w.repo, ".git")+"\n"), 0o600))
	refused(named)

	link := filepath.Join(w.root, "link")
	require.NoError(t, os.Mkdir(link, 0o755))
	require.NoError(t, os.Symlink(filepath.Join(w.repo, ".git"), filepath.Join(link, ".git")))
	refused(link)

	inner := filepath.Join(w.repo, "inner")
	w.git(w.root, "init", "-q", inner)
	w.git(inner, "commit", "-q", "--allow-empty", "-m", "one")
	require.NoError(t, os.Remove(filepath.Join(inner, ".git", "HEAD")))
	refused(inner)
	require.NoError(t, os.RemoveAll(filepath.Join(inner, ".git")))
	refused(inner)
}

func TestFind(t *testing.T) {
	ctx := context.Background()
	w := newOwnWorld(t, nil)
	common := filepath.Join(w.repo, ".git")
	below := filepath.Join(w.repo, "below")
	require.NoError(t, os.Mkdir(below, 0o755))
	linked := filepath.Join(w.root, "linked")
	w.git(w.repo, "worktree", "add", "-q", "-b", "linked", linked)
	relative := filepath.Join(w.root, "relative")
	w.git(w.repo, "worktree", "add", "-q", "-b", "relative", relative)
	require.NoError(t, os.WriteFile(filepath.Join(relative, ".git"), []byte("gitdir: ../repo/.git/worktrees/relative\n"), 0o600))
	inside := filepath.Join(w.root, "inside")
	require.NoError(t, os.Mkdir(inside, 0o755))
	w.git(inside, "init", "-q", "--bare", ".bare")
	require.NoError(t, os.WriteFile(filepath.Join(inside, ".git"), []byte("gitdir: ./.bare\n"), 0o600))
	bare := filepath.Join(w.root, "bare.git")
	w.git(w.root, "init", "-q", "--bare", bare)
	super := filepath.Join(w.root, "super")
	w.git(w.root, "init", "-q", super)
	w.git(super, "-c", "protocol.file.allow=always", "submodule", "add", "-q", w.repo, "sub")
	apart, apartGit := filepath.Join(w.root, "apart"), filepath.Join(w.root, "apart.git")
	w.git(w.root, "init", "-q", "--separate-git-dir", apartGit, apart)
	w.git(apart, "config", "core.worktree", apart)
	for dir, want := range map[string]string{
		w.repo: common, common: common, linked: common, relative: common, bare: bare, apart: apartGit,
		inside:                      filepath.Join(inside, ".bare"),
		filepath.Join(super, "sub"): filepath.Join(super, ".git", "modules", "sub"),
	} {
		found, err := Find(ctx, dir)
		if assert.NoError(t, err, dir) {
			assert.Equal(t, want, found, dir)
		}
	}
	for _, dir := range []string{w.root, below} {
		_, err := Find(ctx, dir)
		assert.Error(t, err, dir)
	}
}

func TestOwn_asGitItself(t *testing.T) {
	ctx := context.Background()
	t.Run("sha256", func(t *testing.T) {
		w := newOwnWorld(t, nil)
		repo := filepath.Join(w.root, "sha256")
		w.git(w.root, "init", "-q", "--object-format=sha256", repo)
		w.git(repo, "commit", "-q", "--allow-empty", "-m", "one")
		w.git(repo, "branch", "a")
		w.git(repo, "branch", "b")
		require.NoError(t, SetUpstream(ctx, repo, "a", "main", false))
		assert.Equal(t, "refs/heads/main", w.git(repo, "config", "branch.a.merge"))
		require.NoError(t, DeleteBranch(ctx, repo, "a", ""))
		require.NoError(t, DeleteBranch(ctx, repo, "b", w.git(repo, "rev-parse", "HEAD")))
		assert.Equal(t, "refs/heads/main", w.git(repo, "for-each-ref", "--format=%(refname)"))
	})
	t.Run("in the middle of a rebase", func(t *testing.T) {
		w := newOwnWorld(t, func(w ownWorld) {
			write := func(text string) {
				require.NoError(t, os.WriteFile(filepath.Join(w.repo, "f"), []byte(text), 0o600))
				w.git(w.repo, "add", "f")
				w.git(w.repo, "commit", "-q", "-m", text)
			}
			write("main")
			w.git(w.repo, "switch", "-q", "kept")
			write("kept")
			_, err := w.try(w.repo, "rebase", "main")
			require.Error(t, err, "it stops at the conflict")
		})
		require.Error(t, DeleteBranch(ctx, w.repo, "kept", ""))
		assert.NotEmpty(t, w.git(w.repo, "for-each-ref", "refs/heads/kept"))
		require.NoError(t, DeleteBranch(ctx, w.repo, "gone", ""), "another one")
		w.checkUntouched()
	})
	t.Run("in the middle of a bisect", func(t *testing.T) {
		w := newOwnWorld(t, func(w ownWorld) {
			w.git(w.repo, "switch", "-q", "kept")
			for range 4 {
				w.git(w.repo, "commit", "-q", "--allow-empty", "-m", "more")
			}
			w.git(w.repo, "bisect", "start", "HEAD", "HEAD~4")
		})
		require.Error(t, DeleteBranch(ctx, w.repo, "kept", ""))
		assert.NotEmpty(t, w.git(w.repo, "for-each-ref", "refs/heads/kept"))
	})
	t.Run("rebasing new branches", func(t *testing.T) {
		w := newOwnWorld(t, func(w ownWorld) { w.git(w.repo, "config", "branch.autoSetupRebase", "always") })
		require.NoError(t, SetUpstream(ctx, w.repo, "kept", "origin/main", false))
		assert.Equal(t, "true", w.git(w.repo, "config", "branch.kept.rebase"))
	})
}

func TestSetConfig_notThroughALink(t *testing.T) {
	ctx := context.Background()
	w := newOwnWorld(t, nil)
	theirs := filepath.Join(w.root, "theirs")
	require.NoError(t, os.Rename(w.config(), theirs))
	require.NoError(t, os.Symlink(theirs, w.config()))
	before, err := os.ReadFile(theirs)
	require.NoError(t, err)
	own, _, err := OwnFor(ctx, w.repo, Options{})
	require.NoError(t, err)
	defer func() { require.NoError(t, own.Close()) }()
	require.Error(t, own.SetConfig(ctx, "a.b", "c"))
	after, err := os.ReadFile(theirs)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	assert.NoFileExists(t, w.config()+".lock")
}

// The command in the error is there to be pasted.
func TestFind_saysWhatSettlesIt(t *testing.T) {
	ctx := context.Background()
	w := newOwnWorld(t, nil)
	apart, apartGit := filepath.Join(w.root, "it's $(apart)"), filepath.Join(w.root, "apart.git")
	w.git(w.root, "init", "-q", "--separate-git-dir", apartGit, apart)
	_, err := Find(ctx, apart)
	require.Error(t, err)
	_, command, found := strings.Cut(err.Error(), "say so once: ")
	require.True(t, found, err.Error())
	out, err := exec.Command("sh", "-c", command).CombinedOutput()
	require.NoError(t, err, string(out))
	common, err := Find(ctx, apart)
	require.NoError(t, err)
	assert.Equal(t, apartGit, common)

	bare := filepath.Join(w.root, "of-a-bare-one")
	require.NoError(t, os.Mkdir(bare, 0o755))
	w.git(w.root, "init", "-q", "--bare", "bare.git")
	require.NoError(t, os.WriteFile(filepath.Join(bare, ".git"), []byte("gitdir: ../bare.git\n"), 0o600))
	_, err = Find(ctx, bare)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "git -C")
}

func TestDeleteBranchAt(t *testing.T) {
	ctx := context.Background()
	w := newOwnWorld(t, nil)
	link := filepath.Join(w.root, "link")
	require.NoError(t, os.Symlink(w.repo, link))
	require.Error(t, DeleteBranchAt(ctx, link, "gone"))
	assert.Contains(t, w.git(w.repo, "branch", "--list", "gone"), "gone")
	require.NoError(t, DeleteBranchAt(ctx, w.repo, "gone"))
}
