package gitwork

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func TestClone(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/f", "one\n", 0o644)
	w.write("repo/run", "#!/bin/sh\n", 0o755)
	w.commit()
	w.git("branch", "other")
	w.git("tag", "beside", w.git("commit-tree", "HEAD^{tree}", "-m", "on no branch"))
	server := w.server()
	w.git("config", "--global", "init.defaultObjectFormat", "sha256")
	for name, unborn := range map[string]string{"same": "main", "another": "trunk"} {
		w.git("config", "--global", "init.defaultBranch", unborn)
		path := filepath.Join(w.root, name)
		done, err := Clone(context.Background(), server, path)
		require.NoError(t, err)
		assert.NoError(t, done.NoUpstream)
		assert.Equal(t, "one\n", w.read(name+"/f"))
		w.clean(path)
		assert.Equal(t, "main", w.git("-C", path, "symbolic-ref", "--short", "HEAD"))
		assert.Equal(t, "origin/main", w.git("-C", path, "rev-parse", "--abbrev-ref", "@{upstream}"))
		theirs := filepath.Join(w.root, name+"-git")
		w.git("clone", "-q", server, theirs)
		const refs = "--format=%(refname) %(objectname) %(symref)"
		assert.Equal(t, w.git("-C", theirs, "for-each-ref", refs), w.git("-C", path, "for-each-ref", refs), "as git does it")
		assert.Equal(t, w.git("-C", theirs, "config", "--local", "--list"), w.git("-C", path, "config", "--local", "--list"))
	}
}

func TestClone_emptyAndFailed(t *testing.T) {
	w := newWorldWithDB(t)
	ctx := context.Background()
	empty := filepath.Join(w.root, "empty.git")
	w.git("init", "-q", "--bare", empty)
	_, err := Clone(ctx, empty, filepath.Join(w.root, "empty"))
	require.NoError(t, err)
	assert.DirExists(t, filepath.Join(w.root, "empty", ".git"))

	none := filepath.Join(w.root, "none.git")
	_, err = Clone(ctx, none, filepath.Join(w.root, "new"))
	require.Error(t, err)
	assert.NoDirExists(t, filepath.Join(w.root, "new"))
	there := filepath.Join(w.root, "there")
	require.NoError(t, os.Mkdir(there, 0o755))
	_, err = Clone(ctx, none, there)
	require.Error(t, err)
	left, err := os.ReadDir(there)
	require.NoError(t, err)
	assert.Empty(t, left)

	w.write("there/mine", "mine\n", 0o644)
	_, err = Clone(ctx, empty, there)
	require.ErrorContains(t, err, "not empty")
	assert.Equal(t, "mine\n", w.read("there/mine"))
}

func TestClone_programs(t *testing.T) {
	w := newWorldWithDB(t)
	ctx := context.Background()
	w.write("repo/f", "one\n", 0o644)
	w.commit()
	server := w.server()
	w.write("template/hooks/post-checkout", "#!/bin/sh\necho ran > ran\nexit 3\n", 0o755)
	w.git("config", "--global", "init.templateDir", filepath.Join(w.root, "template"))
	done, err := Clone(ctx, server, filepath.Join(w.root, "asks"))
	require.NoError(t, err)
	assert.Equal(t, []string{"post-checkout"}, names(done.LeftOut))
	assert.NoFileExists(t, filepath.Join(w.root, "asks", "ran"))

	// Without asking it's git's own clone, the hook and all.
	require.NoError(t, db.SetGitProgramsWithoutAsking(true, time.Now()))
	done, err = Clone(ctx, server, filepath.Join(w.root, "plain"))
	require.Error(t, err, "the hook's exit is git's")
	assert.True(t, done.Begun)
	assert.Equal(t, "one\n", w.read("plain/f"))
	assert.Equal(t, "ran\n", w.read("plain/ran"))
	done, err = Clone(ctx, filepath.Join(w.root, "none"), filepath.Join(w.root, "new"))
	require.Error(t, err)
	assert.False(t, done.Begun)
	assert.NoDirExists(t, filepath.Join(w.root, "new"))

	// One that was stopped is no repository to go on with.
	stopped, stop := context.WithCancel(ctx)
	stop()
	w.git("init", "-q", filepath.Join(w.root, "part"))
	done, err = clonedPlain(stopped, filepath.Join(w.root, "part"), errors.New("killed"))
	require.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "a part of it is left")
	assert.False(t, done.Begun)
}
