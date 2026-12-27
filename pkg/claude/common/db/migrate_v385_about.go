package db

import "database/sql"

// migrateV384toV385 creates participant_about and participant_pictures: what agents and the
// operator say of themselves (about.go). Nothing else refers to them, so that they can be
// dropped without losing anything else.
func migrateV384toV385(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE participant_about (
	participant  TEXT PRIMARY KEY,
	agent_id     TEXT REFERENCES agents(agent_id) ON DELETE CASCADE,
	name         TEXT NOT NULL DEFAULT '',
	about        TEXT NOT NULL DEFAULT '',
	emoji        TEXT NOT NULL DEFAULT '',
	color        TEXT NOT NULL DEFAULT '',
	picture      TEXT NOT NULL DEFAULT '',
	status_emoji TEXT NOT NULL DEFAULT '',
	status_text  TEXT NOT NULL DEFAULT '',
	status_until INTEGER,
	updated_at   INTEGER NOT NULL,
	CHECK (participant = COALESCE(agent_id, 'operator'))
) STRICT;
CREATE INDEX idx_participant_about_agent ON participant_about(agent_id);
CREATE TABLE participant_pictures (
	participant TEXT NOT NULL REFERENCES participant_about(participant) ON DELETE CASCADE,
	size        INTEGER NOT NULL,
	png         BLOB NOT NULL,
	PRIMARY KEY (participant, size)
) STRICT;
UPDATE schema_version SET version = 385;`); err != nil {
		return err
	}
	return tx.Commit()
}
