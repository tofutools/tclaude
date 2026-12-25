package fleetbackup

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func dumpFiles(t *testing.T, file string) map[string]string {
	t.Helper()
	d, err := openReadOnly(file)
	require.NoError(t, err)
	defer func() { _ = d.Close() }()
	files := map[string]string{}
	require.NoError(t, dumpText(t.Context(), d, func(name string, content []byte) error {
		files[name] = string(content)
		return nil
	}))
	return files
}

func freshDatabase(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	_, err := db.Open()
	require.NoError(t, err)
	return filepath.Join(home, filepath.FromSlash(mainDatabase))
}

func TestReadableDatabaseLoadsBackTheSame(t *testing.T) {
	file := freshDatabase(t)
	d, err := db.Open()
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := d.Exec(q, args...)
		require.NoError(t, err, q)
	}
	exec("CREATE TABLE odd(id TEXT PRIMARY KEY, v, d DATETIME, b BOOLEAN)")
	for i, v := range []any{nil, int64(math.MaxInt64), int64(math.MinInt64), 1.0, 0.1, 1e300, math.Inf(-1), "a\nb\"\u2028<é>\x00", "\xff\xfe", []byte{0, 1, 255}, "{\"blob\":\"x\"}", ""} {
		exec("INSERT INTO odd VALUES(?, ?, ?, ?)", string(rune('a'+i)), v, "2026-01-02 03:04:05", 1)
	}
	exec("CREATE TABLE keyless(v)")
	exec("INSERT INTO keyless(rowid, v) VALUES(5, 'x'), (9, 'x')")
	exec("INSERT INTO agents(agent_id, current_conv_id, created_at) VALUES('agt_1', 'c1', 1)")
	exec("INSERT INTO agent_messages(from_conv, to_conv, subject, body, created_at) VALUES('c1', 'c1', 's', 'heliotrope', 1)")
	exec("INSERT INTO sessions(id, tmux_session, pid, cwd, conv_id, status, created_at, updated_at, exit_callback_token_hash) VALUES('s1', 't', 1, '/x', 'c1', 'idle', 1, 1, 'SECRET-1')")
	exec("INSERT INTO agent_conversations(conv_id, agent_id, role, linked_at) VALUES('zzz', 'agt_1', 'generation', 1), ('aaa', 'agt_1', 'generation', 1)") // The order counts.
	// One row in every table with a column that is left out.
	for name := range textSecrets {
		table, _, _ := strings.Cut(name, ".")
		if table == "sessions" {
			continue
		}
		rows, err := d.Query("SELECT name, type FROM pragma_table_info(?) WHERE \"notnull\" AND dflt_value IS NULL OR pk OR name IN (SELECT substr(value, instr(value, '.') + 1) FROM json_each(?))", table, `["`+name+`"]`)
		require.NoError(t, err)
		var columns, values []string
		for rows.Next() {
			var column, kind string
			require.NoError(t, rows.Scan(&column, &kind))
			columns = append(columns, column)
			switch {
			case table+"."+column == name:
				values = append(values, "'SECRET-3'")
			case table == "agent_federation_presence" && column == "state":
				values = append(values, "'here'")
			case kind == "INTEGER":
				values = append(values, "1")
			case kind == "BLOB":
				values = append(values, "x'00'")
			default:
				values = append(values, "'x'")
			}
		}
		require.NoError(t, rows.Close())
		conn, err := d.Conn(t.Context())
		require.NoError(t, err)
		_, err = conn.ExecContext(t.Context(), "PRAGMA foreign_keys = OFF; INSERT OR REPLACE INTO "+table+"("+strings.Join(columns, ", ")+") VALUES("+strings.Join(values, ", ")+"); PRAGMA foreign_keys = ON")
		require.NoError(t, err, table)
		require.NoError(t, conn.Close())
	}
	exec("INSERT INTO push_vapid SELECT * FROM (SELECT 1, 'SECRET-2', 1) WHERE 0")
	db.ResetForTest()

	first := dumpFiles(t, file)
	for name, content := range first {
		assert.NotContains(t, content, "SECRET", name)
	}
	assert.Contains(t, first["tables/agent_messages/00001.jsonl"], `"body":"heliotrope"`)
	assert.Equal(t, "{\"_rowid_\":5,\"v\":\"x\"}\n{\"_rowid_\":9,\"v\":\"x\"}\n", first["tables/keyless/00001.jsonl"])

	dir := t.TempDir()
	for name, content := range first {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	home := t.TempDir()
	loaded := filepath.Join(home, filepath.FromSlash(mainDatabase))
	require.NoError(t, loadText(context.Background(), dir, loaded))
	require.NoError(t, checkDatabase(t.Context(), loaded, "integrity_check"))
	assert.Equal(t, first, dumpFiles(t, loaded))

	// It is a database that tclaude opens, and its search works.
	t.Setenv("HOME", home)
	d, err = db.Open()
	require.NoError(t, err)
	var n int
	require.NoError(t, d.QueryRow("SELECT count(*) FROM agent_messages_fts WHERE agent_messages_fts MATCH 'heliotrope'").Scan(&n))
	assert.Equal(t, 1, n)
	var newest string
	require.NoError(t, d.QueryRow("SELECT conv_id FROM agent_conversations ORDER BY rowid DESC").Scan(&newest))
	assert.Equal(t, "aaa", newest)
}

