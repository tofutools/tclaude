package db

import "time"

// GroupLinkToTell is a link that opens chat channels since an update, and of which the operator
// was not told yet.
type GroupLinkToTell struct {
	ID             int64
	From, To, Mode string
}

// GroupLinksToTell lists those between active groups, and says how many more are of an archived
// group: they open nothing, and are told of when it is restored.
func GroupLinksToTell() (links []GroupLinkToTell, archived int, err error) {
	d, err := Open()
	if err != nil {
		return nil, 0, err
	}
	all, err := queryRows(d, func(s rowScanner) (l GroupLinkToTell, err error) {
		var hidden bool
		if err = s.Scan(&l.ID, &l.From, &l.To, &l.Mode, &hidden); hidden {
			l.ID = 0
		}
		return l, err
	}, `SELECT l.id, f.name, t.name, l.mode, f.archived_at IS NOT NULL OR t.archived_at IS NOT NULL
		FROM agent_group_link_notices n JOIN agent_group_links l ON l.id = n.link_id
		JOIN agent_groups f ON f.id = l.from_group_id JOIN agent_groups t ON t.id = l.to_group_id
		WHERE l.channels = 1 ORDER BY f.name, t.name, l.id`)
	for _, l := range all {
		if l.ID == 0 {
			archived++
		} else {
			links = append(links, l)
		}
	}
	return links, archived, err
}

// TellGroupLinks gives the operator the message about the links, and forgets those: they are
// told once.
func TellGroupLinks(m *HumanMessage, links []GroupLinkToTell) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	m.CreatedAt = time.Now()
	if _, err := insertHumanMessage(tx, m); err != nil {
		return err
	}
	for _, l := range links {
		if _, err := tx.Exec(`DELETE FROM agent_group_link_notices WHERE link_id = ?`, l.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
