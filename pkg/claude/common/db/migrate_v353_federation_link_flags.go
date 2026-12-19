package db

import (
	"database/sql"
	"fmt"
)

// migrateV352toV353 adds two node-local flags to federation_group_links, each
// turning off this node's half of what a cross-node link gives:
//
//   - members_hidden: the members' read-only view of each other's member
//     lists (agents.status.read, derived from the link).
//   - messaging_off: messaging across the link in its direction.
//
// 0 is right for every existing link: a link already says these agents may
// talk, and seeing who is on the other side is part of that.
func migrateV352toV353(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v352→v353 (link flags): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var haveTable int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'federation_group_links'`).Scan(&haveTable); err != nil {
		return fmt.Errorf("migrate v352→v353 (probe table): %w", err)
	}
	if haveTable > 0 {
		for _, column := range []string{"members_hidden", "messaging_off"} {
			var haveColumn int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('federation_group_links') WHERE name = ?`, column).Scan(&haveColumn); err != nil {
				return fmt.Errorf("migrate v352→v353 (probe %s): %w", column, err)
			}
			if haveColumn == 0 {
				if _, err := tx.Exec(`ALTER TABLE federation_group_links
					ADD COLUMN ` + column + ` INTEGER NOT NULL DEFAULT 0 CHECK(` + column + ` IN (0, 1))`); err != nil {
					return fmt.Errorf("migrate v352→v353 (add %s): %w", column, err)
				}
			}
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 353`); err != nil {
		return fmt.Errorf("migrate v352→v353 (version): %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v352→v353 (commit): %w", err)
	}
	return nil
}
