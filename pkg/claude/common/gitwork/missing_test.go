package gitwork

import (
	"context"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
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

// What the repository lacks comes only from where it may, by the address that git
// has in the end.
func TestAddWorktree_mayFetch(t *testing.T) {
	w := newWorldWithDB(t)
	if _, err := os.Stat(filepath.Join(w.git("--exec-path"), "git-remote-https")); err != nil {
		t.Skip("this git was made without https")
	}
	w.write("repo/f", "f\n", 0o644)
	w.commit()
	server := w.server()
	w.repo = filepath.Join(w.root, "partial")
	w.git("clone", "-q", "--no-checkout", "--filter=blob:none", "file://"+server, w.repo)
	web := httptest.NewTLSServer(&cgi.Handler{Path: filepath.Join(w.git("--exec-path"), "git-http-backend"),
		Env: []string{"GIT_PROJECT_ROOT=" + w.root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + w.root}})
	defer web.Close()
	w.git("config", "--global", "http.sslVerify", "false")
	w.git("config", "--global", "url."+web.URL+"/.insteadOf", "short:")
	w.git("remote", "set-url", "origin", "short:server.git")

	var asked []string
	add := func(branch string, borrow []string, mayFetch func(string) error) error {
		asked = nil
		tree := w.new(branch, "origin/main")
		tree.Borrow, tree.MayFetch = borrow, mayFetch
		_, err := AddWorktree(context.Background(), tree)
		return err
	}
	no := func(address string) error { asked = append(asked, address); return errors.New("not from there") }
	yes := func(address string) error { asked = append(asked, address); return nil }

	require.ErrorContains(t, add("one", []string{}, nil), "nothing is fetched")
	require.ErrorContains(t, add("two", []string{}, no), "not from there")
	assert.Equal(t, []string{web.URL + "/server.git"}, asked)
	assert.Contains(t, w.missing(w.repo), "?")
	assert.NoDirExists(t, filepath.Join(w.root, "two"))
	w.git("remote", "set-url", "origin", server)
	require.Error(t, add("folder", []string{}, yes), "a server, whatever the answer is")
	assert.Contains(t, w.missing(w.repo), "?")
	w.git("remote", "set-url", "origin", "short:server.git")
	require.NoError(t, add("three", []string{}, yes))
	assert.Equal(t, []string{web.URL + "/server.git"}, asked)
	assert.Equal(t, "f\n", w.read("three/f"))
	require.NoError(t, add("four", []string{}, no), "nothing is lacking any more")
	assert.Empty(t, asked)
}

// The same for Git LFS, which goes where git does and nowhere else.
func TestAddWorktree_mayFetchLFS(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("Git LFS isn't installed")
	}
	w := newWorldWithDB(t)
	w.git("lfs", "install", "--skip-repo")
	w.write("repo/.gitattributes", "*.big filter=lfs diff=lfs merge=lfs -text\n", 0o644)
	w.write("repo/a.big", "big", 0o644)
	w.commit()
	w.git("lfs", "install", "--local")
	require.NoError(t, os.RemoveAll(filepath.Join(w.repo, ".git", "lfs", "objects")))

	var asked, lfs, mine []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		lfs, mine = append(lfs, r.URL.Path), r.Header.Values("X-Mine")
		http.Error(rw, "no", http.StatusNotFound)
	}))
	defer server.Close()
	w.git("config", "--global", "http.sslVerify", "false")
	w.git("remote", "add", "origin", server.URL+"/some/repo.git")
	w.git("config", "lfs.url", server.URL+"/another")
	add := func(branch string, answer error) {
		t.Helper()
		asked, lfs = nil, nil
		tree := w.new(branch, "main")
		tree.Borrow = []string{}
		tree.MayFetch = func(address string) error { asked = append(asked, address); return answer }
		added, err := AddWorktree(context.Background(), tree)
		require.NoError(t, err)
		require.Error(t, added.NotFetched)
		assert.Equal(t, []string{server.URL + "/some/repo.git"}, asked)
	}
	add("no", errors.New("not from there"))
	assert.Empty(t, lfs)
	w.git("config", "--global", "http.extraHeader", "X-Mine: one")
	add("yes", nil)
	require.NotEmpty(t, lfs)
	assert.Equal(t, []string{"one"}, mine, "every setting of the user's once")
	for _, path := range lfs {
		assert.True(t, strings.HasPrefix(path, "/some/repo.git/info/lfs/"), path)
	}
}

// What is checked is the only address, and each setting is there once.
func TestTransfer_prepare(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/f", "f\n", 0o644)
	w.commit()
	w.git("remote", "add", "origin", "https://host.invalid/some/repo.git")
	w.git("config", "--global", "http.extraHeader", "X-Mine: one")
	ctx := context.Background()
	own, repository, err := repogit.OwnFor(ctx, w.repo, repogit.Options{Folders: []string{"objects"}, Head: true})
	require.NoError(t, err)
	defer func() { _ = own.Close() }()
	l, err := look(ctx, repository, "HEAD")
	require.NoError(t, err)
	l.root, l.mayFetch = w.repo, func(string) error { return nil }
	transfer := l.transfer(own)
	require.NoError(t, transfer.prepare(ctx, "origin"))
	for key, want := range map[string]string{
		"remote.here.url":  "https://host.invalid/some/repo.git",
		"lfs.url":          "https://host.invalid/some/repo.git/info/lfs",
		"http.extraHeader": "X-Mine: one",
	} {
		assert.Equal(t, want, w.git("config", "--file", filepath.Join(transfer.dir, "config"), "--get-all", key), key)
	}
}

func TestLFSAddress(t *testing.T) {
	for remote, want := range map[string]string{
		"https://host/a/b.git": "https://host/a/b.git/info/lfs",
		"https://host/a/b/":    "https://host/a/b.git/info/lfs",
		"git@host:a/b.git":     "git@host:a/b.git",
		"ssh://git@host/a/b":   "ssh://git@host/a/b",
	} {
		assert.Equal(t, want, lfsAddress(remote))
	}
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

// A folder of this machine is no remote for an agent, whatever is allowed.
func TestAddWorktree_mayFetchFromServers(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/f", "f\n", 0o644)
	w.commit()
	other := filepath.Join(w.root, "other")
	w.git("init", "-q", other)
	w.write("other/s", "s\n", 0o644)
	w.git("-C", other, "add", "s")
	w.git("-C", other, "commit", "-qm", "s")
	w.git("-C", other, "config", "uploadpack.allowAnySHA1InWant", "true")
	w.git("update-index", "--add", "--cacheinfo", "100644,"+w.git("-C", other, "rev-parse", "HEAD:s")+",lacking")
	w.git("branch", "some", w.git("commit-tree", w.git("write-tree", "--missing-ok"), "-m", "some"))
	w.git("reset", "-q", "--hard")
	w.git("config", "remote.other.promisor", "true")
	w.git("config", "remote.other.partialclonefilter", "blob:none")

	for name, address := range map[string]string{"path": other, "file": "file://" + other, "relative": "../other"} {
		w.git("config", "remote.other.url", address)
		agents := w.new(name, "some")
		agents.Borrow, agents.MayFetch = []string{}, func(string) error { return nil }
		_, err := AddWorktree(context.Background(), agents)
		assert.Error(t, err, name)
		assert.NoFileExists(t, filepath.Join(w.root, name, "lacking"))
	}
	w.git("config", "remote.other.url", other)
	_, err := AddWorktree(context.Background(), w.new("operators", "some"))
	require.NoError(t, err)
	assert.Equal(t, "s\n", w.read("operators/lacking"))
}
