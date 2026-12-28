package agentd

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

func TestOpenLFSObject_onlyOrdinaryFilesOfTheRepository(t *testing.T) {
	w := newRealGitFetchWorld(t)
	w.session.ownRoot = w.agent
	defer w.session.closeLFSFolder()
	const content = "content"
	const oid = "ed7002b439e9ac845f22357d822bac1444730fbdb6016d3ec9432297b9ec9f73" // its sha256
	store := filepath.Join(w.agent, ".git", "lfs", "objects")
	folder := filepath.Join(store, oid[:2], oid[2:4])
	require.NoError(t, os.MkdirAll(folder, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(folder, oid), []byte(content), 0o644))
	ctx := context.Background()

	file, err := openLFSObject(ctx, w.session, oid)
	require.NoError(t, err)
	got, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, content, string(got))
	require.NoError(t, file.Close())

	copied, err := w.session.copyLFSFile(ctx, t.TempDir(), repogit.LFSPointer{OID: oid, Size: int64(len(content))})
	require.NoError(t, err)
	got, err = io.ReadAll(copied)
	require.NoError(t, err)
	assert.Equal(t, content, string(got))
	require.NoError(t, copied.Close())

	for name, change := range map[string]func(){
		"a link": func() {
			require.NoError(t, os.Symlink(filepath.Join(w.agent, ".git", "HEAD"), filepath.Join(folder, oid)))
		},
		"a folder": func() { require.NoError(t, os.Mkdir(filepath.Join(folder, oid), 0o755)) },
		"nothing":  func() {},
	} {
		require.NoError(t, os.RemoveAll(filepath.Join(folder, oid)))
		change()
		_, err = openLFSObject(ctx, w.session, oid)
		assert.Error(t, err, name)
	}

	elsewhere := filepath.Join(w.root, "elsewhere")
	require.NoError(t, os.MkdirAll(elsewhere, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(elsewhere, oid), []byte(content), 0o644))
	require.NoError(t, os.RemoveAll(folder))
	require.NoError(t, os.Symlink(elsewhere, folder))
	_, err = openLFSObject(ctx, w.session, oid)
	assert.Error(t, err, "through a linked folder")
	_, err = openLFSObject(ctx, w.session, strings.Repeat("a", 3))
	assert.Error(t, err)
}
