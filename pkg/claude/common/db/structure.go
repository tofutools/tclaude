package db

import (
	"cmp"
	"database/sql"
	_ "embed"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// freshSchema is the structure of a new database, held to the migrations by TestSchemaSnapshot.
//
//go:embed schema.sql
var freshSchema string

// StructureDiff is how the database differs from a new one of the same version, by name:
// "table x", "column x.y", "index i", "trigger t". What belongs to a table that is itself in
// the list is left out.
type StructureDiff struct {
	Missing, Extra []string
}

// CheckStructure compares the database with a new one. It opens it read-only, and reads names
// alone.
func CheckStructure() (StructureDiff, error) {
	d, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: DBPath(), RawQuery: "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"}).String())
	if err != nil {
		return StructureDiff{}, err
	}
	defer func() { _ = d.Close() }()
	return structureDiff(d)
}

func structureDiff(d *sql.DB) (StructureDiff, error) {
	var version int
	if err := d.QueryRow(`SELECT version FROM schema_version`).Scan(&version); err != nil {
		return StructureDiff{}, fmt.Errorf("read the version: %w", err)
	}
	if version != currentVersion {
		return StructureDiff{}, fmt.Errorf("the database is at version %d, this tclaude is at %d", version, currentVersion)
	}
	want, err := freshStructure()
	if err != nil {
		return StructureDiff{}, err
	}
	have, err := structureOf(d)
	if err != nil {
		return StructureDiff{}, err
	}
	return StructureDiff{Missing: without(want, have), Extra: without(have, want)}, nil
}

// structurePart is a table, a column, an index, a trigger or a view.
type structurePart struct{ kind, name, table string }

// without lists what of a is not in b.
func without(a, b map[structurePart]bool) []string {
	var out []string
	for p := range a {
		own := structurePart{"table", p.table, p.table}
		if !b[p] && (p == own || !a[own] || b[own]) {
			out = append(out, p.kind+" "+p.name)
		}
	}
	slices.Sort(out)
	return out
}

var freshStructure = sync.OnceValues(func() (map[structurePart]bool, error) {
	d, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	d.SetMaxOpenConns(1) // each connection has a memory of its own
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range strings.Split(freshSchema, ";\n\n") {
		// A search index makes its own tables, and the file lists those too.
		if _, err := tx.Exec(stmt); err != nil && !strings.Contains(err.Error(), "already exists") {
			return nil, fmt.Errorf("structure of a new database: %w", err)
		}
	}
	return structureOf(tx)
})

func structureOf(q interface {
	Query(string, ...any) (*sql.Rows, error)
}) (map[structurePart]bool, error) {
	rows, err := q.Query(`
		SELECT type, name, tbl_name FROM sqlite_master WHERE name NOT LIKE 'sqlite\_%' ESCAPE '\'
		UNION ALL
		SELECT 'column', m.name || '.' || c.name, m.name FROM sqlite_master m, pragma_table_xinfo(m.name) c
		WHERE m.type IN ('table', 'view') AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\'`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[structurePart]bool{}
	for rows.Next() {
		var p structurePart
		if err := rows.Scan(&p.kind, &p.name, &p.table); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, cmp.Or(rows.Err(), rows.Close())
}
