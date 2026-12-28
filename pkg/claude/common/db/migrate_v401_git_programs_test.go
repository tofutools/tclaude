package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV400toV401_GitPrograms(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	// The way back.
	_, err = d.Exec(`DROP TABLE git_programs; UPDATE schema_version SET version = 400`)
	require.NoError(t, err)
	require.NoError(t, migrateV400toV401(d))
	require.NoError(t, migrateV400toV401(d), "again")
	list, err := ListGitPrograms(true)
	require.NoError(t, err)
	assert.Empty(t, list)
	_, err = d.Exec(`INSERT INTO git_programs (repo, kind, name, fingerprint, origin, file, refused, found_at, seen_at, allowed_at, content, file_content)
		VALUES ('/r', 'hook', 'h', 'f', '', '', 'too_long', 1, 1, 1, x'', x'')`)
	assert.Error(t, err, "the table itself refuses to allow what is refused")
}
