package agentd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/doctor"
)

func TestDatabaseStructureCheck(t *testing.T) {
	setupTestDB(t)
	d, err := db.Open()
	require.NoError(t, err)
	got := databaseStructureCheck()
	assert.Equal(t, []any{doctor.SeverityOK, "Database structure: as expected", ""}, []any{got.Severity, got.Title, got.Detail})

	_, err = d.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`)
	require.NoError(t, err)
	got = databaseStructureCheck()
	assert.Equal(t, doctor.SeverityInfo, got.Severity, "nothing misses it")
	assert.Contains(t, got.Detail, "Extra: table notes.")

	_, err = d.Exec(`DROP TABLE chat_reactions`)
	require.NoError(t, err)
	got = databaseStructureCheck()
	assert.Equal(t, doctor.SeverityWarning, got.Severity)
	assert.Contains(t, got.Detail, "Missing: table chat_reactions. Extra: table notes.")
	assert.Contains(t, got.Detail, "don't delete the database")
}
