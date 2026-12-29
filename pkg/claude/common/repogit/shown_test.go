package repogit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// What was opened counts: objects that come to its place later aren't read, by a
// git that is bound nor for the objects of one commit.
func TestOwn_Shown(t *testing.T) {
	if err := confine.Available(); err != nil {
		t.Skip(err)
	}
	root := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", root)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@example.invalid", "-c", "init.defaultBranch=main", "-c", "gc.auto=0"}, args...)...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	heads := map[string]string{}
	for _, repo := range []string{"repo", "other"} {
		git("init", "-q", repo)
		for _, text := range []string{"one", "two"} {
			require.NoError(t, os.WriteFile(filepath.Join(root, repo, text), []byte(repo+text), 0o600))
			git("-C", repo, "add", text)
			git("-C", repo, "commit", "-qm", text)
		}
		git("-C", repo, "repack", "-adq")
		heads[repo] = git("-C", repo, "rev-parse", "HEAD")
	}
	ctx := context.Background()
	own, _, err := OwnFor(ctx, filepath.Join(root, "repo"), Options{Folders: []string{"objects", "worktrees"}, Head: true, At: true, Borrow: []string{}})
	require.NoError(t, err)
	defer func() { require.NoError(t, own.Close()) }()

	shown := RunOptions{Given: true, Shown: true}
	kind, err := own.RunWith(ctx, shown, "cat-file", "-t", heads["repo"])
	require.NoError(t, err)
	assert.Equal(t, "commit", strings.TrimSpace(kind))

	objects, err := own.OnlyCommit(ctx, heads["repo"], "HEAD")
	require.NoError(t, err)
	only := RunOptions{Given: true, Env: []string{"GIT_OBJECT_DIRECTORY=" + objects}}
	content, err := own.RunWith(ctx, only, "cat-file", "blob", heads["repo"]+":one")
	require.NoError(t, err)
	assert.Equal(t, "repoone", content)
	_, err = own.RunWith(ctx, only, "cat-file", "-e", heads["repo"]+"~1^{commit}")
	require.Error(t, err, "without its history")

	_, err = own.OnlyCommit(ctx, git("-C", "repo", "rev-parse", "HEAD~1"), "HEAD")
	require.ErrorContains(t, err, "another commit by now")

	pack := filepath.Join(root, "repo", ".git", "objects", "pack")
	require.NoError(t, os.RemoveAll(pack))
	require.NoError(t, os.Symlink(filepath.Join(root, "other", ".git", "objects", "pack"), pack))
	_, err = own.RunWith(ctx, shown, "cat-file", "-t", heads["other"])
	require.Error(t, err)
	_, err = own.OnlyCommit(ctx, heads["other"], heads["other"])
	require.Error(t, err)
}
