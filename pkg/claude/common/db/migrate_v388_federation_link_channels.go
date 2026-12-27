package db

import (
	"database/sql"
	"fmt"
)

// migrateV387toV388 adds whether this node's half of a cross-node link carries messages only, and
// not the open chat channels of the group that the link leads to. The links that exist carry
// both. Only one that the peer made and no operator here agreed to stays for messages: its
// members are hidden, and the peer is not one that may do everything here.
func migrateV387toV388(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v387→v388 (link channels): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// A partial database that is healed may lack one of the tables.
	links, err := txTableExists(tx, "federation_group_links")
	if err != nil {
		return fmt.Errorf("migrate v387→v388 (link channels): %w", err)
	}
	peers, err := txTableExists(tx, "federation_peers")
	if err != nil {
		return fmt.Errorf("migrate v387→v388 (link channels): %w", err)
	}
	if links {
		if err := addColumnIfMissing(tx, "federation_group_links", "channels_off",
			`ALTER TABLE federation_group_links ADD COLUMN channels_off INTEGER NOT NULL DEFAULT 0 CHECK(channels_off IN (0, 1))`); err != nil {
			return fmt.Errorf("migrate v387→v388 (link channels): %w", err)
		}
	}
	if links {
		stays := `UPDATE federation_group_links SET channels_off = 1 WHERE direction = 'in' AND members_hidden = 1`
		if peers {
			stays += ` AND peer NOT IN (SELECT instance_id FROM federation_peers WHERE trust_level = '` + FederationTrustUnrestricted + `')`
		}
		if _, err := tx.Exec(stays); err != nil {
			return fmt.Errorf("migrate v387→v388 (link channels): %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 388`); err != nil {
		return fmt.Errorf("migrate v387→v388 (link channels): version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v387→v388 (link channels): commit: %w", err)
	}
	return nil
}
