package db

import (
	"database/sql"
	"fmt"
)

// migrateV402toV403 adds the record of who folded the posts that went on in a new thread, or
// unfolded them (chat_folds.go). To go back, drop the table.
func migrateV402toV403(d *sql.DB) error {
	const about = "migrate v402→v403 (chat folds)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS chat_folds (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			copy_id INTEGER NOT NULL REFERENCES chat_copies(id) ON DELETE CASCADE,
			folded  INTEGER NOT NULL,
			by      TEXT NOT NULL,
			by_name TEXT NOT NULL,
			at      INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX IF NOT EXISTS idx_chat_folds_copy ON chat_folds(copy_id)`,
		`UPDATE schema_version SET version = 403`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	return tx.Commit()
}
