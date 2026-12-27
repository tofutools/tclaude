package db

import (
	"database/sql"
	"fmt"
)

// migrateV393toV394 adds channels_told to the links between machines: whether the operator was told
// that the link opens chat channels, without which it opens none (TellOfLinkChannels). Nobody was
// told of those that exist. It is the chat's alone, and dropping the column loses nothing else.
func migrateV393toV394(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v393→v394 (link channels told): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// A partial database that is healed may lack the table.
	links, err := txTableExists(tx, "federation_group_links")
	if err != nil {
		return fmt.Errorf("migrate v393→v394 (link channels told): %w", err)
	}
	if links {
		if err := addColumnIfMissing(tx, "federation_group_links", "channels_told",
			`ALTER TABLE federation_group_links ADD COLUMN channels_told INTEGER NOT NULL DEFAULT 0 CHECK(channels_told IN (0, 1))`); err != nil {
			return fmt.Errorf("migrate v393→v394 (link channels told): %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 394`); err != nil {
		return fmt.Errorf("migrate v393→v394 (link channels told): version: %w", err)
	}
	return tx.Commit()
}
