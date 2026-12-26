package db

import "database/sql"

// migrateV366toV367 adds an index that finds the last post of a channel before a time.
func migrateV366toV367(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE INDEX idx_chat_posts_time ON chat_posts(channel_id, created_at, seq);
UPDATE schema_version SET version = 367;`); err != nil {
		return err
	}
	return tx.Commit()
}
