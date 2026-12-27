package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The threads that are there stay as they are, and the column can be dropped again.
func TestMigrateV394toV395_ChatUntold(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`ALTER TABLE chat_threads DROP COLUMN waits_untold; UPDATE schema_version SET version = 394;
		INSERT INTO chat_channels (id, kind, name, created_by, created_at, updated_at) VALUES ('ch_1', 'direct', 'x', 'operator', 1, 1);
		INSERT INTO chat_posts (id, channel_id, seq, author, body, version, created_at) VALUES ('po_1', 'ch_1', 1, 'operator', 'x', 1, 1);
		INSERT INTO chat_threads (root_id, channel_id, waits_for, updated_at, version) VALUES ('po_1', 'ch_1', 'agt_a', 1, 1)`)
	require.NoError(t, err)
	require.NoError(t, migrateV394toV395(d))
	require.NoError(t, migrateV394toV395(d), "again")
	threads, err := ChatThreadsOf([]*ChatPost{{ID: "po_1"}})
	require.NoError(t, err)
	assert.Equal(t, "agt_a", threads["po_1"].WaitsFor)
	assert.Empty(t, threads["po_1"].Untold)
}
