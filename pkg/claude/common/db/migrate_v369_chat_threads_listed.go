package db

import "database/sql"

// migrateV368toV369 adds listed_at to chat_threads: the place of a thread in the lists of
// open and done ones (chatThreadListed), with an index to read a page of them.
func migrateV368toV369(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_threads ADD COLUMN listed_at INTEGER NOT NULL DEFAULT 0;
UPDATE chat_threads SET listed_at = CASE
	WHEN replies = 0 AND NOT EXISTS (SELECT 1 FROM chat_posts r WHERE r.id = chat_threads.root_id AND r.deleted_at IS NULL) THEN 0
	WHEN state = 'done' THEN updated_at
	ELSE COALESCE((SELECT l.created_at FROM chat_posts l WHERE l.channel_id = chat_threads.channel_id AND l.seq = chat_threads.last_seq),
		(SELECT r.created_at FROM chat_posts r WHERE r.id = chat_threads.root_id), 0)
	END;
CREATE INDEX idx_chat_threads_listed ON chat_threads(channel_id, state, listed_at, root_id);
UPDATE schema_version SET version = 369;`); err != nil {
		return err
	}
	return tx.Commit()
}
