package db

import "database/sql"

// migrateV393toV394 creates chat_machines_open: that links between machines open chat channels
// here, and which message told the operator (chat_machines_open.go). It is the chat's alone and
// nothing refers to it. Without it no link between machines opens a channel, and everything else
// is as before.
func migrateV393toV394(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_machines_open (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	message_id INTEGER NOT NULL DEFAULT 0,
	opened_at  INTEGER NOT NULL
) STRICT;
UPDATE schema_version SET version = 394;`); err != nil {
		return err
	}
	return tx.Commit()
}
