package db

import "database/sql"

// migrateV376toV377 adds to a thread that somebody proposes it as done: who, to whom, with
// which post, and when.
func migrateV376toV377(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_threads ADD COLUMN proposed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_threads ADD COLUMN proposed_to TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_threads ADD COLUMN proposed_post TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_threads ADD COLUMN proposed_at INTEGER;
CREATE INDEX idx_chat_threads_proposed ON chat_threads(proposed_to, channel_id) WHERE proposed_to <> '';
UPDATE schema_version SET version = 377;`); err != nil {
		return err
	}
	return tx.Commit()
}
