package db

import (
	"database/sql"
	"fmt"
)

// migrateV407toV408 adds the mutes whose time is over, until the operator has seen that
// (chat_mutes_over.go). It is the chat's alone and nothing refers to it: to go back, drop the
// table. Without it a mute ends in silence, as before.
func migrateV407toV408(d *sql.DB) error {
	const about = "migrate v407→v408 (chat mutes over)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS chat_mutes_over (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			channel_id TEXT REFERENCES chat_channels(id) ON DELETE CASCADE,
			root_id    TEXT NOT NULL DEFAULT '',
			group_id   INTEGER REFERENCES agent_groups(id) ON DELETE CASCADE,
			-- On a linked machine, as in chat_mutes_there.
			peer       TEXT,
			channel    TEXT NOT NULL DEFAULT '',
			thread     TEXT NOT NULL DEFAULT '',
			address    TEXT NOT NULL DEFAULT '',
			muted_at   INTEGER NOT NULL,
			ended_at   INTEGER NOT NULL,
			-- The push was made.
			told       INTEGER NOT NULL DEFAULT 0,
			CHECK ((channel_id IS NOT NULL) + (group_id IS NOT NULL) + (peer IS NOT NULL) = 1),
			UNIQUE (channel_id, root_id),
			UNIQUE (group_id),
			UNIQUE (peer, channel, thread)
		) STRICT`,
		`UPDATE schema_version SET version = 408`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	return tx.Commit()
}
