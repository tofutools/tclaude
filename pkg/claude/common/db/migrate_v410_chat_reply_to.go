package db

import (
	"database/sql"
	"fmt"
)

// migrateV409toV410 adds which post of its thread a post answers (ChatPost.InReplyTo). To go back,
// drop the column.
func migrateV409toV410(d *sql.DB) error {
	const about = "migrate v409→v410 (chat reply to one post)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := addColumnIfMissing(tx, "chat_posts", "in_reply_to", `ALTER TABLE chat_posts ADD COLUMN in_reply_to TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 410`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	return tx.Commit()
}
