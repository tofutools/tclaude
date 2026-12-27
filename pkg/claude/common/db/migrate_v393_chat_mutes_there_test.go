package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A database from before can be taken there, and back by dropping what is new. Then: what is muted
// again has the new time, and each ends by itself.
func TestMigrateV392toV393_ChatMutesThere(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`DROP TABLE chat_mutes_there; UPDATE schema_version SET version = 392`)
	require.NoError(t, err, "and so it can be migrated away from")
	require.NoError(t, migrateV392toV393(d))

	now := time.Now()
	thread := ChatMuteThere{Peer: "inst_a", Channel: "ch_a", Thread: "po_a", Address: "ch:web/plans", Until: now.Add(time.Hour)}
	for _, m := range []ChatMuteThere{{Peer: "inst_a"}, {Peer: "inst_a", Channel: "ch_a"}, thread} {
		require.NoError(t, SetChatMuteThere(m))
	}
	thread.Until = now.Add(2 * time.Hour)
	require.NoError(t, SetChatMuteThere(thread))
	left := func(after time.Duration) int {
		t.Helper()
		require.NoError(t, EndChatMutes(now.Add(after)))
		all, err := ListChatMutesThere()
		require.NoError(t, err)
		return len(all)
	}
	assert.Equal(t, 3, left(90*time.Minute))
	assert.Equal(t, 2, left(3*time.Hour))
	was, err := EndChatMuteThere(ChatMuteThere{Peer: "inst_a"})
	require.NoError(t, err)
	assert.True(t, was)
	was, err = EndChatMuteThere(ChatMuteThere{Peer: "inst_a"})
	require.NoError(t, err)
	assert.False(t, was)
	assert.Equal(t, 1, left(0))
}
