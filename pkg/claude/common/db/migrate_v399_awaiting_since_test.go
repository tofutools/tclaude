package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV398toV399_AwaitingSince(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	// The way back.
	_, err = d.Exec(`DROP TRIGGER sessions_awaiting_since; ALTER TABLE sessions DROP COLUMN awaiting_since; UPDATE schema_version SET version = 398`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO sessions (id, tmux_session, cwd, conv_id, status, created_at, updated_at) VALUES ('waits', 't', '/', 'c', 'awaiting_permission', 1, 1)`)
	require.NoError(t, err)
	require.NoError(t, migrateV398toV399(d))
	require.NoError(t, migrateV398toV399(d), "again")

	waits := &SessionRow{ID: "waits", TmuxSession: "t", Cwd: "/", ConvID: "c", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	for _, status := range []string{"awaiting_permission", "awaiting_input"} {
		waits.Status = status
		require.NoError(t, SaveSession(waits))
		assert.Zero(t, awaitingSince(t, "waits"), "since when it waits is not known")
	}
	waits.Status = "working"
	require.NoError(t, SaveSession(waits))
	waits.Status = "awaiting_input"
	require.NoError(t, SaveSession(waits))
	assert.NotZero(t, awaitingSince(t, "waits"), "the next time it is")
}

func awaitingSince(t *testing.T, id string) time.Time {
	t.Helper()
	row, err := LoadSession(id)
	require.NoError(t, err)
	return row.AwaitingSince
}

// Whoever writes the status, the time is that of the change into waiting.
func TestAwaitingSince_StartsWithTheWait(t *testing.T) {
	setupTestDB(t)
	row := &SessionRow{ID: "s", TmuxSession: "t", Cwd: "/", ConvID: "c", Status: "working", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	save := func(status string) {
		t.Helper()
		row.Status, row.UpdatedAt = status, time.Now()
		require.NoError(t, SaveSession(row))
	}
	// set is the daemon's own way to write it.
	set := func(status string) {
		t.Helper()
		was, err := LoadSession("s")
		require.NoError(t, err)
		changed, err := SetSessionStatusIfUnchanged("s", was.Status, was.UpdatedAt, status, "", time.Now())
		require.NoError(t, err)
		require.True(t, changed)
	}
	// from makes a wait an hour old, so that a start anew shows.
	from := func() time.Time {
		t.Helper()
		d, err := Open()
		require.NoError(t, err)
		old := time.Now().Add(-time.Hour)
		_, err = d.Exec(`UPDATE sessions SET awaiting_since = ? WHERE id = 's'`, dbTime(old))
		require.NoError(t, err)
		return awaitingSince(t, "s")
	}
	save("working")
	assert.Zero(t, awaitingSince(t, "s"))

	for name, write := range map[string]func(string){"a hook": save, "the daemon": set} {
		before := time.Now().Truncate(time.Millisecond)
		write("awaiting_permission")
		since := awaitingSince(t, "s")
		assert.False(t, since.Before(before), "%s: %s", name, since)
		assert.False(t, since.After(time.Now()), "%s: %s", name, since)

		began := from()
		write("awaiting_permission")
		write("awaiting_input")
		require.NoError(t, UpdateSessionLastHook("s", time.Now()))
		assert.Equal(t, began, awaitingSince(t, "s"), "%s: it stays while it waits", name)

		write("working")
		assert.Zero(t, awaitingSince(t, "s"), name)
		write("awaiting_input")
		assert.True(t, awaitingSince(t, "s").After(began), "%s: anew", name)
		write("idle")
	}

	set("awaiting_permission")
	was, err := LoadSession("s")
	require.NoError(t, err)
	exited, err := MarkSessionExitedIfUnchanged("s", was.Status, was.UpdatedAt, "")
	require.NoError(t, err)
	require.True(t, exited)
	assert.Zero(t, awaitingSince(t, "s"), "who has exited waits no more")
}

// It is in the database, so a restart of the daemon keeps it.
func TestAwaitingSince_SurvivesAReopen(t *testing.T) {
	setupTestDB(t)
	row := &SessionRow{ID: "s", TmuxSession: "t", Cwd: "/", ConvID: "c", Status: "working", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	require.NoError(t, SaveSession(row))
	row.Status = "awaiting_input"
	require.NoError(t, SaveSession(row))
	since := awaitingSince(t, "s")
	require.NotZero(t, since)
	ResetForTest()
	assert.Equal(t, since, awaitingSince(t, "s"))
}
