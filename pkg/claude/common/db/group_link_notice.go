package db

import "time"

// GroupLinksToTell lists the links that open chat channels since an update, and of which the
// operator was not told yet: those between active groups that still open them.
func GroupLinksToTell() ([]*AgentGroupLink, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (*AgentGroupLink, error) { return scanAgentGroupLink(s) },
		`SELECT l.id, l.from_group_id, l.to_group_id, l.mode, l.created_at, l.by_conv, l.by_agent, l.channels
		FROM agent_group_link_notices n JOIN agent_group_links l ON l.id = n.link_id
		JOIN agent_groups f ON f.id = l.from_group_id JOIN agent_groups t ON t.id = l.to_group_id
		WHERE l.channels = 1 AND f.archived_at IS NULL AND t.archived_at IS NULL ORDER BY f.name, t.name, l.id`)
}

// TellGroupLinks gives the operator the message, and forgets the links: they are told once.
func TellGroupLinks(m *HumanMessage) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if m != nil {
		if _, err := tx.Exec(`INSERT INTO human_messages (from_conv, from_title, subject, body, created_at) VALUES ('', ?, ?, ?, ?)`,
			m.FromTitle, m.Subject, m.Body, dbTime(time.Now())); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM agent_group_link_notices`); err != nil {
		return err
	}
	return tx.Commit()
}
