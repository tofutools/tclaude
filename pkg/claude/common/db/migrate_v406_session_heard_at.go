package db

import (
	"database/sql"
	"fmt"
)

// migrateV405toV406 records when an agent last got something to read (SessionRow.HeardAt). Until its
// next hook that is not known. To go back, drop the column.
func migrateV405toV406(d *sql.DB) error {
	const about = "migrate v405→v406 (session heard at)"
	hasColumn, err := columnExists(d, "sessions", "heard_at")
	if err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	// A partial database that is healed may lack the table.
	there, err := txTableExists(tx, "sessions")
	if err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	if there && !hasColumn {
		if _, err := tx.Exec(`ALTER TABLE sessions ADD COLUMN heard_at INTEGER`); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 406`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	return tx.Commit()
}
