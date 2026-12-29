package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV403toV404_WorktreesMade(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	// The way back.
	_, err = d.Exec(`DROP TABLE worktrees_made; UPDATE schema_version SET version = 403`)
	require.NoError(t, err)
	require.NoError(t, migrateV403toV404(d))
	require.NoError(t, migrateV403toV404(d), "again")
	made, err := WorktreeMadeAt("/none")
	require.NoError(t, err)
	assert.Nil(t, made)
}
