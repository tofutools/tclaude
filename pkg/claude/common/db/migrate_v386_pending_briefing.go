package db

import (
	"database/sql"
	"fmt"
)

// migrateV385toV386 keeps on a pending spawn the startup briefing as it was at the launch, and
// whether the agent's first prompt had it. A row from before has neither (NULL): there
// enrollment works both out again.
func migrateV385toV386(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v385→v386 (pending briefing): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var haveTable int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'pending_spawns'`).Scan(&haveTable); err != nil {
		return fmt.Errorf("migrate v385→v386 (pending briefing): probe table: %w", err)
	}
	if haveTable != 0 {
		for _, column := range [][2]string{
			{"briefing", `ALTER TABLE pending_spawns ADD COLUMN briefing TEXT`},
			{"briefing_in_prompt", `ALTER TABLE pending_spawns ADD COLUMN briefing_in_prompt INTEGER NOT NULL DEFAULT 0`},
		} {
			if err := addColumnIfMissing(tx, "pending_spawns", column[0], column[1]); err != nil {
				return fmt.Errorf("migrate v385→v386 (pending briefing): %w", err)
			}
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 386`); err != nil {
		return fmt.Errorf("migrate v385→v386 (pending briefing): version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v385→v386 (pending briefing): commit: %w", err)
	}
	return nil
}
