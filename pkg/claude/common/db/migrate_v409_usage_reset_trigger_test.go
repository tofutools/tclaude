package db

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Rules, events, firings and workers that are there stay as they are, and so do their ids.
func TestMigrateV408toV409_KeepsTriggers(t *testing.T) {
	d := fixtureDBAt(t, 408)
	mustExec(t, d, `INSERT INTO agent_groups(id, name, created_at) VALUES (7, 'crew', 1)`)
	mustExec(t, d, `INSERT INTO trigger_rules(id, name, enabled, owner_agent, operator_authored, scope_kind, group_id, source,
			author_is_agent, draft_filter, debounce_seconds, cooldown_seconds, for_seconds, actions_json, created_at, updated_at, made_by_peer, made_by_act, disabled_reason)
		VALUES (3, 'merged', 1, '', 1, 'group', 7, 'pr.merged', 1, 'only', 4, 5, 0, '[{"type":"message"}]', 10, 11, '', '', ''),
			(5, 'idle', 0, 'agt_a', 0, 'global', NULL, 'agent.idle', NULL, 'include', 0, 0, 60, '[]', 12, 13, 'peer', 'made', 'why'),
			(9, 'gone', 1, '', 1, 'global', NULL, 'ci.failed', NULL, 'include', 0, 0, 0, '[]', 14, 15, '', '', '')`)
	mustExec(t, d, `INSERT INTO trigger_pr_events(id, origin_rule_id, source, event_ref, pr_url, agent_id, fact_result, occurred_at, updated_at, status, processed_at)
		VALUES (21, NULL, 'pr.merged', 'a', 'https://example.com/pull/1', '', '', 20, 21, 'processed', 22), (22, 5, 'agent.idle', 'b', '', 'agt_b', 'true', 23, 24, 'pending', NULL)`)
	mustExec(t, d, `INSERT INTO trigger_firings(id, rule_id, rule_revision, event_id, event_ref, outcome, started_at, finished_at) VALUES (31, 3, 1, 21, 'a', 'ok', 30, 31)`)
	mustExec(t, d, `INSERT INTO trigger_action_outcomes(firing_id, action_index, action_type, outcome, created_at) VALUES (31, 0, 'message', 'queued', 32)`)
	mustExec(t, d, `INSERT INTO trigger_dwell_states(rule_id, agent_id, rule_revision, episode, result, updated_at) VALUES (5, 'agt_b', 1, 2, 'true', 33)`)
	mustExec(t, d, `INSERT INTO trigger_workers(rule_id, firing_id, action_index, agent_id, state, created_at) VALUES (3, 31, 0, 'agt_w', 'live', 34)`)
	mustExec(t, d, `DELETE FROM trigger_rules WHERE id = 9`)
	tables := []string{"trigger_rules", "trigger_pr_events", "trigger_firings", "trigger_action_outcomes", "trigger_dwell_states", "trigger_workers"}
	columns, before := map[string]string{}, map[string][]string{}
	for _, table := range tables {
		columns[table] = rowText(t, d, table)
		before[table] = tableText(t, d, table, columns[table])
		require.NotEmpty(t, before[table], table)
	}

	// As migrate runs it, with the foreign keys on as in a real database.
	var enforced int
	require.NoError(t, d.QueryRow(`PRAGMA foreign_keys`).Scan(&enforced))
	require.Equal(t, 1, enforced)
	require.NoError(t, runAtomically(d, 408, migrateV408toV409))
	require.NoError(t, runAtomically(d, 409, migrateV408toV409), "again")
	require.NoError(t, d.QueryRow(`PRAGMA foreign_keys`).Scan(&enforced))
	assert.Equal(t, 1, enforced, "on again")
	require.NoError(t, d.QueryRow(`PRAGMA legacy_alter_table`).Scan(&enforced))
	assert.Zero(t, enforced)
	for _, table := range tables {
		assert.Equal(t, before[table], tableText(t, d, table, columns[table]), table)
	}
	var indexes int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND sql IS NOT NULL AND tbl_name IN ('trigger_rules','trigger_pr_events')`).Scan(&indexes))
	assert.Equal(t, 4, indexes)

	// The new source is taken, a deleted rule's id is not given again, and a deleted rule still takes its own along.
	res, err := d.Exec(`INSERT INTO trigger_rules(name, scope_kind, source, actions_json, created_at, updated_at) VALUES ('reset', 'global', 'usage.reset', '[]', 1, 1)`)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	assert.EqualValues(t, 10, id)
	mustExec(t, d, `DELETE FROM trigger_rules WHERE id = 5`)
	assert.Empty(t, tableText(t, d, "trigger_dwell_states", columns["trigger_dwell_states"]))
	mustExec(t, d, `DELETE FROM agent_groups WHERE id = 7`)
	var rule sql.NullInt64
	require.NoError(t, d.QueryRow(`SELECT rule_id FROM trigger_firings WHERE id = 31`).Scan(&rule))
	assert.False(t, rule.Valid, "the firing stays, without its rule")
}

// Set together with something else, the foreign keys would silently stay on.
func TestRunAtomically_ForeignKeysNeedAStatementOfTheirOwn(t *testing.T) {
	d := fixtureDBAt(t, 408)
	err := runAtomically(d, 408, func(d *sql.DB) error {
		_, err := d.Exec(`PRAGMA foreign_keys = OFF; PRAGMA legacy_alter_table = ON`)
		return err
	})
	assert.ErrorContains(t, err, "one of its own")
}

// rowText is an expression with every column of table as it is now.
func rowText(t *testing.T, d *sql.DB, table string) string {
	t.Helper()
	names, err := queryRows(d, func(r rowScanner) (s string, err error) { return s, r.Scan(&s) }, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	require.NoError(t, err)
	out := `''`
	for _, name := range names {
		out += fmt.Sprintf(` || '%s=' || quote(%s) || ' '`, name, name)
	}
	return out
}

func tableText(t *testing.T, d *sql.DB, table, columns string) []string {
	t.Helper()
	rows, err := queryRows(d, func(r rowScanner) (s string, err error) { return s, r.Scan(&s) }, `SELECT `+columns+` FROM `+table+` ORDER BY rowid`)
	require.NoError(t, err)
	return rows
}
