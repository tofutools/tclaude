package db

import "database/sql"

// migrateV379toV380 adds whether a link between groups also opens the open chat channels of the
// group that it leads to. The links that exist do. Only one that an owner of the group it comes
// from made, with nothing to show that they had a say in the other group, stays for messages.
func migrateV379toV380(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE agent_group_links ADD COLUMN channels INTEGER NOT NULL DEFAULT 1 CHECK(channels IN (0, 1));
UPDATE agent_group_links AS l SET channels = 0
WHERE EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = l.from_group_id AND o.agent_id = l.by_agent)
	AND NOT EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = l.to_group_id AND o.agent_id = l.by_agent)
	AND NOT EXISTS (SELECT 1 FROM agent_group_links b WHERE b.from_group_id = l.to_group_id AND b.to_group_id = l.from_group_id AND b.by_agent = l.by_agent)
	AND NOT EXISTS (SELECT 1 FROM agent_permissions p WHERE p.agent_id = l.by_agent AND p.effect = 'grant' AND p.slug IN ('groups.link.add', 'groups.admin'))
	AND NOT EXISTS (SELECT 1 FROM agent_sudo_grants s WHERE s.agent_id = l.by_agent AND s.slug IN ('groups.link.add', 'groups.admin'))
	AND NOT EXISTS (SELECT 1 FROM agent_group_permissions p JOIN agent_group_members m ON m.group_id = p.group_id
		WHERE m.agent_id = l.by_agent AND p.slug IN ('groups.link.add', 'groups.admin'));
UPDATE schema_version SET version = 380;`); err != nil {
		return err
	}
	return tx.Commit()
}
