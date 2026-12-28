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
				w.git(w.repo, "worktree", "add", "-q", "-b", "linked", filepath.Join(w.root, "linked"))
				w.git(w.repo, "config", "branch.gone.remote", "origin")
				if prepare != nil {
					prepare(w)
				}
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
	_, err = repository.Own(filepath.Join(w.root, "own"), func(common string) bool { asked = common; return false })
	var other *NotOwnError
	require.ErrorAs(t, err, &other)
	assert.Equal(t, repository.Common, asked)
	assert.NoDirExists(t, filepath.Join(w.root, "own"))
}
