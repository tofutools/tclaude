package agentd

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumeOperatorAttachmentBatchCopiesOnlyDaemonStaging(t *testing.T) {
	staging := t.TempDir()
	durable := t.TempDir()
	previousStaging := spawnAttachmentsBase
	previousDurable := operatorMessageAttachmentsBase
	spawnAttachmentsBase = staging
	operatorMessageAttachmentsBase = durable
	t.Cleanup(func() {
		spawnAttachmentsBase = previousStaging
		operatorMessageAttachmentsBase = previousDurable
	})

	batch := filepath.Join(staging, "batch-1")
	require.NoError(t, os.MkdirAll(batch, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(batch, "notes.txt"), []byte("hello"), 0o600))
	attachments, destDir, err := consumeOperatorAttachmentBatch("batch-1")
	require.NoError(t, err)
	require.Len(t, attachments, 1)
	assert.Equal(t, "notes.txt", attachments[0].Filename)
	assert.Equal(t, int64(5), attachments[0].SizeBytes)
	assert.Equal(t, destDir, filepath.Dir(attachments[0].StoragePath))
	got, err := os.ReadFile(attachments[0].StoragePath)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(got))
}

// An upload's files keep the order in which they were attached.
func TestConsumeOperatorAttachmentBatchKeepsTheOrder(t *testing.T) {
	staging, durable := spawnAttachmentsBase, operatorMessageAttachmentsBase
	spawnAttachmentsBase, operatorMessageAttachmentsBase = t.TempDir(), t.TempDir()
	t.Cleanup(func() { spawnAttachmentsBase, operatorMessageAttachmentsBase = staging, durable })

	want := []string{"second.txt", "a.txt", "z.txt", "b.txt"}
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	for _, name := range want {
		part, err := mw.CreateFormFile("files", name)
		require.NoError(t, err)
		_, _ = part.Write([]byte(name))
	}
	require.NoError(t, mw.Close())
	r := httptest.NewRequest(http.MethodPost, "/api/spawn-attachments", &form)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	storeDashboardAttachments(w, r, spawnAttachmentsBaseDir(), true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var upload spawnAttachmentsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &upload))

	attachments, _, err := consumeOperatorAttachmentBatch(upload.Token)
	require.NoError(t, err)
	var got []string
	for _, a := range attachments {
		got = append(got, a.Filename)
	}
	assert.Equal(t, want, got)
}

func TestConsumeOperatorAttachmentBatchRejectsForgedPathToken(t *testing.T) {
	_, _, err := consumeOperatorAttachmentBatch("../outside")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid attachment token")
}

func TestRemoveDaemonStagedAttachmentBatchForgetsIssuedPaths(t *testing.T) {
	isolateSpawnAttachmentsBase(t)
	batch := filepath.Join(spawnAttachmentsBaseDir(), "batch-issued")
	require.NoError(t, os.MkdirAll(batch, 0o700))
	staged := filepath.Join(batch, "shot.png")
	require.NoError(t, os.WriteFile(staged, []byte("image"), 0o600))
	registerDaemonStagedAttachment(staged)
	_, issued := daemonStagedAttachmentIdentity(staged)
	require.True(t, issued)

	require.NoError(t, removeDaemonStagedAttachmentBatch(batch))
	_, issued = daemonStagedAttachmentIdentity(staged)
	assert.False(t, issued, "deleted operator-message batches must leave no issuance record")
}

func TestAttachmentReconcilePreservesFreshUnreferencedCopy(t *testing.T) {
	setupTestDB(t)
	durable := t.TempDir()
	previousDurable := operatorMessageAttachmentsBase
	operatorMessageAttachmentsBase = durable
	t.Cleanup(func() { operatorMessageAttachmentsBase = previousDurable })

	fresh := filepath.Join(durable, "fresh")
	stale := filepath.Join(durable, "stale")
	require.NoError(t, os.WriteFile(fresh, []byte("copying"), 0o600))
	require.NoError(t, os.WriteFile(stale, []byte("orphan"), 0o600))
	old := time.Now().Add(-2 * agentMessageAttachmentOrphanGrace)
	require.NoError(t, os.Chtimes(stale, old, old))

	reconcileAgentMessageAttachments()

	_, err := os.Stat(fresh)
	require.NoError(t, err, "fresh file may still be in the copy-to-commit window")
	_, err = os.Stat(stale)
	assert.ErrorIs(t, err, os.ErrNotExist, "aged crash orphan should be removed")
}
