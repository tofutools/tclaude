package db

import (
	"database/sql"
	"fmt"
)

// migrateV396toV397 adds confirm to the notices between machines, both halves: the question is
// whether a thread is done (ChatNotice.Confirm). It is the chat's alone, and dropping the columns
// loses nothing else.
func migrateV396toV397(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v396→v397 (chat confirm there): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"chat_notices", "chat_notices_there"} {
		// A partial database that is healed may lack the table.
		if there, err := txTableExists(tx, table); err != nil {
			return fmt.Errorf("migrate v396→v397 (chat confirm there): %w", err)
		} else if !there {
			continue
		}
		if err := addColumnIfMissing(tx, table, "confirm", `ALTER TABLE `+table+` ADD COLUMN confirm INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("migrate v396→v397 (chat confirm there): %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 397`); err != nil {
		return fmt.Errorf("migrate v396→v397 (chat confirm there): version: %w", err)
	}
	return tx.Commit()
}
