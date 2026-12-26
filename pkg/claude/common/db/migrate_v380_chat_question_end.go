package db

import "database/sql"

// migrateV379toV380 adds to a question in the chat how it was ended without an answer, as
// JSON, empty for one that was not (chat_question_end.go). To go back: DROP COLUMN ended.
func migrateV379toV380(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_posts ADD COLUMN ended TEXT NOT NULL DEFAULT '';
UPDATE schema_version SET version = 380;`); err != nil {
		return err
	}
	return tx.Commit()
}
