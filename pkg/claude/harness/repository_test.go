package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// repositoryWorld has a repository in main, whose folder the start folders of a
// test may belong to.
type repositoryWorld struct {
	t    *testing.T
	root string
}

func newRepositoryWorld(t *testing.T) *repositoryWorld {
	t.Helper()
	w := &repositoryWorld{t: t, root: testutil.CanonicalTempDir(t)}
	for _, name := range []string{"GIT_AUTHOR", "GIT_COMMITTER"} {
		t.Setenv(name+"_NAME", "t")
		t.Setenv(name+"_EMAIL", "t@example.invalid")
	}
	w.init("main")
	return w
}

func (w *repositoryWorld) path(name string) string { return filepath.Join(w.root, name) }

func (w *repositoryWorld) git(dir string, args ...string) {
	w.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", w.path(dir), "-c", "protocol.file.allow=always"}, args...)...).CombinedOutput()
	require.NoError(w.t, err, "git %v: %s", args, out)
}

func (w *repositoryWorld) init(name string, args ...string) {
	w.t.Helper()
	w.mkdir(name)
	w.git(name, append([]string{"init", "-q"}, args...)...)
	w.git(name, "commit", "-q", "--allow-empty", "-m", "c")
}

func (w *repositoryWorld) mkdir(name string) {
	w.t.Helper()
	require.NoError(w.t, os.MkdirAll(w.path(name), 0o755))
}

func (w *repositoryWorld) write(name, content string) {
	w.t.Helper()
	require.NoError(w.t, os.WriteFile(w.path(name), []byte(content), 0o644))
}

func (w *repositoryWorld) link(name, target string) {
	w.t.Helper()
	require.NoError(w.t, os.Symlink(w.path(target), w.path(name)))
}

// The folders that a start opens beside its own, for each way in which a folder
// belongs to a repository.
func TestRepositoryOf_opensTheRepositoryThatKnowsTheFolder(t *testing.T) {
	for name, tc := range map[string]struct {
		make  func(w *repositoryWorld)
		start string
		want  []string
	}{
		"main folder":         {func(*repositoryWorld) {}, "main", []string{"main", "main/.git"}},
		"folder in the main":  {func(w *repositoryWorld) { w.mkdir("main/docs") }, "main/docs", []string{"main", "main/.git"}},
		"no repository":       {func(w *repositoryWorld) { w.mkdir("plain") }, "plain", nil},
		"folder that is gone": {func(*repositoryWorld) {}, "gone", nil},
		"worktree": {func(w *repositoryWorld) { w.git("main", "worktree", "add", "-q", "-b", "b", w.path("tree")) },
			"tree", []string{"main", "main/.git/worktrees/tree"}},
		"worktree with relative paths": {func(w *repositoryWorld) {
			w.git("main", "worktree", "add", "-q", "-b", "b", w.path("tree"))
			w.write("tree/.git", "gitdir: ../main/.git/worktrees/tree\n")
			w.write("main/.git/worktrees/tree/gitdir", "../../../../tree/.git\n")
		}, "tree", []string{"main", "main/.git/worktrees/tree"}},
		"worktree reached by a link": {func(w *repositoryWorld) {
			w.git("main", "worktree", "add", "-q", "-b", "b", w.path("tree"))
			w.link("home", ".")
		}, "home/tree", []string{"main", "main/.git/worktrees/tree"}},
		"worktree made by a link": {func(w *repositoryWorld) {
			w.link("home", ".")
			w.git("home/main", "worktree", "add", "-q", "-b", "b", w.path("home/tree"))
			w.write("main/.git/worktrees/tree/gitdir", w.path("home/tree/.git")+"\n")
			w.write("tree/.git", "gitdir: "+w.path("home/main/.git/worktrees/tree")+"\n")
		}, "tree", []string{"main", "main/.git/worktrees/tree"}},
		"worktree of a bare one": {func(w *repositoryWorld) {
			w.git(".", "clone", "-q", "--bare", w.path("main"), w.path("bare.git"))
			w.git("bare.git", "worktree", "add", "-q", "-b", "b", w.path("tree"))
		}, "tree", []string{"bare.git", "bare.git/worktrees/tree"}},
		"submodule": {func(w *repositoryWorld) {
			w.init("other")
			w.git("main", "submodule", "add", "-q", w.path("other"), "sub")
		}, "main/sub", []string{"main/.git/modules/sub"}},
		"worktree of a submodule": {func(w *repositoryWorld) {
			w.init("other")
			w.git("main", "submodule", "add", "-q", w.path("other"), "sub")
			w.git("main/sub", "worktree", "add", "-q", "-b", "b", w.path("tree"))
		}, "tree", []string{"main/.git/modules/sub", "main/.git/modules/sub/worktrees/tree"}},
		"git directory elsewhere that names the folder": {func(w *repositoryWorld) {
			w.mkdir("store")
			w.init("tree", "--separate-git-dir", w.path("store/.git"))
			w.git("tree", "config", "core.worktree", w.path("tree"))
		}, "tree", []string{"store/.git"}},
		"git directory beside the .git": {func(w *repositoryWorld) { w.init("tree", "--separate-git-dir", w.path("tree/.bare")) },
			"tree", []string{"tree/.bare"}},
		"git directory deeper in the folder": {func(w *repositoryWorld) {
			w.mkdir("tree/a")
			w.init("tree", "--separate-git-dir", w.path("tree/a/.git"))
		}, "tree", nil},
		"beside a git directory deeper in the work tree": {func(w *repositoryWorld) {
			w.mkdir("tree/a")
			w.mkdir("tree/b")
			w.init("tree", "--separate-git-dir", w.path("tree/a/.git"))
		}, "tree/b", []string{"tree/a/.git"}},
		"bare one in another's work tree": {func(w *repositoryWorld) { w.git(".", "init", "-q", "--bare", w.path("main/bare.git")) },
			"main/bare.git", []string{"main/bare.git"}},
		"folder in a bare one in another's work tree": {func(w *repositoryWorld) { w.git(".", "init", "-q", "--bare", w.path("main/bare.git")) },
			"main/bare.git/hooks", []string{"main/bare.git"}},
		"placeholder": {func(w *repositoryWorld) { w.mkdir("tree"); w.write("tree/.git", "") }, "tree", nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRepositoryWorld(t)
			tc.make(w)
			var want []string
			for _, dir := range tc.want {
				want = append(want, w.path(dir))
			}
			repository := RepositoryOf(w.path(tc.start))
			assert.NoError(t, repository.Unknown)
			assert.Equal(t, want, repository.WriteDirs())
			assert.Equal(t, want, GitWorktreeWriteDirs(w.path(tc.start), repository.CommonDir))
		})
	}
}

