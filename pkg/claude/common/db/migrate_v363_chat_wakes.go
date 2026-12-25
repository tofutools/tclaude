package db

import "database/sql"

// migrateV362toV363 adds chat_wakes: the posts that a message in a mailbox
// tells its agent of. The message has no text of its own, and is marked with
// chat_wake, which the indexes behind the dashboard's counts have too.
func migrateV362toV363(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// A database that a test made of parts may have none.
	if messages, err := txTableExists(tx, "agent_messages"); err != nil {
		return err
	} else if messages {
		if _, err := tx.Exec(`ALTER TABLE agent_messages ADD COLUMN chat_wake INTEGER NOT NULL DEFAULT 0;
DROP INDEX IF EXISTS idx_agent_messages_to_conv_read;
CREATE INDEX idx_agent_messages_to_conv_read ON agent_messages(to_conv, created_at, read_at, chat_wake);
DROP INDEX IF EXISTS idx_agent_messages_parties;
CREATE INDEX idx_agent_messages_parties ON agent_messages(from_conv, to_conv, group_id, created_at, chat_wake);`); err != nil {
			return err
		}
	}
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
