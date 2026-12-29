package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The mutes that are there stay, and the table can be dropped again.
func TestMigrateV407toV408_ChatMutesOver(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	// The way back.
	_, err = d.Exec(`DROP TABLE chat_mutes_over; UPDATE schema_version SET version = 407;
		INSERT INTO chat_channels (id, kind, private, created_by, created_at) VALUES ('ch_1', 'direct', 1, 'operator', 1);
		INSERT INTO chat_mutes (channel_id, ends_at, created_at) VALUES ('ch_1', 5, 1)`)
	require.NoError(t, err)
	require.NoError(t, migrateV407toV408(d))
	require.NoError(t, migrateV407toV408(d), "again")
	mutes, err := ListChatMutes()
	require.NoError(t, err)
	assert.Len(t, mutes, 1)
	require.NoError(t, EndChatMutes(time.Now()))
	over, total, err := ListChatMutesOver(5)
	require.NoError(t, err)
	require.Len(t, over, 1)
	assert.Equal(t, []any{"ch_1", 1}, []any{over[0].Mute.ChannelID, total})
	_, err = d.Exec(`DELETE FROM chat_channels`)
	require.NoError(t, err)
	_, total, err = ListChatMutesOver(5)
	require.NoError(t, err)
	assert.Zero(t, total, "it goes with its channel")
}
