package db

import "database/sql"

// migrateV362toV363 adds chat_wakes: the posts that a message in a mailbox
// tells its agent of. The message has no text of its own.
func migrateV362toV363(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_wakes (
	message_id INTEGER NOT NULL REFERENCES agent_messages(id) ON DELETE CASCADE,
	post_id    TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	why        TEXT NOT NULL,
	PRIMARY KEY (message_id, post_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_wakes_post ON chat_wakes(post_id);
UPDATE schema_version SET version = 363;`); err != nil {
		return err
	}
	return tx.Commit()
}
