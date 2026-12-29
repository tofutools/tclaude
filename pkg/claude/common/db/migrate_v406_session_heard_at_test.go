package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV405toV406_SessionHeardAt(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	require.NoError(t, SaveSession(&SessionRow{ID: "s", ConvID: "c"}))
	// The way back.
	_, err = d.Exec(`ALTER TABLE sessions DROP COLUMN heard_at; ALTER TABLE sessions DROP COLUMN turn_at; UPDATE schema_version SET version = 405`)
	require.NoError(t, err)
	require.NoError(t, migrateV405toV406(d))
	require.NoError(t, migrateV405toV406(d), "again")
	row, err := LoadSession("s")
	require.NoError(t, err)
	assert.Zero(t, row.HeardAt)
	assert.Zero(t, row.TurnAt)
}

func TestSaveSession_HeardAtOnlyGoesForward(t *testing.T) {
	setupTestDB(t)
	at := time.Unix(1_800_000_000, 0)
	for _, step := range []struct{ save, want time.Time }{
		{time.Time{}, time.Time{}}, {at, at}, {at.Add(-time.Second), at}, {time.Time{}, at}, {at.Add(time.Second), at.Add(time.Second)},
	} {
		require.NoError(t, SaveSession(&SessionRow{ID: "s", ConvID: "c", HeardAt: step.save, TurnAt: step.save}))
		row, err := LoadSession("s")
		require.NoError(t, err)
		assert.True(t, step.want.Equal(row.HeardAt), "saved %v, got %v, want %v", step.save, row.HeardAt, step.want)
		assert.True(t, row.HeardAt.Equal(row.TurnAt), "saved %v, got %v", step.save, row.TurnAt)
	}
}
