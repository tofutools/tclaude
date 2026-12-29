package repogit

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestRootAndOrigin(t *testing.T) {
	parent := testutil.CanonicalTempDir(t)
	git := func(dir string, args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	repository := func(name string) string {
		dir := filepath.Join(parent, name)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub", "folder"), 0o755))
		git(dir, "init", "-q", "-b", "main")
		git(dir, "commit", "-q", "--allow-empty", "-m", "one")
		git(dir, "remote", "add", "origin", "https://example.test/"+name+".git")
		return dir
	}
	has := func(dir, wantRoot, wantOrigin string) {
		t.Helper()
		root, err := Root(dir)
		require.NoError(t, err)
		assert.Equal(t, wantRoot, root)
		common, err := Find(t.Context(), root)
		require.NoError(t, err)
		origin, err := Origin(t.Context(), common)
		require.NoError(t, err)
		assert.Equal(t, wantOrigin, origin)
	}

	one := repository("one")
	has(one, one, "https://example.test/one.git")
	has(filepath.Join(one, "sub", "folder"), one, "https://example.test/one.git")
	linked := filepath.Join(parent, "linked")
	git(one, "worktree", "add", "-q", linked)
	has(linked, linked, "https://example.test/one.git")

	// Git passes by a folder .git that is none of its own.
	require.NoError(t, os.Mkdir(filepath.Join(one, "sub", ".git"), 0o755))
	has(filepath.Join(one, "sub"), one, "https://example.test/one.git")

	_, err := Root(parent)
	assert.ErrorContains(t, err, "isn't in the work tree of a git repository")

	// Nothing waits for a .git that isn't a file or a folder.
	pipe := filepath.Join(parent, "pipe")
	require.NoError(t, os.Mkdir(pipe, 0o755))
	require.NoError(t, unix.Mkfifo(filepath.Join(pipe, ".git"), 0o600))
	_, err = Find(t.Context(), pipe)
	assert.ErrorContains(t, err, "isn't a file")

	// Of the address only what the repository's own file says counts.
	three := repository("three")
	git(three, "remote", "remove", "origin")
	require.NoError(t, os.WriteFile(filepath.Join(parent, "more"), []byte("[remote \"origin\"]\n\turl = https://example.test/more.git\n"), 0o600))
	git(three, "config", "include.path", filepath.Join(parent, "more"))
	origin, err := Origin(t.Context(), filepath.Join(three, ".git"))
	assert.Error(t, err)
	assert.Empty(t, origin)
	config := filepath.Join(three, ".git", "config")
	require.NoError(t, os.Remove(config))
	require.NoError(t, os.Symlink(filepath.Join(parent, "more"), config))
	origin, err = Origin(t.Context(), filepath.Join(three, ".git"))
	assert.Error(t, err)
	assert.Empty(t, origin)
}
