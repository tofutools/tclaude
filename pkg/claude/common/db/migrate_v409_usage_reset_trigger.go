package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// migrateV408toV409 lets a trigger rule fire when a usage limit has reset (TriggerSourceUsageReset).
//
// trigger_rules and trigger_pr_events listed the allowed sources in a CHECK, which SQLite cannot
// change in place, so both are rebuilt from their own DDL with every row, id and index kept. The
// list is not written anew: Validate refuses an unknown source, and the next source then needs no
// rebuild. Other tables refer to both by name, so the foreign keys are off meanwhile, and what the
// trigger tables refer to is compared before the commit.
//
// usage_resets_passed holds the last handled reset of each limit, so that one fires once, also
// across a restart. The index is for finding the resets that have passed.
func migrateV408toV409(d *sql.DB) error {
	const about = "migrate v408→v409 (usage reset trigger)"
	ctx := context.Background()
	conn, err := d.Conn(ctx)
	if err != nil {
		return fmt.Errorf("%s: connection: %w", about, err)
	}
	defer func() { _ = conn.Close() }()
	// Connection-scoped, only changeable outside a transaction, and a statement of its own
	// (atomicConn). Looked at afterwards: with them on, dropping a table empties those that refer to it.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("%s: disable foreign keys: %w", about, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`) }()
	var enforced int
	if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&enforced); err != nil {
		return fmt.Errorf("%s: read foreign keys: %w", about, err)
	} else if enforced != 0 {
		return fmt.Errorf("%s: foreign keys are still on", about)
	}
	// The legacy rename leaves the rest of the schema alone: the other one fails on any broken SQL
	// trigger in it.
	if _, err := conn.ExecContext(ctx, `PRAGMA legacy_alter_table = ON`); err != nil {
		return fmt.Errorf("%s: legacy rename: %w", about, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `PRAGMA legacy_alter_table = OFF`) }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	dangling, err := danglingTriggerRows(tx)
	if err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	columns := map[string][][2]string{
		"trigger_rules": {
			{"usage_window", `usage_window TEXT NOT NULL DEFAULT ''`},
			{"usage_min_percent", `usage_min_percent INTEGER NOT NULL DEFAULT 0 CHECK (usage_min_percent BETWEEN 0 AND 100)`},
		},
		"trigger_pr_events": {
			{"usage_window", `usage_window TEXT NOT NULL DEFAULT ''`},
			{"usage_percent", `usage_percent REAL NOT NULL DEFAULT 0`},
			{"usage_resets_at", `usage_resets_at INTEGER`},
		},
	}
	for _, table := range []string{"trigger_rules", "trigger_pr_events"} {
		// A partial database that is healed may lack the table.
		if there, err := txTableExists(tx, table); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		} else if !there {
			continue
		}
		if err := dropTriggerSourceCheck(ctx, tx, table); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
		for _, column := range columns[table] {
			if err := addColumnIfMissing(tx, table, column[0], `ALTER TABLE `+table+` ADD COLUMN `+column[1]); err != nil {
				return fmt.Errorf("%s: %w", about, err)
			}
		}
	}
	stmts := []string{`CREATE TABLE IF NOT EXISTS usage_resets_passed (
		usage_window TEXT PRIMARY KEY,
		resets_at    INTEGER NOT NULL,
		handled_at   INTEGER NOT NULL
	) STRICT`}
	if there, err := txTableExists(tx, "subscription_usage_windows"); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	} else if there {
		stmts = append(stmts, `CREATE INDEX IF NOT EXISTS idx_subscription_usage_windows_resets_at ON subscription_usage_windows(resets_at)`)
	}
	for _, stmt := range append(stmts, `UPDATE schema_version SET version = 409`) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	if after, err := danglingTriggerRows(tx); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	} else if after > dangling {
		return fmt.Errorf("%s: %d rows would refer to something that is gone, %d did before", about, after, dangling)
	}
	return tx.Commit()
}

// danglingTriggerRows counts the rows of the trigger tables that refer to a row that is not there.
func danglingTriggerRows(tx *sql.Tx) (int, error) {
	total := 0
	for _, table := range []string{"trigger_rules", "trigger_pr_events", "trigger_firings", "trigger_action_outcomes", "trigger_workers", "trigger_dwell_states"} {
		if there, err := txTableExists(tx, table); err != nil {
			return 0, err
		} else if !there {
			continue
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check(?)`, table).Scan(&n); err != nil {
			return 0, fmt.Errorf("foreign key check of %s: %w", table, err)
		}
		total += n
	}
	return total, nil
}

var triggerSourceCheck = regexp.MustCompile(`source TEXT NOT NULL CHECK \(source IN \([^()]*\)\)`)

// dropTriggerSourceCheck rebuilds table without the list of sources; one that has none stays.
func dropTriggerSourceCheck(ctx context.Context, tx *sql.Tx, table string) error {
	var ddl string
	if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	if !triggerSourceCheck.MatchString(ddl) {
		return nil
	}
	open := strings.Index(ddl, "(")
	next := table + "_v409"
	ddl = `CREATE TABLE ` + next + ` ` + triggerSourceCheck.ReplaceAllString(ddl[open:], `source TEXT NOT NULL CHECK (source <> '')`)

	rows, err := tx.QueryContext(ctx, `SELECT sql FROM sqlite_master WHERE type IN ('index','trigger') AND tbl_name=? AND sql IS NOT NULL ORDER BY rowid`, table)
	if err != nil {
		return fmt.Errorf("read %s's indexes: %w", table, err)
	}
	var objects []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			_ = rows.Close()
			return err
		}
		objects = append(objects, s)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	stmts := []string{
		ddl,
		`INSERT INTO ` + next + ` SELECT * FROM ` + table,
		// The highest id given so far, so that a deleted rule's id is never given again.
		`DELETE FROM sqlite_sequence WHERE name='` + next + `'`,
		`INSERT INTO sqlite_sequence(name, seq) SELECT '` + next + `', seq FROM sqlite_sequence WHERE name='` + table + `'`,
		`DROP TABLE ` + table,
		`ALTER TABLE ` + next + ` RENAME TO ` + table,
	}
	for _, stmt := range append(stmts, objects...) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("rebuild %s: %w", table, err)
		}
	}
	return nil
}
