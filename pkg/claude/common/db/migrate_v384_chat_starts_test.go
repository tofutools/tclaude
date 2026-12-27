package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A database from before can be taken there, and back by dropping what is new.
func TestMigrateV383toV384_ChatStarts(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	_, err = d.Exec(`DROP TABLE chat_starts; ALTER TABLE agent_groups DROP COLUMN chat_start_channel; UPDATE schema_version SET version = 383`)
	require.NoError(t, err, "and so it can be migrated away from")
	require.NoError(t, migrateV383toV384(d))
	g, err := GetAgentGroupByName("alpha")
	require.NoError(t, err)
	assert.Empty(t, g.ChatStartChannel, "the main channel")
	open, err := ListChatStarting()
	require.NoError(t, err)
	assert.Empty(t, open)
}
