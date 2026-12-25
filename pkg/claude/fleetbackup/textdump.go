package fleetbackup

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The readable form of the database: schema.sql, and a folder for each table
// with one JSON object a line, sorted by the table's key. Loading it and
// dumping it again gives the same bytes.

// textLeftOut are tables that a readable copy does without: caches and what
// can be worked out again, tables that exist to hold secrets, and transfers
// between nodes that were under way: they carry proofs, and nothing without
// this node's federation identity, which the copy does not have, can finish
// them. The tables of machineTables are left out as well.
var textLeftOut = []string{
	"agentd_idempotency", "codex_usage_cache", "conv_embeddings", "copilot_model_catalog", "usage_cache",
	"dashboard_session_grace", "external_steward_credentials", "federation_enroll_tokens",
	"model_proxy_launches", "model_proxy_leases", "model_proxy_worker_leases",
	"push_outbox", "push_subscriptions", "push_vapid",
	"federation_agent_moves", "federation_enrollments", "federation_mail_custody", "federation_outbox",
	"federation_proposal_events",
}

// textSecrets are columns with secrets in tables that are otherwise kept, with
// what a loaded copy has there if the column takes no NULL and has no default.
var textSecrets = map[string]any{
	"agent_federation_presence.arrival_rollback_json":   "",
	"agent_federation_presence.continuation_nonce_hash": "",
	"agent_federation_presence.transfer_json":           "{}",
	"agent_recovery.lease_token":                        "",
	"federation_agent_mail_fences.token":                "",
	"federation_spawn_requests.credentials":             "",
	"sessions.exit_callback_token_hash":                 "",
}

// A table's file ends at a row whose key says so once it is this large, so
// that a row added in the middle does not move every later file's contents.
const (
	textFileMin = 1 << 20
	textFileMax = 8 << 20
)

// rowidField is the row number, for each table where it is not a column of its
// own: tclaude reads some of those in the order the rows were made.
const rowidField = "_rowid_"

type textTable struct {
	name    string
	columns []string
	key     []string // empty: the row number
	number  bool     // written with its row numbers
	blank   []string // secret columns that need a value
}

// dumpText writes the readable form of a database that nobody writes to.
// write is called for each file, with its name inside the form.
func dumpText(ctx context.Context, d *sql.DB, write func(name string, content []byte) error) error {
	schema, err := textSchema(ctx, d)
	if err != nil {
		return err
	}
	if err := write("schema.sql", []byte(schema)); err != nil {
		return err
	}
	tables, err := textTables(ctx, d)
	if err != nil {
		return err
	}
	for _, t := range tables {
		if err := dumpTable(ctx, d, t, write); err != nil {
			return fmt.Errorf("write out table %s: %w", t.name, err)
		}
	}
	return nil
}

// textSchema lists every definition, in the order that a load needs.
func textSchema(ctx context.Context, d *sql.DB) (string, error) {
	var version int64
	if err := d.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return "", err
	}
	rows, err := d.QueryContext(ctx, `
		SELECT sql FROM sqlite_schema WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite!_%' ESCAPE '!'
			AND name NOT IN (SELECT name FROM pragma_table_list WHERE type = 'shadow')
		ORDER BY CASE type WHEN 'table' THEN sql LIKE 'CREATE VIRTUAL%' WHEN 'index' THEN 2 WHEN 'view' THEN 3 ELSE 4 END, name`)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	fmt.Fprintf(&b, "PRAGMA user_version = %d;\n", version)
	for rows.Next() {
		var def string
		if err := rows.Scan(&def); err != nil {
			return "", err
		}
		b.WriteString(def + "\n" + schemaEnd + "\n")
	}
	return b.String(), rows.Err()
}

