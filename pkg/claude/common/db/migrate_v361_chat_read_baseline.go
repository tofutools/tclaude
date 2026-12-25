package db

import "database/sql"

// migrateV360toV361 marks what is in the chat already as read by the operator.
// From here on, a channel or a thread without a mark is unread.
func migrateV360toV361(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
	SELECT 'operator', id, '', last_seq, created_at FROM chat_channels WHERE last_seq > 0;
INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
	SELECT 'operator', channel_id, root_id, last_seq, updated_at FROM chat_threads WHERE last_seq > 0;
UPDATE schema_version SET version = 361;`); err != nil {
		return err
	}
	return tx.Commit()
}
