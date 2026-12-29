package db

import (
	"database/sql"
	"fmt"
)

// migrateV405toV406 records when an agent last got something to read, and when its turn began
// (SessionRow.HeardAt, TurnAt). Until its next hook that is not known. To go back, drop the columns.
func migrateV405toV406(d *sql.DB) error {
	const about = "migrate v405→v406 (session heard at)"
	var missing []string
	for _, column := range []string{"heard_at", "turn_at"} {
		has, err := columnExists(d, "sessions", column)
		if err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
		if !has {
			missing = append(missing, column)
		}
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
	if !there {
		missing = nil
	}
	for _, column := range missing {
		if _, err := tx.Exec(`ALTER TABLE sessions ADD COLUMN ` + column + ` INTEGER`); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 406`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	return tx.Commit()
}
