package db

import "database/sql"

// migrateV363toV364 indexes the messages that no agent got yet, for what waits
// for each agent (WaitingMailboxes).
func migrateV363toV364(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// A database that a test made of parts may have none.
	if messages, err := txTableExists(tx, "agent_messages"); err != nil {
		return err
	} else if messages {
		if _, err := tx.Exec(`CREATE INDEX idx_agent_messages_undelivered ON agent_messages(to_agent) WHERE delivered_at IS NULL AND read_at IS NULL`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 364`); err != nil {
		return err
	}
	return tx.Commit()
}
