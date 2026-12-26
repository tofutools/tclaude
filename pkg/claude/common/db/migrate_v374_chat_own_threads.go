package db

import "database/sql"

// migrateV373toV374 gives chat_read.follows a value above 0 in the threads that the
// operator began or wrote in: answers after that number count as for them. Here it is the
// channel's newest post, so that what was there before does not.
func migrateV373toV374(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at, follows)
	SELECT 'operator', p.channel_id, COALESCE(p.root_id, p.id), 0, MAX(p.created_at), c.last_seq
	FROM chat_posts p JOIN chat_channels c ON c.id = p.channel_id
	WHERE p.author = 'operator' AND p.source = '' AND c.kind <> 'direct' GROUP BY p.channel_id, COALESCE(p.root_id, p.id)
	ON CONFLICT DO UPDATE SET follows = excluded.follows WHERE follows = 0;
UPDATE schema_version SET version = 374;`); err != nil {
		return err
	}
	return tx.Commit()
}
