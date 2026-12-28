package gitstore

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

type world struct {
	t    *testing.T
	root string
}

func newWorld(t *testing.T) world {
	w := world{t, testutil.CanonicalTempDir(t)}
	t.Setenv("HOME", w.root)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	require.NoError(t, os.WriteFile(filepath.Join(w.root, ".gitconfig"),
		[]byte("[user]\n\tname = t\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n"), 0o600))
	return w
}

func (w world) try(env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = w.root, append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (w world) git(args ...string) string {
	w.t.Helper()
	out, err := w.try(nil, args...)
	require.NoError(w.t, err, "git %v: %s", args, out)
	return out
}

func (w world) commit(repo, text string) string {
	w.t.Helper()
	require.NoError(w.t, os.WriteFile(filepath.Join(w.root, repo, text), []byte(text), 0o600))
	w.git("-C", repo, "add", text)
	w.git("-C", repo, "commit", "-q", "-m", text)
	return w.git("-C", repo, "rev-parse", "HEAD")
}

func (w world) objects(repo string) string { return filepath.Join(w.root, repo, ".git", "objects") }

func (w world) borrow(repo, line string) {
	w.t.Helper()
	list := filepath.Join(w.objects(repo), "info", "alternates")
	file, err := os.OpenFile(list, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(w.t, err)
	_, err = file.WriteString(line + "\n")
	require.NoError(w.t, err)
	require.NoError(w.t, file.Close())
}

func (w world) find(repo string) []Store {
	w.t.Helper()
	stores, others, err := Find(context.Background(), w.objects(repo), nil)
	require.NoError(w.t, err)
	require.Empty(w.t, others)
	return stores
}

func TestFind(t *testing.T) {
	w := newWorld(t)
	for _, repo := range []string{"a", "b", "c", "nothing"} {
		w.git("init", "-q", repo)
	}
	w.borrow("a", w.objects("nothing"))
	assert.Equal(t, []string{w.objects("a")}, Paths(w.find("a")))

	w.borrow("a", "# "+w.objects("nowhere"))
	w.borrow("a", w.objects("gone"))
	w.borrow("a", "../../../b/.git/objects")
	w.borrow("b", w.objects("c"))
	w.borrow("c", w.objects("a"))
	assert.Equal(t, []string{w.objects("a"), w.objects("b"), w.objects("c")}, Paths(w.find("a")), "a chain, and a circle in it")

	// What an allowed one names is told, what another one does isn't.
	stores, others, err := Find(context.Background(), w.objects("a"), []string{})
	require.NoError(t, err)
	assert.Equal(t, []string{w.objects("a")}, Paths(stores))
	assert.Equal(t, []string{w.objects("b")}, Paths(others))
	stores, others, err = Find(context.Background(), w.objects("a"), []string{w.objects("b")})
	require.NoError(t, err)
	assert.Equal(t, []string{w.objects("a"), w.objects("b")}, Paths(stores))
	assert.Equal(t, []string{w.objects("c")}, Paths(others))

	require.NoError(t, os.Symlink(w.objects("a"), filepath.Join(w.root, "link")))
	_, _, err = Find(context.Background(), filepath.Join(w.root, "link"), []string{})
	var isLink *LinkError
	require.ErrorAs(t, err, &isLink, "it has to be the repository's own")

	w.borrow("c", `"/quoted\n"`)
	_, _, err = Find(context.Background(), w.objects("a"), nil)
	require.ErrorContains(t, err, "in quotes")

	w.git("init", "-q", "many")
	for i := range maxStores {
		repo := fmt.Sprintf("many%d", i)
		w.git("init", "-q", repo)
		w.commit(repo, "one")
		w.borrow("many", w.objects(repo))
	}
	_, _, err = Find(context.Background(), w.objects("many"), nil)
	require.ErrorContains(t, err, "borrows from more than 15")
}

func TestView(t *testing.T) {
	w := newWorld(t)
	w.git("init", "-q", "a")
	w.commit("a", "packed")
	w.git("-C", "a", "repack", "-adq")
	w.commit("a", "single")
	w.git("clone", "-q", "--shared", "a", "b")
	head := w.commit("b", "own")
	allowed := Paths(w.find("b"))

	ctx := context.Background()
	view := filepath.Join(w.root, "view")
	_, err := View(ctx, view, w.objects("b"), allowed)
	require.NoError(t, err)

	w.git("init", "-q", "other")
	unlisted := w.commit("other", "unlisted")
	w.borrow("b", w.objects("other")) // afterwards
	w.git("init", "-q", "--bare", "x")
	env := []string{"GIT_OBJECT_DIRECTORY=" + view}
	out, err := w.try(env, "-C", "x", "rev-list", "--objects", head)
	require.NoError(t, err, out)
	assert.Len(t, strings.Split(out, "\n"), 9)
	_, err = w.try(env, "-C", "x", "cat-file", "-e", unlisted)
	require.Error(t, err, "what wasn't there to be allowed can't be read")
	var not *NotAllowedError
	_, err = View(ctx, filepath.Join(w.root, "view1"), w.objects("b"), allowed)
	require.ErrorAs(t, err, &not)
	assert.Equal(t, w.objects("other"), not.Named)

	// What is fetched lies in the repository itself.
	w.git("init", "-q", "server")
	brought := w.commit("server", "brought")
	out, err = w.try(env, "-C", "x", "-c", "fetch.unpackLimit=1", "fetch", "-q", filepath.Join(w.root, "server"), "main:refs/heads/got")
	require.NoError(t, err, out)
	assert.Equal(t, "commit", w.git("-C", "b", "cat-file", "-t", brought))
	_, err = w.try(nil, "-C", "a", "cat-file", "-e", brought)
	require.Error(t, err)

	// An index over several packs isn't read.
	require.NoError(t, os.WriteFile(filepath.Join(w.objects("b"), "pack", "multi-pack-index"), []byte("not one"), 0o600))
	reads, _ := w.try(env, "-C", "x", "cat-file", "-t", head)
	assert.Contains(t, reads, "multi-pack-index")
	reads, err = w.try(env, "-C", "x", "-c", NoMultiPackIndex, "cat-file", "-t", head)
	require.NoError(t, err)
	assert.Equal(t, "commit", reads)

	link := filepath.Join(w.objects("a"), "pack", "pack-1.pack")
	require.NoError(t, os.Symlink(filepath.Join(w.root, "elsewhere"), link))
	var isLink *LinkError
	_, err = View(ctx, filepath.Join(w.root, "view2"), w.objects("a"), nil)
	require.ErrorAs(t, err, &isLink)
}

func TestAnswer(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.git("init", "-q", "a")
	for i := range 20 {
		w.commit("a", fmt.Sprint("packed", i))
	}
	w.git("-C", "a", "repack", "-adq")
	w.commit("a", "single")
	require.NoError(t, os.CopyFS(filepath.Join(w.root, "copy"), os.DirFS(filepath.Join(w.root, "a"))))

	seed, err := Seed()
	require.NoError(t, err)
	other, err := Seed()
	require.NoError(t, err)
	answer := func(repo string, seed []byte) string {
		sum, err := Answer(ctx, w.objects(repo), seed)
		require.NoError(t, err)
		return string(sum)
	}
	assert.Equal(t, answer("a", seed), answer("copy", seed), "the same content")
	assert.NotEqual(t, answer("a", other), answer("a", seed))
	before := answer("a", seed)
	w.borrow("a", w.objects("copy"))
	assert.NotEqual(t, before, answer("a", seed), "what it borrows from")
	require.NoError(t, os.Remove(filepath.Join(w.objects("a"), "info", "alternates")))

	// All but one commit isn't enough, single or packed.
	w.commit("a", "one more")
	assert.NotEqual(t, answer("a", seed), answer("copy", seed))
	w.git("-C", "a", "repack", "-adq")
	w.git("-C", "copy", "repack", "-adq")
	assert.NotEqual(t, answer("a", seed), answer("copy", seed))

	if os.Geteuid() != 0 {
		packs := filepath.Join(w.objects("a"), "pack")
		require.NoError(t, os.Chmod(packs, 0))
		t.Cleanup(func() { _ = os.Chmod(packs, 0o755) })
		_, err = Answer(ctx, w.objects("a"), seed)
		require.ErrorIs(t, err, os.ErrPermission)
	}
}

// TestMeasure says what one proof costs in the repository that is named.
func TestMeasure(t *testing.T) {
	objects := os.Getenv("TCLAUDE_GITSTORE_MEASURE")
	if objects == "" {
		t.Skip("set TCLAUDE_GITSTORE_MEASURE to a folder of objects")
	}
	seed, err := Seed()
	require.NoError(t, err)
	for range 3 {
		start := time.Now()
		_, err = Answer(context.Background(), objects, seed)
		require.NoError(t, err)
		proof := time.Since(start)
		start = time.Now()
		_, err = View(context.Background(), filepath.Join(t.TempDir(), "view"), objects, nil)
		require.NoError(t, err)
		t.Logf("answer %v, view %v", proof, time.Since(start))
	}
}
