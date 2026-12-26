package db

import "database/sql"

// migrateV381toV382 notes the links between groups that opened chat channels when that became
// possible: the operator made them for messages, and is told of them once (group_link_notice.go).
func migrateV381toV382(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE agent_group_link_notices (
	link_id INTEGER PRIMARY KEY REFERENCES agent_group_links(id) ON DELETE CASCADE
) STRICT`); err != nil {
		return err
	}
	// A partial database that is healed may have no links.
	if links, err := txTableExists(tx, "agent_group_links"); err != nil {
		return err
	} else if links {
		if _, err := tx.Exec(`INSERT INTO agent_group_link_notices (link_id) SELECT id FROM agent_group_links WHERE channels = 1`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 382`); err != nil {
		return err
	}
	return tx.Commit()
}
