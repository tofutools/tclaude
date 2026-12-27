package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The version says that all is done, and something of it is not there, or more than that.
func TestStructureDiff(t *testing.T) {
	d := freshMigratedDB(t)
	diff, err := structureDiff(d)
	require.NoError(t, err)
	assert.Equal(t, StructureDiff{}, diff)

	for _, q := range []string{
		// The same columns in another order, as a migration may leave them.
		`ALTER TABLE agent_groups DROP COLUMN mission_header`,
		`ALTER TABLE agent_groups ADD COLUMN mission_header TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_groups ADD COLUMN mine TEXT`,
		`ALTER TABLE agent_groups RENAME COLUMN descr TO description`,
		`DROP TABLE chat_reactions`,
		`DROP INDEX idx_participant_about_agent`,
		`DROP TRIGGER agent_messages_fts_ai`,
		`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`,
		`CREATE INDEX notes_body ON notes(body)`,
		`CREATE INDEX groups_mine ON agent_groups(mine)`,
	} {
		_, err := d.Exec(q)
		require.NoError(t, err, q)
	}
	diff, err = structureDiff(d)
	require.NoError(t, err)
	assert.Equal(t, StructureDiff{
		Missing: []string{"column agent_groups.descr", "index idx_participant_about_agent", "table chat_reactions", "trigger agent_messages_fts_ai"},
		Extra:   []string{"column agent_groups.description", "column agent_groups.mine", "index groups_mine", "table notes"},
	}, diff)

	_, err = d.Exec(`UPDATE schema_version SET version = version - 1`)
	require.NoError(t, err)
	_, err = structureDiff(d)
	assert.ErrorContains(t, err, "the database is at version")
}

func TestCheckStructureReadsOnly(t *testing.T) {
	setupTestDB(t)
	_, err := Open()
	require.NoError(t, err)
	diff, err := CheckStructure()
	require.NoError(t, err)
	assert.Equal(t, StructureDiff{}, diff)

	t.Setenv("HOME", t.TempDir())
	_, err = CheckStructure()
	assert.Error(t, err)
	assert.NoFileExists(t, DBPath(), "it makes no database")
}
