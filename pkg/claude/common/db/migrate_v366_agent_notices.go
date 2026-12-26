package db

import "database/sql"

// migrateV365toV366 adds the last notice of each agent: when it was typed or sent
// into the session, and when the agent took it. The gap between two notices is kept
// with it, also over a restart of the daemon.
func migrateV365toV366(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE agent_notices (
	target     TEXT PRIMARY KEY,
	message_id INTEGER NOT NULL,
	sent_at    INTEGER NOT NULL,
	taken_at   INTEGER,
	marks_conv TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID`); err != nil {
		return err
	}
	// Messages that came while the agent was online and could not be sent yet.
	if _, err := tx.Exec(`CREATE TABLE agent_messages_held (
	message_id INTEGER PRIMARY KEY REFERENCES agent_messages(id) ON DELETE CASCADE
) STRICT`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 366`); err != nil {
		return err
	}
	return tx.Commit()
}
