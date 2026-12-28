package gitwork

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// server makes a bare copy of the repository that a partial clone can use.
func (w world) server() string {
	w.t.Helper()
	server := filepath.Join(w.root, "server.git")
	w.git("clone", "-q", "--bare", w.repo, server)
	w.git("-C", server, "config", "uploadpack.allowFilter", "true")
	w.git("-C", server, "config", "uploadpack.allowAnySHA1InWant", "true")
	return server
}

func (w world) missing(repo string) string {
	w.t.Helper()
	return w.git("-C", repo, "rev-list", "--objects", "--missing=print", "--no-walk", "HEAD")
}

func TestAddWorktree_partialClone(t *testing.T) {
	for _, filter := range []string{"blob:none", "tree:0"} {
		t.Run(filter, func(t *testing.T) {
			w := newWorldWithDB(t)
			w.write("repo/.gitattributes", "*.x filter=f\n", 0o644)
			w.write("repo/a/f", "f\n", 0o644)
			w.write("repo/b/g", "g\n", 0o644)
			w.commit()
			server := w.server()
			w.repo = filepath.Join(w.root, "partial")
			w.git("clone", "-q", "--no-checkout", "--filter="+filter, "file://"+server, w.repo)
			w.git("config", "filter.f.smudge", "cat")
			added := w.add("new", "origin/main")
			assert.Equal(t, []string{"filter.f.smudge"}, names(added.LeftOut))
			assert.Equal(t, "f\n", w.read("new/a/f"))
			w.clean(added.Path)
			w.git("fsck")
			w.git("gc", "-q")

			if filter != "blob:none" {
				return
			}
			w.repo = filepath.Join(w.root, "sparse")
			w.git("clone", "-q", "--sparse", "--no-checkout", "--filter="+filter, "file://"+server, w.repo)
			w.git("sparse-checkout", "set", "a")
			added = w.add("some", "origin/main")
			assert.Equal(t, "f\n", w.read("some/a/f"))
			assert.NoFileExists(t, filepath.Join(added.Path, "b", "g"))
			w.clean(added.Path)
			// Before 2.41 git can't tell which files those are.
			assert.Contains(t, w.missing(w.repo), "?"+w.git("-C", server, "rev-parse", "main:b/g"), "nobody asked for this one")
		})
	}
}

func TestAddWorktree_LFS(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("Git LFS isn't installed")
	}
	w := newWorldWithDB(t)
	w.git("lfs", "install", "--skip-repo")
	w.write("repo/.gitattributes", "*.big filter=lfs diff=lfs merge=lfs -text\n", 0o644)
	w.write("repo/a.big", strings.Repeat("big ", 1000), 0o644)
	w.commit()
	server := w.server()
	w.git("lfs", "push", "--all", "file://"+server)
	w.git("lfs", "install", "--local")
	assert.FileExists(t, filepath.Join(w.repo, ".git", "hooks", "post-checkout"))
	assert.Empty(t, w.named(), "LFS's usual setup isn't asked about")
	t.Setenv("GIT_LFS_SKIP_SMUDGE", "1")
	w.repo = filepath.Join(w.root, "clone")
	w.git("clone", "-q", "file://"+server, w.repo)
	require.NoError(t, os.Unsetenv("GIT_LFS_SKIP_SMUDGE"))

	added := w.add("new", "origin/main")
	assert.NoError(t, added.NotFetched)
	assert.Empty(t, added.LeftOut)
	assert.Equal(t, strings.Repeat("big ", 1000), w.read("new/a.big"))
	w.clean(added.Path)

	objects := filepath.Join(w.repo, ".git", "lfs", "objects")
	kept, err := filepath.Glob(filepath.Join(objects, "*", "*", "*"))
	require.NoError(t, err)
	require.Len(t, kept, 1, "the repository has it now")
	other := strings.Repeat("else", 1000)
	w.write("other", other, 0o600)
	require.NoError(t, os.Remove(kept[0]))
	require.NoError(t, os.Symlink(filepath.Join(w.root, "other"), kept[0]))
	added = w.add("link", "origin/main")
	assert.NotContains(t, w.read("link/a.big"), other, "only the repository's own")
	assert.Equal(t, other, w.read("other"))
	require.NoError(t, os.RemoveAll(objects))

	away := func(branch, base string) {
		t.Helper()
		added := w.add(branch, base)
		assert.NoError(t, added.NotFetched, "nobody wanted it")
		assert.Contains(t, w.read(branch+"/a.big"), "version https://git-lfs.github.com/spec/v1")
		assert.NoDirExists(t, objects)
	}
	w.git("config", "lfs.fetchexclude", "*.big")
	away("excluded", "origin/main")
	w.git("config", "--unset", "lfs.fetchexclude")
	w.write("clone/.lfsconfig", "[lfs]\n\tfetchexclude = *.big\n", 0o644)
	w.git("add", ".lfsconfig")
	w.git("commit", "-q", "-m", "exclude")
	away("excluded-by-all", "main")
	w.git("config", "filter.lfs.process", "git-lfs filter-process --skip")
	away("skipped", "origin/main")
	w.git("config", "--unset", "filter.lfs.process")

	w.git("config", "lfs.standalonetransferagent", "mine")
	w.git("config", "lfs.customtransfer.mine.path", "/bin/false")
	require.NoError(t, os.Rename(server, server+".gone"))
	added = w.add("offline", "origin/main")
	assert.Error(t, added.NotFetched)
	assert.Equal(t, []string{"lfs.standalonetransferagent", "lfs.customtransfer.mine.path"}, names(added.LeftOut))
	assert.Empty(t, added.LeftOut[0].ID, "it can't be allowed")
	assert.Contains(t, w.read("offline/a.big"), "version https://git-lfs.github.com/spec/v1", "what git has in its place")
	_, err = AddWorktree(context.Background(), w.new("offline", "main"))
	require.Error(t, err)
}

func TestLoginInAddress(t *testing.T) {
	for said, want := range map[string]string{
		`parse "http://me:se/cret@proxy:1": x`: `parse "http://proxy:1": x`,
		"for http://me:secret@proxy:1":         "for http://proxy:1",
		"https://host/a and b":                 "https://host/a and b",
	} {
		assert.Equal(t, want, loginInAddress.ReplaceAllString(said, "://"))
	}
}
