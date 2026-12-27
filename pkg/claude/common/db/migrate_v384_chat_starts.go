package db

import "database/sql"

// migrateV383toV384 creates chat_starts: which agent a post was written for as its task, and
// how its start went (chat_starts.go), and adds the channel in which a group's new agents get
// the thread with their task. Nothing else refers to either: without them an agent gets its
// text directly, as before.
func migrateV383toV384(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_starts (
	post_id    TEXT PRIMARY KEY REFERENCES chat_posts(id) ON DELETE CASCADE,
	root_id    TEXT NOT NULL,
	agent_id   TEXT NOT NULL,
	name       TEXT NOT NULL DEFAULT '',
	profile    TEXT NOT NULL DEFAULT '',
	state      TEXT NOT NULL CHECK(state IN ('starting', 'running', 'failed')),
	why        TEXT NOT NULL DEFAULT '',
	started_by TEXT NOT NULL,
	created_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_starts_root ON chat_starts(root_id, created_at);
CREATE INDEX idx_chat_starts_starting ON chat_starts(created_at) WHERE state = 'starting';`); err != nil {
		return err
	}
	// A partial database that is healed may lack the groups.
	groups, err := txTableExists(tx, "agent_groups")
	if err != nil {
		return err
	}
	if groups {
		if _, err := tx.Exec(`ALTER TABLE agent_groups ADD COLUMN chat_start_channel TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 384`); err != nil {
		return err
	}
	return tx.Commit()
}
