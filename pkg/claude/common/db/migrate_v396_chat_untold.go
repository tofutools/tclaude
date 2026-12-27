package db

import (
	"database/sql"
	"fmt"
)

// migrateV395toV396 adds waits_untold to the chat's threads: why whoever a thread waits for on
// another machine will not answer (ChatThread.Untold). It is the chat's alone, and dropping the
// column loses nothing else.
func migrateV395toV396(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v395→v396 (chat untold): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// A partial database that is healed may lack the table.
	threads, err := txTableExists(tx, "chat_threads")
	if err != nil {
		return fmt.Errorf("migrate v395→v396 (chat untold): %w", err)
	}
	if threads {
		if err := addColumnIfMissing(tx, "chat_threads", "waits_untold",
			`ALTER TABLE chat_threads ADD COLUMN waits_untold TEXT NOT NULL DEFAULT '' CHECK(waits_untold IN ('', 'refused', 'closed'))`); err != nil {
			return fmt.Errorf("migrate v395→v396 (chat untold): %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 396`); err != nil {
		return fmt.Errorf("migrate v395→v396 (chat untold): version: %w", err)
	}
	return tx.Commit()
}
