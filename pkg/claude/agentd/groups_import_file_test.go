package agentd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openedDir(t *testing.T) *os.Root {
	t.Helper()
	dir, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = dir.Close() })
	return dir
}

func TestMoveFileDoesNotClobberDestinationCreatedAfterPreflight(t *testing.T) {
	from, to := openedDir(t), openedDir(t)
	src := filepath.Join(from.Name(), "conv.jsonl")
	dst := filepath.Join(to.Name(), "conv.jsonl")
	require.NoError(t, os.WriteFile(src, []byte("archive"), 0o600))
	require.NoError(t, os.WriteFile(dst, []byte("local conversation"), 0o600))

	err := moveFile(from, to, "conv.jsonl")
	require.Error(t, err)
	got, readErr := os.ReadFile(dst)
	require.NoError(t, readErr)
	assert.Equal(t, []byte("local conversation"), got)
	_, statErr := os.Stat(src)
	assert.NoError(t, statErr, "failed no-clobber placement keeps its staged source")
}

func TestReserveMissingConversationDoesNotClobberLateDestination(t *testing.T) {
	dir := openedDir(t)
	dst := filepath.Join(dir.Name(), "missing-conv.jsonl")
	require.NoError(t, os.WriteFile(dst, []byte("late local conversation"), 0o600))

	err := reserveFile(dir, "missing-conv.jsonl")
	require.Error(t, err)
	got, readErr := os.ReadFile(dst)
	require.NoError(t, readErr)
	assert.Equal(t, []byte("late local conversation"), got)
}

func TestMoveFileRemovesDestinationWhenSourceUnlinkFails(t *testing.T) {
	from, to := openedDir(t), openedDir(t)
	src := filepath.Join(from.Name(), "conv.jsonl")
	dst := filepath.Join(to.Name(), "conv.jsonl")
	require.NoError(t, os.WriteFile(src, []byte("archive"), 0o600))

	err := moveFileWithRemove(from, to, "conv.jsonl", func(string) error { return assert.AnError })
	require.ErrorIs(t, err, assert.AnError)
	_, statErr := os.Stat(dst)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "failed unlink rolls back the created destination")
	_, statErr = os.Stat(src)
	assert.NoError(t, statErr, "failed unlink keeps the staged source")
}
