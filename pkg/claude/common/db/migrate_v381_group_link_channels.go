package db

import "database/sql"

// migrateV380toV381 adds whether a link between groups also opens the open chat channels of the
// group that it leads to. The links that exist do. Only one that an owner of the group it comes
// from made, with nothing to show that they had a say in the other group, stays for messages.
func migrateV380toV381(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// A partial database that is healed may lack one of the tables that say who made a link.
	links, err := txTableExists(tx, "agent_group_links")
	if err != nil {
		return err
	}
	known := links
	for _, table := range []string{"agent_group_owners", "agent_group_members", "agent_permissions", "agent_sudo_grants", "agent_group_permissions"} {
		is, err := txTableExists(tx, table)
		if err != nil {
			return err
		}
		known = known && is
	}
	if links {
		if _, err := tx.Exec(`ALTER TABLE agent_group_links ADD COLUMN channels INTEGER NOT NULL DEFAULT 1 CHECK(channels IN (0, 1))`); err != nil {
			return err
		}
	}
	if known {
		if _, err := tx.Exec(`
UPDATE agent_group_links AS l SET channels = 0
WHERE EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = l.from_group_id AND o.agent_id = l.by_agent)
	AND NOT EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = l.to_group_id AND o.agent_id = l.by_agent)
	AND NOT EXISTS (SELECT 1 FROM agent_group_links b WHERE b.from_group_id = l.to_group_id AND b.to_group_id = l.from_group_id AND b.by_agent = l.by_agent)
	AND NOT EXISTS (SELECT 1 FROM agent_permissions p WHERE p.agent_id = l.by_agent AND p.effect = 'grant' AND p.slug IN ('groups.link.add', 'groups.admin'))
	AND NOT EXISTS (SELECT 1 FROM agent_sudo_grants s WHERE s.agent_id = l.by_agent AND s.slug IN ('groups.link.add', 'groups.admin'))
	AND NOT EXISTS (SELECT 1 FROM agent_group_permissions p JOIN agent_group_members m ON m.group_id = p.group_id
		WHERE m.agent_id = l.by_agent AND p.slug IN ('groups.link.add', 'groups.admin'));`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 381`); err != nil {
		return err
	}
	return tx.Commit()
}
