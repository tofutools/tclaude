package db

import "database/sql"

// migrateV359toV360 adds chat_post_files, the files on a post, whose bytes lie
// where those of ordinary messages do. It also adds chat_members.guest: who is
// in a channel without being in its group. Those from before stay as they were.
func migrateV359toV360(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_post_files (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	post_id      TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	ordinal      INTEGER NOT NULL,
	filename     TEXT NOT NULL,
	content_type TEXT NOT NULL,
	size_bytes   INTEGER NOT NULL,
	storage_path TEXT NOT NULL,
	UNIQUE(post_id, ordinal)
) STRICT;
ALTER TABLE chat_members ADD COLUMN guest INTEGER NOT NULL DEFAULT 0;
UPDATE chat_members SET guest = 1;
UPDATE schema_version SET version = 360;`); err != nil {
		return err
	}
	return tx.Commit()
}
