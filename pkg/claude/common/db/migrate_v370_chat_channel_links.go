package db

import "database/sql"

// migrateV369toV370 adds chat_channel_links: which channel a "#name" in a post meant when
// it was written, by the text after the "#", folded.
func migrateV369toV370(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_channel_links (
	post_id    TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	text       TEXT NOT NULL,
	channel_id TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	PRIMARY KEY(post_id, text)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_channel_links_channel ON chat_channel_links(channel_id);
UPDATE schema_version SET version = 370;`); err != nil {
		return err
	}
	return tx.Commit()
}
