package worktree

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestEmptyLinkedWorktree(t *testing.T) {
	if err := confine.Available(); err != nil {
		t.Skip(err)
	}
	repo, _ := setupTestRepo(t)
	base := testutil.CanonicalTempDir(t)
	write := func(path string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	}
	at := func(name string) string {
		path, err := addedPath(repo, name, "", filepath.Join(base, name))
		require.NoError(t, err)
		write(filepath.Join(path, "sub", "unsaved"))
		return path
	}
	registered := func(path string) bool {
		wts, err := ListWorktreesIn(repo)
		require.NoError(t, err)
		for _, wt := range wts {
			if wt.Path == path {
				return true
			}
		}
		return false
	}
	outside := filepath.Join(base, "outside", "file")
	write(outside)

	// Its content goes, not what links in there lead to, and then the rest as usual.
	one := at("one")
	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(one, "folder")))
	require.NoError(t, os.Symlink(outside, filepath.Join(one, "sub", "file")))
	mainPath, err := EmptyLinkedWorktree(one, IdentityOf(one), true)
	require.NoError(t, err)
	assert.NoDirExists(t, one)
	assert.FileExists(t, outside)
	assert.True(t, registered(one))
	removed, branchDeleted, branch, err := RemoveLinkedWorktreeFrom(mainPath, one, true, true)
	require.NoError(t, err)
	assert.True(t, removed)
	assert.True(t, branchDeleted)
	assert.Equal(t, "one", branch)
	assert.False(t, registered(one))
	mainPath, err = EmptyLinkedWorktree(one, IdentityOf(one), true)
	assert.NoError(t, err, "it's gone already")
	assert.Empty(t, mainPath)

	// What git refuses is refused before anything is deleted.
	kept := at("kept")
	unsaved := filepath.Join(kept, "sub", "unsaved")
	refused := func(id Identity, force bool, why string) {
		t.Helper()
		_, err := EmptyLinkedWorktree(kept, id, force)
		assert.ErrorContains(t, err, why)
		assert.FileExists(t, unsaved)
	}
	refused(IdentityOf(kept), false, "modified or untracked")
	_, err = gitIn(repo, "worktree", "lock", kept)
	require.NoError(t, err)
	refused(IdentityOf(kept), true, "locked")
	_, err = gitIn(repo, "worktree", "unlock", kept)
	require.NoError(t, err)
	refused(IdentityOf(repo), true, "another folder")
	_, err = EmptyLinkedWorktree(repo, IdentityOf(repo), true)
	assert.ErrorContains(t, err, "main worktree")

	// When it stops halfway, it's still a worktree, and can be removed later.
	if os.Geteuid() == 0 {
		t.Skip("root deletes in a read-only folder too")
	}
	closed := filepath.Join(kept, "closed")
	write(filepath.Join(closed, "file"))
	require.NoError(t, os.Chmod(closed, 0o555))
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	_, err = EmptyLinkedWorktree(kept, IdentityOf(kept), true)
	assert.ErrorContains(t, err, "not all of")
	silent := testutil.CanonicalTempDir(t) // as the Mac's find: its exit code says nothing
	require.NoError(t, os.WriteFile(filepath.Join(silent, "find"), []byte("#!/bin/sh\nexit 0\n"), 0o755))
	path := os.Getenv("PATH")
	t.Setenv("PATH", silent+string(os.PathListSeparator)+path)
	_, err = EmptyLinkedWorktree(kept, IdentityOf(kept), true)
	assert.ErrorContains(t, err, "not all of")
	t.Setenv("PATH", path)
	assert.Equal(t, "linked", InspectWorktree(kept).Kind)
	assert.True(t, registered(kept))
	require.NoError(t, os.Chmod(closed, 0o755))
	_, err = EmptyLinkedWorktree(kept, IdentityOf(kept), true)
	require.NoError(t, err)
	assert.NoDirExists(t, kept)
}
