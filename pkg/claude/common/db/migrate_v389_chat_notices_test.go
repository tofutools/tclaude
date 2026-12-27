package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A database from before can be taken there, and back by dropping what is new.
func TestMigrateV388toV389_ChatNotices(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`DROP TABLE chat_notices; UPDATE schema_version SET version = 388`)
	require.NoError(t, err, "and so it can be migrated away from")
	require.NoError(t, migrateV388toV389(d))
	require.NoError(t, migrateV396toV397(d)) // what is read now has its column
	due, err := OpenChatNotices(0, 10)
	require.NoError(t, err)
	assert.Empty(t, due)
}
