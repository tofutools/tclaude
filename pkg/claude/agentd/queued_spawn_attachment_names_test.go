package agentd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// A queued spawn keeps only files of its own folder, by their plain names.
func TestQueuedSpawnAttachmentNames(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	old := queuedSpawnAttachmentsBase
	queuedSpawnAttachmentsBase = filepath.Join(base, "queued")
	t.Cleanup(func() { queuedSpawnAttachmentsBase = old })

	dir := queuedSpawnAttachmentsDir(7)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o700))
	outside := filepath.Join(base, "outside.txt")
	for _, path := range []string{outside, filepath.Join(dir, "kept.txt"), filepath.Join(dir, "..two dots.txt"), filepath.Join(dir, "sub", "below.txt")} {
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	}
	store := func(name string) error {
		draft, err := json.Marshal(map[string]any{"attachments": []map[string]string{{"name": name}}})
		require.NoError(t, err)
		_, _, err = storeQueuedSpawnAttachments(7, string(draft))
		return err
	}
	for _, name := range []string{"kept.txt", "..two dots.txt"} {
		assert.NoError(t, store(name), "name %q", name)
	}
	for _, name := range []string{"", ".", "..", "../../outside.txt", outside, "sub", "sub/below.txt", "./kept.txt", "kept.txt/", "missing.txt", "kept.txt\x00"} {
		assert.ErrorContains(t, store(name), "is not stored with this queued spawn", "name %q", name)
	}
}