// A new column with a secret's name has to be looked at.
func TestReadableDatabaseLeavesSecretsOut(t *testing.T) {
	file := freshDatabase(t)
	db.ResetForTest()
	d, err := openReadOnly(file)
	require.NoError(t, err)
	defer func() { _ = d.Close() }()
	tables, err := textTables(t.Context(), d)
	require.NoError(t, err)
	// Names that look like a secret's and are not one.
	harmless := []string{
		// Whether a channel is for its members only.
		"chat_channels.private",
		"collab_drawing_board_elements.nonce", "federation_peers.pubkey", "spawn_queue.proof_dirs",
	}
	// Columns with a whole record in them, which were read for secrets.
	records := []string{
		"agent_cron_jobs.spawn_role_refs_json", "agent_group_permissions.scope_json", "agent_groups.environment_json",
		"agent_groups.owner_scopes_json", "agent_permissions.scope_json", "agent_route_audit.result",
		"agent_sudo_grants.scope_json", "agents.initial_spawn_config", "codex_telemetry_checkpoints.data",
		"conversation_resume_profiles.profile_json", "dashboard_prefs.value", "federation_catalogs.payload",
		"federation_jobs.request", "federation_jobs.result", "federation_node_profile_assignments.snapshot",
		"federation_node_profiles.definition", "federation_repos.definition", "federation_teleport_leases.snapshot",
		"federation_teleports.snapshot", "federation_worker_defaults.snapshot", "group_templates.owner_scopes_json",
		"process_run_amendments.summary_json", "process_run_amendments.template_json", "process_run_events.payload_json",
		"process_runs.checkpoint_json", "process_runs.params_json", "process_runs.program_authorizations_json",
		"process_runs.template_snapshot_json", "process_snippets.envelope_json", "process_waiting_cards.outputs_json",
		"process_waiting_cards.passing_json", "sandbox_profiles.agent_directories_json", "sandbox_profiles.environment_json",
		"sandbox_profiles.filesystem_json", "sandbox_profiles.filesystem_spellings_json", "sandbox_profiles.includes_json",
		"sandbox_profiles.network_json", "sandbox_profiles.pre_launch_json", "sandbox_profiles.resource_limits_json",
		"sandbox_profiles.tmpfs_json", "sandbox_profiles.unix_sockets_json", "sessions.bg_shells_json", "sessions.forks_json",
		"sessions.last_statusline_json", "sessions.monitors_json", "sessions.subagents_json", "spawn_profiles.environment_json",
		"spawn_queue.request_body", "steward_carried_permissions.scope_json", "steward_carried_sudo.scope_json",
		"trigger_dwell_states.result", "trigger_pr_events.group_ids_json", "trigger_rules.actions_json",
		"usage_rule_firings.value", "wheel_cursors.bag_json",
	}
	record := regexp.MustCompile(`_json$|^(data|payload|snapshot|definition|request|result|value|request_body|initial_spawn_config)$`)
	secret := regexp.MustCompile(`(^|_)token(_hash)?$|secret|passw|private|(^|_)auth($|_)|bearer|credential|sealed|nonce|capability|proof|(peer|local|pub|priv|api)_?key`)
	for _, table := range tables {
		for _, c := range table.columns {
			name := table.name + "." + c
			if secret.MatchString(c) {
				assert.Contains(t, harmless, name, "a new column that may hold a secret: add it to textSecrets, or to the harmless ones here")
			}
			if record.MatchString(c) {
				assert.Contains(t, records, name, "a new column with a record in it: if it can hold a secret add it to textSecrets, otherwise here")
			}
		}
	}
	for name := range textSecrets {
		table, column, _ := strings.Cut(name, ".")
		var n int
		require.NoError(t, d.QueryRow("SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", table, column).Scan(&n))
		assert.Equal(t, 1, n, "textSecrets names %s, which is gone", name)
	}
}
