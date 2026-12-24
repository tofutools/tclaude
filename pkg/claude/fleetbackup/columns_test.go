package fleetbackup

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const columnsFile = "testdata/columns_without_paths.txt"

// A restore on another machine rewrites the columns that hold a path. A new
// column has to be looked at: does it hold one, and is it looked up again?
func TestEveryTextColumnIsClassified(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	d, err := db.Open()
	require.NoError(t, err)
	tx, err := d.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	all, err := textColumns(t.Context(), tx)
	require.NoError(t, err)

	raw, err := os.ReadFile(columnsFile)
	require.NoError(t, err)
	without := map[string]bool{}
	for line := range strings.Lines(string(raw)) {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			without[line] = true
		}
	}
	var unclassified []string
	exists := map[string]bool{}
	for _, c := range all {
		name := c[0] + "." + c[1]
		exists[name] = true
		if pathColumns[name] == 0 && !without[name] && !slices.Contains(machineTables, c[0]) &&
			!strings.Contains(c[0], "_fts") {
			unclassified = append(unclassified, name)
		}
		assert.False(t, pathColumns[name] != 0 && without[name], "%s is in both lists", name)
	}
	assert.Empty(t, unclassified, "new text columns: if one can hold a file path, add it to pathColumns in columns.go, else to %s", columnsFile)
	for name := range pathColumns {
		assert.True(t, exists[name], "pathColumns names %s, which is gone", name)
	}
	for name := range without {
		assert.True(t, exists[name], "%s names %s, which is gone", columnsFile, name)
	}
}
