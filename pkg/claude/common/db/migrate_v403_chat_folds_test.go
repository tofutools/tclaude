package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV402toV403_ChatFolds(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	// The way back.
	_, err = d.Exec(`DROP TABLE chat_folds; UPDATE schema_version SET version = 402`)
	require.NoError(t, err)
	require.NoError(t, migrateV402toV403(d))
	require.NoError(t, migrateV402toV403(d), "again")
	in, err := ChatFoldsOf([]*ChatPost{{ID: "po_000000000001", RootID: "po_000000000000"}})
	require.NoError(t, err)
	assert.Empty(t, in)
}
