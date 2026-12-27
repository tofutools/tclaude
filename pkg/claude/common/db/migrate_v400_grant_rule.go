package db

import (
	"database/sql"
	"fmt"
)

// migrateV399toV400 adds grant_rule (GrantRule) to the tables that hold standing
// grants: whether one with a scope adds to what is below it.
//
// No row is rewritten. Each gets the empty rule, which holds back as every grant
// with a scope did before, so nobody may do more after the update. To go back,
// drop the columns. One that is still there is emptied: an older tclaude may have
// written other scopes beside its rules.
func migrateV399toV400(d *sql.DB) error {
	const about = "migrate v399→v400 (grant rule)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"agent_permissions", "agent_group_permissions", "steward_carried_permissions"} {
		// A partial database that is healed may lack a table.
		if there, err := txTableExists(tx, table); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		} else if !there {
			continue
		}
		if err := addColumnIfMissing(tx, table, "grant_rule",
			`ALTER TABLE `+table+` ADD COLUMN grant_rule TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
		if _, err := tx.Exec(`UPDATE ` + table + ` SET grant_rule = '' WHERE grant_rule <> ''`); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 400`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	return tx.Commit()
}
