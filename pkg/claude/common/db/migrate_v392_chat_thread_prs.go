package db

import "database/sql"

// migrateV391toV392 creates chat_thread_prs: the pull requests on a thread (chat_thread_prs.go).
// It is the chat's alone and nothing refers to it: dropped, threads just don't show them.
func migrateV391toV392(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_thread_prs (
	n        INTEGER PRIMARY KEY AUTOINCREMENT,
	root_id  TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	pr_key   TEXT NOT NULL,
	url      TEXT NOT NULL,
	summary  TEXT NOT NULL DEFAULT '',
	added_by TEXT NOT NULL,
	added_at INTEGER NOT NULL,
	UNIQUE (root_id, pr_key)
) STRICT;
CREATE INDEX idx_chat_thread_prs_key ON chat_thread_prs(pr_key);
CREATE INDEX idx_chat_thread_prs_by ON chat_thread_prs(added_by);`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 392`); err != nil {
		return err
	}
	return tx.Commit()
}