// schemaEnd is a line after each definition: a trigger has semicolons in it.
const schemaEnd = ";-- end"

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func textTables(ctx context.Context, d querier) ([]textTable, error) {
	rows, err := d.QueryContext(ctx, `
		SELECT m.name, c.name, c."notnull" AND c.dflt_value IS NULL, c.pk, upper(c.type) = 'INTEGER', m.wr FROM pragma_table_list m JOIN pragma_table_info(m.name) c
		WHERE m.schema = 'main' AND m.type = 'table' AND (m.name NOT LIKE 'sqlite!_%' ESCAPE '!' OR m.name = 'sqlite_sequence')
		ORDER BY m.name, c.cid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var tables []textTable
	keys := map[string]map[int]string{}
	integer := map[string]bool{}
	for rows.Next() {
		var table, column string
		var needed, isInteger, noNumbers bool
		var pk int
		if err := rows.Scan(&table, &column, &needed, &pk, &isInteger, &noNumbers); err != nil {
			return nil, err
		}
		if slices.Contains(textLeftOut, table) || slices.Contains(machineTables, table) {
			continue
		}
		if len(tables) == 0 || tables[len(tables)-1].name != table {
			tables = append(tables, textTable{name: table, number: !noNumbers})
			keys[table] = map[int]string{}
		}
		t := &tables[len(tables)-1]
		if _, secret := textSecrets[table+"."+column]; secret {
			if needed {
				t.blank = append(t.blank, column)
			}
			continue
		}
		t.columns = append(t.columns, column)
		if pk > 0 {
			keys[table][pk] = column
			integer[table] = isInteger
		}
	}
	for i := range tables {
		k := keys[tables[i].name]
		for n := 1; n <= len(k); n++ {
			tables[i].key = append(tables[i].key, k[n])
		}
		if len(k) == 1 && integer[tables[i].name] {
			tables[i].number = false // The key is the row number.
		}
	}
	return tables, rows.Err()
}

func dumpTable(ctx context.Context, d *sql.DB, t textTable, write func(string, []byte) error) error {
	// The plus sign takes the column's declared type away, which the driver
	// would otherwise convert some values by.
	var fields, order []string
	names := t.columns
	if t.number {
		names = append([]string{rowidField}, names...)
		fields = append(fields, "rowid")
	}
	for _, c := range t.columns {
		fields = append(fields, "+"+quoteName(c))
	}
	for _, c := range t.key {
		order = append(order, quoteName(c))
	}
	if len(order) == 0 {
		order = []string{"rowid"}
	}
	rows, err := d.QueryContext(ctx, fmt.Sprintf("SELECT %s FROM %s ORDER BY %s", strings.Join(fields, ", "), quoteName(t.name), strings.Join(order, ", ")))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	values := make([]any, len(names))
	into := make([]any, len(names))
	for i := range values {
		into[i] = &values[i]
	}
	var file bytes.Buffer
	number := 0
	flush := func() error {
		number++
		err := write(fmt.Sprintf("tables/%s/%05d.jsonl", t.name, number), file.Bytes())
		file.Reset()
		return err
	}
	for rows.Next() {
		if err := rows.Scan(into...); err != nil {
			return err
		}
		key := fnv.New32a()
		file.WriteByte('{')
		for i, name := range names {
			if i > 0 {
				file.WriteByte(',')
			}
			text, err := textValue(values[i])
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if len(t.key) == 0 && i == 0 || slices.Contains(t.key, name) {
				_, _ = io.WriteString(key, text)
			}
			file.WriteString(quoteJSON(name) + ":" + text)
		}
		file.WriteString("}\n")
		if file.Len() >= textFileMax || file.Len() >= textFileMin && key.Sum32()%64 == 0 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if file.Len() > 0 {
		return flush()
	}
	return nil
}

// textValue writes one SQLite value so that its kind can be read back: a real
// number always has a point or an exponent, and what is not text is an object.
func textValue(v any) (string, error) {
	switch v := v.(type) {
	case nil:
		return "null", nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case float64:
		if math.IsInf(v, 0) {
			return fmt.Sprintf(`{"real":"%v"}`, v), nil
		}
		s := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return s, nil
	case string:
		if !utf8.ValidString(v) {
			return `{"text":"` + base64.StdEncoding.EncodeToString([]byte(v)) + `"}`, nil
		}
		return quoteJSON(v), nil
	case []byte:
		return `{"blob":"` + base64.StdEncoding.EncodeToString(v) + `"}`, nil
	default:
		return "", fmt.Errorf("unexpected value of type %T", v)
	}
}

func sqlValue(v any) (any, error) {
	switch v := v.(type) {
	case nil, string:
		return v, nil
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return v.Float64()
		}
		return v.Int64()
	case map[string]any:
		for kind, raw := range v {
			s, _ := raw.(string)
			if kind == "real" && len(v) == 1 {
				return strconv.ParseFloat(s, 64)
			}
			data, err := base64.StdEncoding.DecodeString(s)
			if err != nil || len(v) != 1 {
				break
			}
			switch kind {
			case "blob":
				return data, nil
			case "text":
				return string(data), nil
			}
		}
	}
	return nil, fmt.Errorf("unexpected value %v", v)
}

// loadText builds a new database at file from the readable form in dir.
func loadText(ctx context.Context, dir, file string) (err error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_ = f.Close()
	d, err := openReadWrite(file)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	raw, err := os.ReadFile(filepath.Join(dir, "schema.sql"))
	if err != nil {
		return err
	}
	pragma, schema, _ := strings.Cut(string(raw), "\n")
	var later []string
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, pragma); err != nil {
		return fmt.Errorf("schema.sql: %w", err)
	}
	for def := range strings.SplitSeq(schema, "\n"+schemaEnd+"\n") {
		if strings.TrimSpace(def) == "" {
			continue
		}
		// Indexes are quicker to build at the end, and triggers must not
		// answer to rows being put back.
		if !strings.HasPrefix(def, "CREATE TABLE") {
			later = append(later, def)
			continue
		}
		if _, err := tx.ExecContext(ctx, def); err != nil {
			return fmt.Errorf("schema.sql: %w", err)
		}
	}
	tables, err := textTables(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range tables {
		files, err := filepath.Glob(filepath.Join(escapeGlob(filepath.Join(dir, "tables", t.name)), "*.jsonl"))
		if err != nil {
			return err
		}
		slices.Sort(files)
		for _, f := range files {
			if err := loadTable(ctx, tx, t, f); err != nil {
				return fmt.Errorf("%s/%s: %w", t.name, filepath.Base(f), err)
			}
		}
	}
	for _, def := range later {
		if _, err := tx.ExecContext(ctx, def); err != nil {
			return fmt.Errorf("schema.sql: %w", err)
		}
		if name, ok := strings.CutPrefix(def, "CREATE VIRTUAL TABLE "); ok && strings.Contains(def, "fts5") {
			name = strings.Trim(strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '(' || r == '\n' })[0], `"`)
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("INSERT INTO %[1]s(%[1]s) VALUES('rebuild')", quoteName(name))); err != nil {
				return fmt.Errorf("build the search index %s: %w", name, err)
			}
		}
	}
	return tx.Commit()
}

