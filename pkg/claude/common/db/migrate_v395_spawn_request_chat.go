package db

import "database/sql"

// migrateV394toV395 lets a spawn request of a linked machine say where in the chat its brief is to
// stand, and keeps what became of that. A request from before has neither, and its worker gets the
// brief itself.
func migrateV394toV395(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE federation_spawn_requests ADD COLUMN chat TEXT NOT NULL DEFAULT '';
ALTER TABLE federation_spawn_requests ADD COLUMN chat_result TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 395;`); err != nil {
		return err
	}
	return tx.Commit()
}
