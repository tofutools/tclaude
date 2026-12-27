package db

import "database/sql"

// migrateV388toV389 creates chat_notices: whom on linked machines a post is for, and whether their
// machine was told (chat_notices.go). It is the chat's alone and nothing refers to it, nor it to a post, as a question that was deleted
// with its group is to be settled there too. Without it
// nobody there is told of a post, and everything else is as before.
func migrateV388toV389(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_notices (
	id          INTEGER PRIMARY KEY,
	post_id     TEXT NOT NULL,
	root_id     TEXT NOT NULL,
	channel_id  TEXT NOT NULL,
	group_ref   TEXT NOT NULL,
	participant TEXT NOT NULL,
	why         TEXT NOT NULL CHECK(why IN ('asked', 'named', 'thread')),
	state       TEXT NOT NULL CHECK(state IN ('new', 'asking', 'over')),
	envelope_id TEXT NOT NULL DEFAULT '',
	arrived     INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL,
	UNIQUE(post_id, participant)
) STRICT;
CREATE INDEX idx_chat_notices_open ON chat_notices(id) WHERE state <> 'over';
CREATE INDEX idx_chat_notices_thread ON chat_notices(root_id, participant);
CREATE INDEX idx_chat_notices_envelope ON chat_notices(envelope_id) WHERE envelope_id <> '';`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 389`); err != nil {
		return err
	}
	return tx.Commit()
}
