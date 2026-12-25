package db

import "database/sql"

// migrateV357toV358 adds two columns to chat_posts. asks is the participant
// that a post asked, empty for none. sent is a hash of what its author sent
// under client_key, to tell a retry from another post with the same key.
func migrateV357toV358(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_posts ADD COLUMN asks TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_posts ADD COLUMN sent TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 358;`); err != nil {
		return err
	}
	return tx.Commit()
}
