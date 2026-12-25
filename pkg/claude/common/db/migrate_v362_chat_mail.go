package db

import "database/sql"

// migrateV361toV362 joins the mail between agents with the chat's direct
// messages: a message knows its post, and a post has the message's subject and
// what else is to be known of it (ChatMail). Older messages have no post.
func migrateV361toV362(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// A database that a test made of parts may have none.
	if messages, err := txTableExists(tx, "agent_messages"); err != nil {
		return err
	} else if messages {
		if _, err := tx.Exec(`ALTER TABLE agent_messages ADD COLUMN chat_post_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_agent_messages_chat_post ON agent_messages(chat_post_id) WHERE chat_post_id <> '';`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`ALTER TABLE chat_posts ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_posts ADD COLUMN mail TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 362;`); err != nil {
		return err
	}
	return tx.Commit()
}
