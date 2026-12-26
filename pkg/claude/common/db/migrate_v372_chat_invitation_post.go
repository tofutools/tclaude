package db

import "database/sql"

// migrateV371toV372 adds post_id to chat_invitations: the post that named the agent, which
// it is told of when it joins.
func migrateV371toV372(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_invitations ADD COLUMN post_id TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 372;`); err != nil {
		return err
	}
	return tx.Commit()
}
