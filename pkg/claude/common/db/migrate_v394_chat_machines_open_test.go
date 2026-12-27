package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A database from before can be taken there, closed, and back by dropping what is new. Then: the
// message and the record are stored both or not at all, and once.
func TestMigrateV393toV394_ChatMachinesOpen(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`DROP TABLE chat_machines_open; UPDATE schema_version SET version = 393`)
	require.NoError(t, err, "and so it can be migrated away from")
	require.NoError(t, migrateV393toV394(d))
	state := func() (open bool, messages int) {
		t.Helper()
		open, err := ChatMachinesOpen()
		require.NoError(t, err)
		require.NoError(t, d.QueryRow(`SELECT count(*) FROM human_messages`).Scan(&messages))
		return open, messages
	}
	open, messages := state()
	assert.False(t, open)
	assert.Zero(t, messages)

	_, err = d.Exec(`CREATE TRIGGER no_message BEFORE INSERT ON human_messages BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	require.NoError(t, err)
	_, err = OpenChatMachines(&HumanMessage{Subject: "links"})
	require.Error(t, err)
	open, _ = state()
	assert.False(t, open, "nobody was told")
	_, err = d.Exec(`DROP TRIGGER no_message`)
	require.NoError(t, err)

	for _, want := range []bool{true, false} {
		opened, err := OpenChatMachines(&HumanMessage{Subject: "links"})
		require.NoError(t, err)
		assert.Equal(t, want, opened)
		open, messages = state()
		assert.True(t, open)
		assert.Equal(t, 1, messages)
	}
}
