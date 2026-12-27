package db

import "database/sql"

// migrateV392toV393 creates chat_mutes_there: what the operator muted on linked machines
// (chat_mutes_there.go). It is the chat's alone and nothing refers to it. Without it nothing
// there is muted, and everything else is as before.
func migrateV392toV393(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_mutes_there (
	id         INTEGER PRIMARY KEY,
	peer       TEXT NOT NULL,
	channel    TEXT NOT NULL DEFAULT '',
	thread     TEXT NOT NULL DEFAULT '',
	address    TEXT NOT NULL DEFAULT '',
	ends_at    INTEGER,
	created_at INTEGER NOT NULL,
	CHECK (thread = '' OR channel <> ''),
	UNIQUE (peer, channel, thread)
) STRICT;
UPDATE schema_version SET version = 393;`); err != nil {
		return err
	}
	return tx.Commit()
}
