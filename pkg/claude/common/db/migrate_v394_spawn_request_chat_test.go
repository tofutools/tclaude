package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// A request that waits when the database is migrated keeps all that it has, and asks for no thread.
func TestMigrateV393toV394_SpawnRequestChat(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	before, err := InsertFederationSpawnRequest(&FederationSpawnRequest{FromInstance: "inst_a", EnvelopeID: "one", Brief: "old", ExpiresAt: time.Now().Add(time.Hour)}, 0)
	require.NoError(t, err)
	_, err = d.Exec(`ALTER TABLE federation_spawn_requests DROP COLUMN chat;
ALTER TABLE federation_spawn_requests DROP COLUMN chat_result; UPDATE schema_version SET version = 393`)
	require.NoError(t, err)
	require.NoError(t, migrateV393toV394(d))
	old, err := GetFederationSpawnRequest(before)
	require.NoError(t, err)
	assert.Equal(t, "old", old.Brief)
	assert.Nil(t, old.Chat)
	assert.Nil(t, old.ChatResult)

	place := &proto.SpawnChatPlace{Channel: "plans", Groups: []string{"grp_a"}}
	id, err := InsertFederationSpawnRequest(&FederationSpawnRequest{FromInstance: "inst_a", EnvelopeID: "two", Brief: "new", Chat: place, ExpiresAt: time.Now().Add(time.Hour)}, 0)
	require.NoError(t, err)
	result := proto.SpawnChatResult{Thread: "po_a", Channel: "ch:web/plans"}
	require.NoError(t, SetFederationSpawnChatResult(id, result))
	got, err := GetFederationSpawnRequest(id)
	require.NoError(t, err)
	assert.Equal(t, place, got.Chat)
	assert.Equal(t, &result, got.ChatResult)
}
