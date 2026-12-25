package db

import "database/sql"

// migrateV358toV359 adds chat_mentions.name: what somebody was called when the
// post named them, so that the name is still found in its text later.
func migrateV358toV359(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_mentions ADD COLUMN name TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 359;`); err != nil {
		return err
	}
	return tx.Commit()
}
