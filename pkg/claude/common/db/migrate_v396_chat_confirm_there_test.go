package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The notices that are there are questions as before, and the columns can be dropped again.
func TestMigrateV395toV396_ChatConfirmThere(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`ALTER TABLE chat_notices DROP COLUMN confirm; ALTER TABLE chat_notices_there DROP COLUMN confirm; UPDATE schema_version SET version = 395;
		INSERT INTO chat_notices (post_id, root_id, channel_id, group_ref, participant, why, state, created_at) VALUES ('po_1', 'po_1', 'ch_1', 'grp_1', 'peer:x', 'asked', 'new', 1);
		INSERT INTO chat_notices_there (peer, group_ref, channel, thread, post, participant, why, created_at) VALUES ('x', 'grp_1', 'ch_1', 'po_1', 'po_1', 'operator', 'asked', 1)`)
	require.NoError(t, err)
	require.NoError(t, migrateV395toV396(d))
	require.NoError(t, migrateV395toV396(d), "again")
	var here, there int
	require.NoError(t, d.QueryRow(`SELECT (SELECT COUNT(*) FROM chat_notices WHERE confirm = 0), (SELECT COUNT(*) FROM chat_notices_there WHERE confirm = 0)`).Scan(&here, &there))
	assert.Equal(t, [2]int{1, 1}, [2]int{here, there})
}
