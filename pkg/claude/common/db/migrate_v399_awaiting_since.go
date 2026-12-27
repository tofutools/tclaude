package db

import (
	"database/sql"
	"fmt"
)

// migrateV398toV399 records since when an agent waits in its terminal: sessions.awaiting_since.
//
// A trigger keeps it, not the callers. The status is written by hooks, the daemon's reconciles, the
// Codex and Copilot observers and the exit paths, each with a statement of its own, and a hook may
// still run from an older tclaude. The trigger sees every one of them, and costs an update that
// keeps the status, or a change between two others, one comparison.
//
// A row that waits already gets no time, since when is not known: only the change into waiting sets
// it. From one kind of waiting to the other it stays. To go back, drop the trigger, then the column.
func migrateV398toV399(d *sql.DB) error {
	const about = "migrate v398→v399 (awaiting since)"
	hasColumn, err := columnExists(d, "sessions", "awaiting_since")
	if err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	var stmts []string
	// A partial database that is healed may lack the table.
	if there, err := txTableExists(tx, "sessions"); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	} else if there {
		if !hasColumn {
			stmts = append(stmts, `ALTER TABLE sessions ADD COLUMN awaiting_since INTEGER`)
		}
		stmts = append(stmts, `CREATE TRIGGER IF NOT EXISTS sessions_awaiting_since AFTER UPDATE OF status ON sessions
			WHEN (NEW.status IN ('awaiting_permission', 'awaiting_input')) <> (OLD.status IN ('awaiting_permission', 'awaiting_input')) BEGIN
				UPDATE sessions SET awaiting_since = CASE WHEN NEW.status IN ('awaiting_permission', 'awaiting_input')
					THEN CAST(unixepoch('subsec') * 1000 AS INTEGER) * 1000000 END
				WHERE id = NEW.id;
			END`)
	}
	for _, stmt := range append(stmts, `UPDATE schema_version SET version = 399`) {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	return tx.Commit()
}
