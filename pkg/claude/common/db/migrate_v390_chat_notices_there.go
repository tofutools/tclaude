package db

import "database/sql"

// migrateV389toV390 creates chat_threads_there and chat_notices_there: in which threads on linked
// machines somebody here wrote, and what those machines tell them of (chat_notices_there.go). Both
// are the chat's alone and nothing refers to them. Without them nobody here is told of a post
// there, and everything else is as before.
func migrateV389toV390(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_threads_there (
	peer        TEXT NOT NULL,
	thread      TEXT NOT NULL,
	participant TEXT NOT NULL,
	last_at     INTEGER NOT NULL,
	PRIMARY KEY (peer, thread, participant)
) STRICT, WITHOUT ROWID;
CREATE TABLE chat_notices_there (
	id          INTEGER PRIMARY KEY,
	message_id  INTEGER UNIQUE REFERENCES agent_messages(id) ON DELETE CASCADE,
	peer        TEXT NOT NULL,
	group_ref   TEXT NOT NULL,
	channel     TEXT NOT NULL,
	thread      TEXT NOT NULL,
	post        TEXT NOT NULL,
	participant TEXT NOT NULL,
	why         TEXT NOT NULL CHECK(why IN ('asked', 'named', 'thread')),
	earlier     TEXT NOT NULL DEFAULT '',
	settled     INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL,
	UNIQUE(peer, post, participant)
) STRICT;
CREATE INDEX idx_chat_notices_there_thread ON chat_notices_there(peer, thread, participant);`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 390`); err != nil {
		return err
	}
	return tx.Commit()
}
