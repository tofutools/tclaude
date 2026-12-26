package db

import "database/sql"

// migrateV372toV373 adds chat_posts.file_links: what human_messages.file_links is, for the
// files that a post names.
func migrateV372toV373(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_posts ADD COLUMN file_links TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 373;`); err != nil {
		return err
	}
	return tx.Commit()
}
