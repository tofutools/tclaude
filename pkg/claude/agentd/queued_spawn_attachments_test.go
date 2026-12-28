package agentd

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// Only a plain file directly in the folder of the queued spawn is opened.
func TestOpenQueuedSpawnAttachment_OnlyPlainFilesInItsFolder(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	dir := filepath.Join(base, "spawn")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "folder.txt"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("notes"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(base, "outside.txt"), []byte("outside"), 0o600))
	require.NoError(t, os.Symlink("notes.txt", filepath.Join(dir, "inside-link.txt")))
	require.NoError(t, os.Symlink(filepath.Join(base, "outside.txt"), filepath.Join(dir, "outside-link.txt")))

	f, status, msg := openQueuedSpawnAttachment(dir, "notes.txt")
	require.NotNil(t, f, "%d %s", status, msg)
	got, err := io.ReadAll(f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	assert.Equal(t, "notes", string(got))

	for name, want := range map[string]int{
		"missing.txt": http.StatusNotFound, "folder.txt": http.StatusNotFound,
		"inside-link.txt": http.StatusNotFound, "outside-link.txt": http.StatusNotFound,
		"../outside.txt": http.StatusBadRequest, "": http.StatusBadRequest,
	} {
		f, status, _ := openQueuedSpawnAttachment(dir, name)
		assert.Nil(t, f, name)
		assert.Equal(t, want, status, name)
	}
	f, status, _ = openQueuedSpawnAttachment(filepath.Join(base, "gone"), "notes.txt")
	assert.Nil(t, f)
	assert.Equal(t, http.StatusNotFound, status, "a folder that is gone")
}
