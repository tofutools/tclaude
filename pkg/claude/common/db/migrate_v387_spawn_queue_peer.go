package db

import (
	"database/sql"
	"fmt"
)

// migrateV386toV387 keeps with a queued spawn the linked machine whose operator asked for it. A
// row from before names none: who had asked for those can no longer be told.
func migrateV386toV387(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v386→v387 (spawn queue peer): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var haveTable int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'spawn_queue'`).Scan(&haveTable); err != nil {
		return fmt.Errorf("migrate v386→v387 (spawn queue peer): probe table: %w", err)
	}
	if haveTable != 0 {
		if err := addColumnIfMissing(tx, "spawn_queue", "requester_peer",
			`ALTER TABLE spawn_queue ADD COLUMN requester_peer TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("migrate v386→v387 (spawn queue peer): %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 387`); err != nil {
		return fmt.Errorf("migrate v386→v387 (spawn queue peer): version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v386→v387 (spawn queue peer): commit: %w", err)
	}
	return nil
}
