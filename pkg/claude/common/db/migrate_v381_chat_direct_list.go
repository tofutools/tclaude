package db

import "database/sql"

// migrateV380toV381 creates chat_direct_list: which direct messages a participant closed in
// their list, and when they opened one last (chat_direct_list.go). Nothing else refers to it:
// without the table every direct message is in the list, as before.
func migrateV380toV381(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_direct_list (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	closed_seq  INTEGER,
	opened_at   INTEGER,
	PRIMARY KEY (channel_id, participant)
) STRICT, WITHOUT ROWID;
UPDATE schema_version SET version = 381;`); err != nil {
		return err
	}
	return tx.Commit()
}
