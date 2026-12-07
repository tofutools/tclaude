package db

import "database/sql"

// migrateV349toV350 pairs a decision's options with the pictures they stand
// for: human_messages.option_attachments is a JSON array with one entry per
// option, the 1-based place of its file among the message's attachments (0
// for none), '' when no option has a picture.
func migrateV349toV350(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var hasHumanMessages int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='human_messages')`).Scan(&hasHumanMessages); err != nil {
		return err
	}
	stmts := []string{`UPDATE schema_version SET version = 350`}
	if hasHumanMessages != 0 {
		stmts = append([]string{`ALTER TABLE human_messages ADD COLUMN option_attachments TEXT NOT NULL DEFAULT ''`}, stmts...)
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
