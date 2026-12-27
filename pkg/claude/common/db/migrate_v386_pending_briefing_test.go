package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An agent that waits while tclaude is updated has no briefing on its row; a new one has it.
func TestMigrateV385toV386_PendingBriefing(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	require.NoError(t, InsertPendingSpawn(&PendingSpawn{Label: "old", InitialMessage: "Paint the shed"}))
	_, err = d.Exec(`ALTER TABLE pending_spawns DROP COLUMN briefing; ALTER TABLE pending_spawns DROP COLUMN briefing_in_prompt; UPDATE schema_version SET version = 385`)
	require.NoError(t, err)
	require.NoError(t, migrateV385toV386(d))
	old, err := GetPendingSpawn("old")
	require.NoError(t, err)
	assert.Nil(t, old.Briefing)
	assert.Equal(t, "Paint the shed", old.InitialMessage)

	for _, want := range []PendingBriefing{{Body: "All of it", InPrompt: true}, {Body: "All of it"}, {}} {
		require.NoError(t, InsertPendingSpawn(&PendingSpawn{Label: "new", Briefing: &want}))
		got, err := GetPendingSpawn("new")
		require.NoError(t, err)
		assert.Equal(t, &want, got.Briefing)
	}
}

// A row that is put back keeps its spawner after that has been deleted.
func TestInsertPendingSpawn_KeepsADeletedSpawner(t *testing.T) {
	setupTestDB(t)
	require.NoError(t, InsertPendingSpawn(&PendingSpawn{Label: "a", SpawnedByConv: "gone", SpawnedByAgent: "agt_gone", ReplyToConv: "gone", ReplyToAgent: "agt_gone"}))
	got, err := GetPendingSpawn("a")
	require.NoError(t, err)
	assert.Equal(t, "agt_gone", got.SpawnedByAgent)
	assert.Equal(t, "agt_gone", got.ReplyToAgent)
}
