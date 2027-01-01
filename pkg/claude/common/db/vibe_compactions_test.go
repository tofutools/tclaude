package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoteVibeCompactions(t *testing.T) {
	setupTestDB(t)
	for i, step := range []struct {
		conv  string
		count int
		news  bool
	}{
		{"a", 0, false}, {"a", 1, true}, {"a", 1, false}, {"a", 3, true},
		{"copy", 2, false}, {"copy", 3, true},
		{"late", 0, false}, {"late", 1, true}, {"late", 0, false}, {"late", 1, false}, {"late", 2, true},
	} {
		news, err := NoteVibeCompactions(step.conv, step.count)
		require.NoError(t, err)
		assert.Equal(t, step.news, news, "step %d", i)
	}
	_, err := NoteVibeCompactions("a", -1)
	assert.Error(t, err)
}
