package db

import "database/sql"

// migrateV371toV372 adds posts to chat_invitations: the ids of the posts that named the agent,
// with spaces between, which it is told of when it joins.
func migrateV371toV372(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_invitations ADD COLUMN posts TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 372;`); err != nil {
		return err
	}
	return tx.Commit()
}
