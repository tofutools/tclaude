package agent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSplitEntriesKeepsMultiLineTextAndSubjects(t *testing.T) {
	got := splitEntries("Subject: first\nline 1\n\nline 2\n---\nplain\n---\n\n---\nSubject: only a subject\n")
	require.Equal(t, []map[string]any{
		{"subject": "first", "text": "line 1\n\nline 2"},
		{"text": "plain"},
	}, got, "empty entries and subject-only entries are dropped")
}

func TestReadTextInputTakesOneSource(t *testing.T) {
	text, ok, err := readTextInput("", "-", false, strings.NewReader("from\nstdin\n"))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "from\nstdin\n", text)
	_, _, err = readTextInput("x", "", true, strings.NewReader(""))
	require.Error(t, err)
	_, ok, err = readTextInput("", "", false, nil)
	require.NoError(t, err)
	require.False(t, ok)
}
