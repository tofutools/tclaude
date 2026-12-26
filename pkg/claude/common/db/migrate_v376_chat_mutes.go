package db

import "database/sql"

// migrateV375toV376 creates chat_mutes: what the operator muted in the chat (chat_mutes.go).
func migrateV375toV376(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_mutes (
	id         INTEGER PRIMARY KEY,
	channel_id TEXT REFERENCES chat_channels(id) ON DELETE CASCADE,
	root_id    TEXT NOT NULL DEFAULT '',
	group_id   INTEGER REFERENCES agent_groups(id) ON DELETE CASCADE,
	ends_at    INTEGER,
	created_at INTEGER NOT NULL,
	CHECK ((channel_id IS NULL) <> (group_id IS NULL)),
	UNIQUE (channel_id, root_id),
	UNIQUE (group_id)
) STRICT;
UPDATE schema_version SET version = 376;`); err != nil {
		return err
	}
	return tx.Commit()
}
