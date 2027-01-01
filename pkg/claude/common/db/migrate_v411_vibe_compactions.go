package db

import (
	"database/sql"
	"fmt"
)

// migrateV410toV411 adds how often a Vibe conversation was compacted when
// tclaude last looked (NoteVibeCompactions). To go back, drop the table.
func migrateV410toV411(d *sql.DB) error {
	const about = "migrate v410→v411 (Vibe's compactions)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS vibe_compactions (
		conv_id TEXT PRIMARY KEY,
		seen    INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 411`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	return tx.Commit()
}
