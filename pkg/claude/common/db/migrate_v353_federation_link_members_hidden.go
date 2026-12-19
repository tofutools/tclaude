package db

import (
	"database/sql"
	"fmt"
)

// migrateV352toV353 adds federation_group_links.members_hidden. A cross-node
// group link lets its members see the linked group's members (read-only
// agents.status.read, derived from the link); this node-local flag turns
// that off for one link. 0, visible, is right for every existing link: a
// link already says these agents may talk, and seeing who is on the other
// side is part of that.
func migrateV352toV353(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v352→v353 (link members_hidden): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var haveTable int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'federation_group_links'`).Scan(&haveTable); err != nil {
		return fmt.Errorf("migrate v352→v353 (probe table): %w", err)
	}
	if haveTable > 0 {
		var haveColumn int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('federation_group_links') WHERE name = 'members_hidden'`).Scan(&haveColumn); err != nil {
			return fmt.Errorf("migrate v352→v353 (probe column): %w", err)
		}
		if haveColumn == 0 {
			if _, err := tx.Exec(`ALTER TABLE federation_group_links
				ADD COLUMN members_hidden INTEGER NOT NULL DEFAULT 0 CHECK(members_hidden IN (0, 1))`); err != nil {
				return fmt.Errorf("migrate v352→v353 (add members_hidden): %w", err)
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