func loadTable(ctx context.Context, tx *sql.Tx, t textTable, file string) error {
	names := slices.Concat(t.columns, t.blank)
	if t.number {
		names = append([]string{rowidField}, names...)
	}
	quoted, marks := make([]string, len(names)), make([]string, len(names))
	for i, n := range names {
		quoted[i], marks[i] = quoteName(n), "?"
		if n == rowidField {
			quoted[i] = "rowid"
		}
	}
	if t.name == "sqlite_sequence" {
		// Creating the tables may have started it.
		if _, err := tx.ExecContext(ctx, "DELETE FROM sqlite_sequence"); err != nil {
			return err
		}
	}
	insert, err := tx.PrepareContext(ctx, fmt.Sprintf("INSERT INTO %s(%s) VALUES(%s)", quoteName(t.name), strings.Join(quoted, ", "), strings.Join(marks, ", ")))
	if err != nil {
		return err
	}
	defer func() { _ = insert.Close() }()
	return eachLine(file, func(line []byte) error {
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		var row map[string]any
		if err := dec.Decode(&row); err != nil {
			return err
		}
		values := make([]any, len(names))
		for i, n := range names {
			v, ok := row[n]
			if !ok {
				values[i] = textSecrets[t.name+"."+n]
				continue
			}
			if values[i], err = sqlValue(v); err != nil {
				return fmt.Errorf("%s: %w", n, err)
			}
		}
		_, err := insert.ExecContext(ctx, values...)
		return err
	})
}
