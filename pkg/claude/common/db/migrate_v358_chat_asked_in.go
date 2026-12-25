package db

import "database/sql"

// migrateV357toV358 adds chat_threads.asked_in: the post that asked whom the
// thread waits for, empty while it waits for nobody.
func migrateV357toV358(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_threads ADD COLUMN asked_in TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 358;`); err != nil {
		return err
	}
	return tx.Commit()
}
