package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const (
	vibeIDA = "11111111-1111-4111-8111-111111111111"
	vibeIDB = "11111111-2222-4222-8222-222222222222"
	vibeIDC = "33333333-3333-4333-8333-333333333333"
)

// writeVibeSession writes the two files a listing reads, as Vibe 3.2.9 does
// (the fields that matter here). An empty kind leaves the summary out.
func writeVibeSession(t *testing.T, root, id, cwd, title, source, preview, kind, bumped string) {
	t.Helper()
	dir := filepath.Join(root, id)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	quoted := "null"
	if title != "" {
		quoted = fmt.Sprintf("%q", title)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "meta.json"), fmt.Appendf(nil,
		`{"session_id":%q,"parent_session_id":null,"start_time":"2027-01-01T18:07:26.755000+00:00",
		"end_time":"2027-01-01T18:08:04.327000+00:00","git_branch":null,"environment":{"working_directory":%q},
		"title":%s,"title_source":%q,"bumped_at":%q,"archived_at":null}`, id, cwd, quoted, source, bumped), 0o600))
	if kind == "" {
		return
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "listing-summary.json"), fmt.Appendf(nil,
		`{"summary_version":1,"entry":{"session_id":%q,"session":{"id":%q,"title":%s,"preview":%q},
		"identity":{"kind":%q,"session_id":%q}}}`, id, id, quoted, preview, kind, id), 0o600))
}

func vibeStoreForTest(t *testing.T) (vibeConvStore, string) {
	t.Helper()
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("VIBE_HOME", "")
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	return vibeConvStore{}, filepath.Join(home, ".vibe", "logs", "session", "unified")
}

func TestVibeConvStoreListsSessions(t *testing.T) {
	store, root := vibeStoreForTest(t)
	entries, err := store.ListConvs("")
	require.NoError(t, err)
	assert.Empty(t, entries, "no Vibe yet")

	project, other := t.TempDir(), t.TempDir()
	writeVibeSession(t, root, vibeIDA, project, "", "auto", "first question here", "root", "2027-01-01T18:09:00+00:00")
	writeVibeSession(t, root, vibeIDB, other, "made up by Vibe", "auto", "", "", "2027-01-01T18:08:00+00:00")
	writeVibeSession(t, root, vibeIDC, project, "", "auto", "a subagent's task", "subagent", "2027-01-01T18:09:00+00:00")
	for name, content := range map[string]string{
		"44444444-4444-4444-8444-444444444444": `{"session_id":"44444444`, // being written
		"55555555-5555-4555-8555-555555555555": `{"session_id":"` + vibeIDA + `"}`,
		"no-session":                           `{"session_id":"no-session"}`,
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, name), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, name, "meta.json"), []byte(content), 0o600))
	}

	entries, err = store.ListConvs("")
	require.NoError(t, err)
	require.Len(t, entries, 2)
	first := entries[0]
	assert.Equal(t, vibeIDA, first.SessionID)
	assert.Equal(t, "first question here", first.DisplayTitle())
	assert.Equal(t, project, first.ProjectPath)
	assert.Equal(t, "2027-01-01T18:07:26Z", first.Created)
	assert.Equal(t, "2027-01-01T18:09:00Z", first.Modified)
	assert.Equal(t, VibeName, first.Harness)
	assert.Equal(t, "made up by Vibe", entries[1].DisplayTitle(), "listed without a summary too")

	entries, err = store.ListConvs(other)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, vibeIDB, entries[0].SessionID)

	_, err = store.Resolve("11111111", project, true)
	require.ErrorContains(t, err, "ambiguous")
	ref, err := store.Resolve("11111111", project, false)
	require.NoError(t, err)
	assert.Equal(t, &ConvRef{ConvID: vibeIDA, ProjectPath: project, Harness: VibeName}, ref)
	for id, want := range map[string]bool{vibeIDA: true, vibeIDC: false, "../" + vibeIDA: false, "": false} {
		got, err := store.Exists(id, "")
		require.NoError(t, err)
		assert.Equal(t, want, got, id)
	}
}

// Vibe keeps the titles that /rename gives; tclaude keeps those it gives while
// no pane runs. The later one shows, and Vibe's files are never written.
func TestVibeConvStoreShowsTheLaterTitle(t *testing.T) {
	store, root := vibeStoreForTest(t)
	shown := func(want string) {
		t.Helper()
		title, err := store.Title(vibeIDA)
		require.NoError(t, err)
		assert.Equal(t, want, title)
		for range 2 { // the second time from the cache the first one wrote
			entries, err := store.ListConvs("")
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, want, entries[0].DisplayTitle())
		}
	}
	native := func(title, source string) {
		writeVibeSession(t, root, vibeIDA, "/p", title, source, "first question", "root", "2027-01-01T18:09:00+00:00")
	}

	require.NoError(t, store.SetTitle(vibeIDA, "named before the first turn"))
	native("", "auto")
	shown("named before the first turn")
	native("made up by Vibe", "auto")
	shown("named before the first turn")
	native("renamed in the pane", "manual")
	shown("renamed in the pane")
	meta := filepath.Join(root, vibeIDA, "meta.json")
	before, err := os.ReadFile(meta)
	require.NoError(t, err)
	require.NoError(t, store.SetTitle(vibeIDA, "renamed in tclaude"))
	shown("renamed in tclaude")
	after, err := os.ReadFile(meta)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	native("renamed in the pane again", "manual")
	shown("renamed in the pane again")

	// A rename that comes while a scan is under way, after it read the row.
	native("renamed in the pane once more", "manual")
	row, err := db.GetConvIndex(vibeIDA)
	require.NoError(t, err)
	session, ok := store.find(vibeIDA)
	require.True(t, ok)
	require.NoError(t, store.SetTitle(vibeIDA, "renamed meanwhile"))
	require.NoError(t, syncVibeSession(&session, row))
	shown("renamed meanwhile")

	require.Error(t, store.SetTitle(vibeIDA, " "))
	require.Error(t, store.SetTitle(strings.ToUpper("no id"), "x"))
}
