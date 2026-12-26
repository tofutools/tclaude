package db

import "database/sql"

// migrateV367toV368 adds two columns to chat_posts, both JSON and empty for none:
// choices are the options that a question gives, pick is what an answer picked of them.
// The indexes find a thread's questions and picks.
func migrateV367toV368(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_posts ADD COLUMN choices TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_posts ADD COLUMN pick TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_chat_posts_asks ON chat_posts(root_id, seq) WHERE asks <> '';
CREATE INDEX idx_chat_posts_picks ON chat_posts(root_id, seq) WHERE pick <> '';
UPDATE schema_version SET version = 368;`); err != nil {
		return err
	}
	return tx.Commit()
}
