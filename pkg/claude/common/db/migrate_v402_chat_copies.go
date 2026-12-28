package db

import (
	"database/sql"
	"fmt"
)

// migrateV401toV402 adds the record of posts that were copied into a new thread (chat_copies.go):
// a row for each time, and one for each post. The copies themselves are ordinary posts. The
// originals can go without their copies, so nothing refers to them. To go back, drop both tables.
func migrateV401toV402(d *sql.DB) error {
	const about = "migrate v401→v402 (chat copies)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS chat_copies (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			from_channel TEXT NOT NULL,
			from_root    TEXT NOT NULL,
			to_root      TEXT REFERENCES chat_posts(id) ON DELETE CASCADE,
			made_by      TEXT NOT NULL,
			made_at      INTEGER NOT NULL,
			posts        INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX IF NOT EXISTS idx_chat_copies_from ON chat_copies(from_root)`,
		`CREATE INDEX IF NOT EXISTS idx_chat_copies_to ON chat_copies(to_root)`,
		// author, author_name and written_at are the original's, as they were.
		`CREATE TABLE IF NOT EXISTS chat_copied_posts (
			post_id     TEXT PRIMARY KEY REFERENCES chat_posts(id) ON DELETE CASCADE,
			copy_id     INTEGER NOT NULL REFERENCES chat_copies(id) ON DELETE CASCADE,
			ordinal     INTEGER NOT NULL,
			source_post TEXT NOT NULL,
			author      TEXT NOT NULL,
			author_name TEXT NOT NULL,
			written_at  INTEGER NOT NULL,
			UNIQUE (copy_id, ordinal)
		) STRICT, WITHOUT ROWID`,
		`UPDATE schema_version SET version = 402`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	return tx.Commit()
}
