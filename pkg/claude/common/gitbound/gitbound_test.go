package gitbound

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/gitstore"
	"github.com/tofutools/tclaude/pkg/testutil"
)

type world struct {
	*testing.T
	root string
	git  string
	env  []string
}

func newWorld(t *testing.T) world {
	t.Helper()
	if err := confine.Available(); err != nil {
		t.Skip(err)
	}
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	root := testutil.CanonicalTempDir(t)
	return world{t, root, git, []string{"HOME=" + root, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C",
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.invalid", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.invalid"}}
}

func (w world) try(env []string, args ...string) (string, error) {
	cmd := exec.Command(w.git, append([]string{"-c", "init.defaultBranch=main", "-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	cmd.Dir, cmd.Env = w.root, append(slices.Clone(w.env), env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (w world) run(args ...string) string {
	w.Helper()
	out, err := w.try(nil, args...)
	require.NoError(w, err, out)
	return out
}

func (w world) commit(repo, text string) string {
	w.Helper()
	require.NoError(w, os.WriteFile(filepath.Join(w.root, repo, text), []byte(text), 0o600))
	w.run("-C", repo, "add", text)
	w.run("-C", repo, "commit", "-qm", text)
	return w.run("-C", repo, "rev-parse", "HEAD")
}

// transfer is an empty repository at name, whose git has the objects of repo and
// may write there. It comes with the environment for it.
func (w world) transfer(name, repo string) []string {
	w.Helper()
	w.run("init", "-q", "--bare", name)
	at := filepath.Join(w.root, name)
	view := filepath.Join(at, "view")
	stores, err := gitstore.View(context.Background(), view, filepath.Join(w.root, repo, ".git", "objects"), []string{})
	require.NoError(w, err)
	own, err := stores[0].Place()
	require.NoError(w, err)
	programs := filepath.Join(at, "programs")
	require.NoError(w, Programs(context.Background(), programs, Git{w.git, w.env},
		confine.Reading{Write: []confine.Place{{Path: at}, own}}))
	return []string{"GIT_OBJECT_DIRECTORY=" + view, "GIT_EXEC_PATH=" + programs}
}

var transferring = []string{"-c", "fetch.unpackLimit=1", "-c", gitstore.NoMultiPackIndex, "-C", "x"}

// Whatever git starts for a push or a fetch is bound, or is one of those here,
// which send and keep none of the repository's objects. A new version may start
// another: see what it reads, and put it in here or in Bound.
func TestPrograms_AllThatReadObjectsAreBound(t *testing.T) {
	w := newWorld(t)
	w.run("init", "-q", "repo")
	head := w.commit("repo", "one")
	w.run("init", "-q", "--bare", "server")
	env := w.transfer("x", "repo")

	notBound := []string{"upload-pack", "receive-pack", "maintenance", "remote-http", "send-pack", "fetch-pack"}
	started := func(local bool, args ...string) []string {
		t.Helper()
		log := filepath.Join(t.TempDir(), "trace")
		out, err := w.try(append(slices.Clone(env), "GIT_TRACE2_EVENT="+log), append(slices.Clone(transferring), args...)...)
		require.NoError(t, err, out)
		content, err := os.ReadFile(log)
		require.NoError(t, err)
		var names []string
		for line := range strings.Lines(string(content)) {
			var event struct {
				Event string   `json:"event"`
				SID   string   `json:"sid"`
				Argv  []string `json:"argv"`
			}
			require.NoError(t, json.Unmarshal([]byte(line), &event))
			if event.Event != "child_start" || local && strings.Contains(event.SID, "/") { // the other side's
				continue
			}
			argv := strings.Join(event.Argv, " ")
			name := regexp.MustCompile(`^git[ -]((-\S+|--shallow-file \S+) )*([a-z-]+)`).FindStringSubmatch(argv)
			require.NotNil(t, name, argv)
			assert.Contains(t, slices.Concat(Bound, notBound), name[3], argv)
			names = append(names, name[3])
		}
		return names
	}
	w.run("-C", "server", "config", "http.receivepack", "true")
	web := httptest.NewServer(&cgi.Handler{Path: filepath.Join(w.run("--exec-path"), "git-http-backend"),
		Env: []string{"GIT_PROJECT_ROOT=" + w.root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + w.root}})
	defer web.Close()
	w.run("clone", "-q", "server", "other")
	for i, server := range []string{filepath.Join(w.root, "server"), web.URL + "/server"} {
		local, branch := i == 0, []string{"disk", "http"}[i]
		if _, err := os.Stat(filepath.Join(w.run("--exec-path"), "git-remote-http")); err != nil && !local {
			t.Log("this git was made without http")
			continue
		}
		assert.Contains(t, started(local, "push", "-q", server, head+":refs/heads/"+branch), "pack-objects")
		assert.Equal(t, head, w.run("-C", "server", "rev-parse", branch))

		w.run("-C", "other", "fetch", "-q", "origin")
		w.run("-C", "other", "switch", "-q", branch)
		next := w.commit("other", "next "+branch)
		w.run("-C", "other", "push", "-q", "origin", "HEAD:"+branch)
		names := started(local, "fetch", "-q", server, branch+":refs/remotes/o/"+branch)
		assert.Contains(t, names, "index-pack")
		assert.Contains(t, names, "rev-list")
		assert.Equal(t, "commit", w.run("-C", "repo", "cat-file", "-t", next), "it's in the repository")
	}
}

func TestPrograms_OnlyTheRepository(t *testing.T) {
	w := newWorld(t)
	for _, repo := range []string{"repo", "other"} {
		w.run("init", "-q", repo)
	}
	w.commit("repo", "one")
	head := w.commit("other", "two")
	w.run("-C", "repo", "repack", "-adq")
	w.run("-C", "other", "repack", "-adq")
	theirs := filepath.Join(w.root, "other", ".git", "objects", "pack")
	// A pack may have another name.
	packs, err := filepath.Glob(filepath.Join(theirs, "pack-*"))
	require.NoError(t, err)
	for _, pack := range packs {
		require.NoError(t, os.Rename(pack, filepath.Join(theirs, strings.Replace(filepath.Base(pack), "pack-", "loose-", 1))))
	}
	w.run("init", "-q", "--bare", "server")
	server := filepath.Join(w.root, "server")
	env := w.transfer("x", "repo")

	packs = []string{filepath.Join(w.root, "repo", ".git", "objects", "pack")}
	require.NoError(t, os.RemoveAll(packs[0]))
	require.NoError(t, os.Symlink(theirs, packs[0]))
	push := append(slices.Clone(transferring), "push", "-q", server, head+":refs/heads/main")
	out, err := w.try(env, push...)
	require.Error(t, err, out)
	_, err = w.try(nil, "-C", "server", "cat-file", "-e", head)
	require.Error(t, err)

	// Nor is anything written there.
	w.run("clone", "-q", server, "third")
	w.commit("third", "three")
	w.run("-C", "third", "push", "-q", "origin", "HEAD:next")
	before, err := os.ReadDir(theirs)
	require.NoError(t, err)
	fetch := append(slices.Clone(transferring), "fetch", "-q", server, "next:refs/remotes/o/next")
	out, err = w.try(env, fetch...)
	require.Error(t, err, out)
	after, err := os.ReadDir(theirs)
	require.NoError(t, err)
	assert.Len(t, after, len(before))

	// It's the bounds that see to it.
	out, err = w.try(env[:1], push...)
	require.NoError(t, err, out)
	out, err = w.try(env[:1], fetch...)
	require.NoError(t, err, out)
}

// A git that isn't where a system has its programs, with a library of its own.
func TestPrograms_GitInAnotherFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("elsewhere the bounds are about objects only")
	}
	w := newWorld(t)
	core := w.run("--exec-path")
	place := filepath.Join(w.root, "place")
	require.NoError(t, os.MkdirAll(filepath.Join(place, "core"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(place, "lib"), 0o700))
	entries, err := os.ReadDir(core)
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.Name() != "git" {
			require.NoError(t, os.Symlink(filepath.Join(core, entry.Name()), filepath.Join(place, "core", entry.Name())))
		}
	}
	copyFile := func(from, to string) {
		content, err := os.ReadFile(from)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(to, content, 0o700))
	}
	// Its own programs have a link to it.
	require.NoError(t, os.Mkdir(filepath.Join(place, "program"), 0o700))
	copyFile(filepath.Join(core, "git"), filepath.Join(place, "program", "git"))
	require.NoError(t, os.Symlink("../program/git", filepath.Join(place, "core", "git")))
	ask := exec.Command(filepath.Join(core, "git"), "version")
	ask.Env = []string{"LD_TRACE_LOADED_OBJECTS=1"}
	libraries, err := ask.Output()
	require.NoError(t, err)
	library := regexp.MustCompile(`(libz\S*) => (/\S+)`).FindStringSubmatch(string(libraries))
	if library == nil {
		t.Skip("this git has no library to put elsewhere")
	}
	copyFile(library[2], filepath.Join(place, "lib", library[1]))
	wrapper := "#!/bin/sh\nexport LD_LIBRARY_PATH=" + place + "/lib GIT_EXEC_PATH=\"${GIT_EXEC_PATH:-" + place + "/core}\"\nexec " + place + "/core/git \"$@\"\n"
	w.git = filepath.Join(place, "git")
	require.NoError(t, os.WriteFile(w.git, []byte(wrapper), 0o700))

	w.run("init", "-q", "repo")
	head := w.commit("repo", "one")
	w.run("init", "-q", "--bare", "server")
	env := w.transfer("x", "repo")
	out, err := w.try(env, append(slices.Clone(transferring), "push", "-q", filepath.Join(w.root, "server"), head+":refs/heads/main")...)
	require.NoError(t, err, out)
	bounds, err := os.ReadFile(filepath.Join(w.root, "x", "programs", "bounds"))
	require.NoError(t, err)
	assert.Contains(t, string(bounds), filepath.Join(place, "lib"))

	// One that starts its children in its own way isn't used.
	stubborn := strings.Replace(wrapper, "${GIT_EXEC_PATH:-"+place+"/core}", place+"/core", 1)
	require.NotEqual(t, wrapper, stubborn)
	at := filepath.Join(w.root, "stubborn")
	require.NoError(t, os.WriteFile(at, []byte(stubborn), 0o700))
	err = Programs(context.Background(), filepath.Join(w.root, "p"), Git{at, w.env}, confine.Reading{})
	require.Error(t, err)
	assert.False(t, errors.Is(err, confine.ErrUnavailable))
}

