package db

import "database/sql"

// migrateV354toV355 adds human_messages.file_links: a JSON array of the files a
// notification's text names by path and whose sender proved it can read them
// (HumanFileLink), empty for none. Messages from before it keep plain paths.
func migrateV354toV355(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var hasHumanMessages int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='human_messages')`).Scan(&hasHumanMessages); err != nil {
		return err
	}
	stmts := []string{`UPDATE schema_version SET version = 355`}
	if hasHumanMessages != 0 {
		stmts = append([]string{`ALTER TABLE human_messages ADD COLUMN file_links TEXT NOT NULL DEFAULT ''`}, stmts...)
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
