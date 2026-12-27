package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A spawn that waits while tclaude is updated still waits, and names no machine; a new one can.
func TestMigrateV386toV387_SpawnQueuePeer(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	old, _, err := InsertSpawnQueueEntry(&SpawnQueueEntry{GroupID: 1, Name: "old", RequesterKind: SpawnRequesterDashboard}, `{"name":"old"}`, 0)
	require.NoError(t, err)
	_, err = d.Exec(`ALTER TABLE spawn_queue DROP COLUMN requester_peer; UPDATE schema_version SET version = 386`)
	require.NoError(t, err)
	require.NoError(t, migrateV386toV387(d))
	e, err := GetSpawnQueueEntry(old)
	require.NoError(t, err)
	assert.True(t, e.Active())
	assert.Equal(t, SpawnRequesterDashboard, e.RequesterKind)
	assert.Empty(t, e.RequesterPeer)

	id, _, err := InsertSpawnQueueEntry(&SpawnQueueEntry{GroupID: 1, Name: "new", RequesterKind: SpawnRequesterPeer, RequesterPeer: "machine"}, `{}`, 0)
	require.NoError(t, err)
	e, err = GetSpawnQueueEntry(id)
	require.NoError(t, err)
	assert.Equal(t, "machine", e.RequesterPeer)
}
