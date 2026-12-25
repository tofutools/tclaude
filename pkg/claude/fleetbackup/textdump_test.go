package fleetbackup

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
		"collab_drawing_board_elements.nonce", "federation_enrollments.peer_key", "federation_peers.pubkey",
	}
	secret := regexp.MustCompile(`(^|_)token(_hash)?$|secret|passw|private|(^|_)auth($|_)|bearer|credential|sealed|nonce|(peer|local|pub|priv|api)_?key`)
	kept := map[string]bool{}
	for _, t2 := range tables {
		for _, c := range slices.Concat(t2.columns, t2.blank) {
			name := t2.name + "." + c
			kept[name] = true
			if secret.MatchString(c) && !slices.Contains(harmless, name) {
				assert.Contains(t, textSecrets, name, "a new column that may hold a secret: add it to textSecrets, or to the harmless ones here")
			}
		}
	}
	for _, name := range textSecrets {
		assert.True(t, kept[name], "textSecrets names %s, which is gone", name)
	}
}
