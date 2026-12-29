package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV406toV407_FreshSchema(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "Open")

	var ver int
	require.NoError(t, d.QueryRow(`SELECT version FROM schema_version`).Scan(&ver))
	require.Equal(t, currentVersion, ver, "fresh DB migrates to currentVersion")
	for _, col := range []string{"input_tokens", "output_tokens", "calls", "cache_read_tokens", "cache_write_tokens"} {
		var have int
		require.NoError(t, d.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info('session_cost_daily') WHERE name = ?`, col).Scan(&have))
		assert.Equal(t, 1, have, "fresh schema has session_cost_daily.%s", col)
	}
}

func TestMigrateV406toV407_AddsColumnsAndUpdatesTrigger(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "Open")

	mustExec(t, d, `DROP TRIGGER cost_opening_stale_update`)
	for _, col := range []string{"input_tokens", "output_tokens", "calls", "cache_read_tokens", "cache_write_tokens"} {
		mustExec(t, d, `ALTER TABLE session_cost_daily DROP COLUMN `+col)
	}
	mustExec(t, d, `UPDATE cost_opening_meta SET day = '2026-06-10', stale = 0`)
	mustExec(t, d, `INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, harness)
		VALUES ('pi-old', '2026-06-01', 'conv-pi', 0.01, 'pi')`)
	mustExec(t, d, `UPDATE schema_version SET version = 406`)

	require.NoError(t, migrate(d), "v406→v407 follows the existing session-heard-at migration")

	var inTok, outTok, calls, cacheRead, cacheWrite int64
	require.NoError(t, d.QueryRow(
		`SELECT input_tokens, output_tokens, calls, cache_read_tokens, cache_write_tokens FROM session_cost_daily WHERE session_id = 'pi-old'`,
	).Scan(&inTok, &outTok, &calls, &cacheRead, &cacheWrite))
	assert.Zero(t, inTok)
	assert.Zero(t, outTok)
	assert.Zero(t, calls)
	assert.Zero(t, cacheRead)
	assert.Zero(t, cacheWrite)
	assert.True(t, costOpeningStale(t, d), "migration marks existing cost_opening_meta stale")

	for _, col := range []string{"input_tokens", "cache_read_tokens", "cache_write_tokens"} {
		mustExec(t, d, `UPDATE cost_opening_meta SET stale = 0`)
		mustExec(t, d, `UPDATE session_cost_daily SET `+col+` = 50000 WHERE session_id = 'pi-old'`)
		assert.True(t, costOpeningStale(t, d), "updated trigger tracks older %s changes", col)
	}

	var ver int
	require.NoError(t, d.QueryRow(`SELECT version FROM schema_version`).Scan(&ver))
	assert.Equal(t, currentVersion, ver)

	require.NoError(t, migrateV406toV407(d), "v406→v407 re-run is idempotent")
}
