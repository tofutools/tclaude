package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV401toV402_ChatCopies(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	// The way back.
	_, err = d.Exec(`DROP TABLE chat_folds; DROP TABLE chat_copied_posts; DROP TABLE chat_copies; UPDATE schema_version SET version = 401`)
	require.NoError(t, err)
	require.NoError(t, migrateV401toV402(d))
	require.NoError(t, migrateV401toV402(d), "again")
	require.NoError(t, migrateV402toV403(d))
	in, err := ChatContinuedIn([]*ChatPost{{ID: "po_000000000000"}})
	require.NoError(t, err)
	assert.Empty(t, in)
}
