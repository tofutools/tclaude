package db

import (
	"database/sql"
	"fmt"
)

// migrateV397toV398 adds what each linked machine may see of the chat that waits for this node's
// operator (PeerHumanChat). It is the chat's alone, and can be dropped with its triggers.
func migrateV397toV398(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v397→v398 (peer human chat): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmts := []string{`CREATE TABLE IF NOT EXISTS federation_peer_human_chat (
			peer TEXT PRIMARY KEY,
			told INTEGER NOT NULL DEFAULT 0 CHECK (told IN (0, 1)),
			off  INTEGER NOT NULL DEFAULT 0 CHECK (off IN (0, 1))
		) STRICT`}
	// A partial database that is healed may lack the table.
	if there, err := txTableExists(tx, "federation_peers"); err != nil {
		return fmt.Errorf("migrate v397→v398 (peer human chat): %w", err)
	} else if there {
		// Full trust that is given, by whatever way, is told of, also when it was there before.
		stmts = append(stmts,
			`CREATE TRIGGER IF NOT EXISTS federation_peer_human_chat_restricted AFTER UPDATE OF trust_level ON federation_peers
			WHEN NEW.trust_level != OLD.trust_level BEGIN
				UPDATE federation_peer_human_chat SET told = 0 WHERE peer = NEW.instance_id;
			END`,
			`CREATE TRIGGER IF NOT EXISTS federation_peer_human_chat_gone AFTER DELETE ON federation_peers BEGIN
				UPDATE federation_peer_human_chat SET told = 0 WHERE peer = OLD.instance_id;
			END`)
	}
	for _, stmt := range append(stmts, `UPDATE schema_version SET version = 398`) {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("migrate v397→v398 (peer human chat): %w", err)
		}
	}
	return tx.Commit()
}