// The error names what git could read, and what to do.
func TestPrograms_GitThatDoesNotStart(t *testing.T) {
	w := newWorld(t)
	core := filepath.Join(w.root, "core")
	require.NoError(t, os.Mkdir(core, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(core, "git"), []byte("#!/bin/sh\n[ \"$LD_TRACE_LOADED_OBJECTS\" ] || { echo no library >&2; exit 127; }\n"), 0o700))
	git := filepath.Join(w.root, "git")
	require.NoError(t, os.WriteFile(git, []byte("#!/bin/sh\n[ \"$1\" != --exec-path ] || { echo "+core+"; exit; }\nexec \"$GIT_EXEC_PATH/git-$1\"\n"), 0o700))
	err := Programs(context.Background(), filepath.Join(w.root, "p"), Git{git, w.env}, confine.Reading{})
	require.ErrorContains(t, err, "no library")
	assert.ErrorContains(t, err, core)
	assert.ErrorContains(t, err, "PATH of tclaude's daemon")
}

// A command of the user's own, such as a credential helper, has its git as ever.
func TestPrograms_TheUsersOwnCommands(t *testing.T) {
	w := newWorld(t)
	w.run("init", "-q", "repo")
	w.commit("repo", "one")
	w.run("config", "--global", "a.b", "it's mine")
	env := w.transfer("x", "repo")
	out, err := w.try(env, "-c", "alias.helper=!git config a.b", "helper")
	require.NoError(t, err, out)
	assert.Equal(t, "it's mine", out)
}

func TestPrograms_TheUsersListForChecks(t *testing.T) {
	w := newWorld(t)
	w.run("init", "-q", "repo")
	w.commit("repo", "one")
	w.run("clone", "-q", "--bare", "repo", "server")
	w.run("clone", "-q", "server", "other")
	w.commit("other", "two")
	w.run("-C", "other", "push", "-q", "origin", "HEAD:main")
	require.NoError(t, os.WriteFile(filepath.Join(w.root, "skip"), nil, 0o600))
	w.run("config", "--global", "fetch.fsckObjects", "true")
	w.run("config", "--global", "fetch.fsck.skipList", "~/skip")
	env := w.transfer("x", "repo")
	out, err := w.try(env, append(slices.Clone(transferring), "fetch", "-q", filepath.Join(w.root, "server"), "main:refs/remotes/o/main")...)
	require.NoError(t, err, out)
}