// Without the repository's own word, a start opens nothing and says why.
func TestRepositoryOf_needsTheRepositorysWord(t *testing.T) {
	for name, make := range map[string]func(w *repositoryWorld){
		"file": func(w *repositoryWorld) { w.write("tree/.git", "gitdir: "+w.path("main/.git")+"\n") },
		"link": func(w *repositoryWorld) { w.link("tree/.git", "main/.git") },
		"common directory": func(w *repositoryWorld) {
			w.git("tree", "init", "-q")
			w.write("tree/.git/commondir", w.path("main/.git")+"\n")
		},
		"another folder's entry": func(w *repositoryWorld) {
			w.git("main", "worktree", "add", "-q", "-b", "b", w.path("other"))
			w.write("tree/.git", "gitdir: "+w.path("main/.git/worktrees/other")+"\n")
		},
		"entry outside the repository": func(w *repositoryWorld) {
			w.git("main", "worktree", "add", "-q", "-b", "b", w.path("other"))
			w.mkdir("own/worktrees/tree")
			w.write("own/worktrees/tree/HEAD", "ref: refs/heads/b\n")
			w.write("own/worktrees/tree/commondir", w.path("main/.git")+"\n")
			w.write("own/worktrees/tree/gitdir", w.path("tree/.git")+"\n")
			w.write("tree/.git", "gitdir: "+w.path("own/worktrees/tree")+"\n")
		},
		"two steps": func(w *repositoryWorld) {
			w.init("own")
			w.git("own", "worktree", "add", "-q", "-b", "b", w.path("other"))
			w.write("own/.git/worktrees/other/gitdir", w.path("tree/.git")+"\n")
			w.write("own/.git/commondir", w.path("main/.git")+"\n")
			w.write("tree/.git", "gitdir: "+w.path("own/.git/worktrees/other")+"\n")
		},
		"moved worktree": func(w *repositoryWorld) {
			w.git("main", "worktree", "add", "-q", "-b", "b", w.path("before"))
			require.NoError(w.t, os.Remove(w.path("tree")))
			require.NoError(w.t, os.Rename(w.path("before"), w.path("tree")))
		},
		"git directory that can't be read": func(w *repositoryWorld) {
			w.write("tree/.git", "gitdir: "+w.path("nowhere")+"\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRepositoryWorld(t)
			w.mkdir("tree")
			make(w)
			repository := RepositoryOf(w.path("tree"))
			assert.Error(t, repository.Unknown)
			assert.Empty(t, repository.CommonDir)
			assert.Empty(t, repository.WriteDirs())
			assert.Empty(t, GitWorktreeWriteDirs(w.path("tree"), w.path("main/.git")))
		})
	}
}
