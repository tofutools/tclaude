package db

import "database/sql"

// migrateV364toV365 makes the counts of what is new in the chat fast, with an index
// that has all they need, and lets an agent's marks follow its mail: when it has read
// a direct message as mail, by whichever way, the mark moves up to before the oldest
// post there that it has not read. The counts are right without that
// (chatNotReadAsMail), but would go through more and more posts.
//
// It runs in the prompt hook too, so a step goes through 50 posts at most, and the
// next one goes on from there.
func migrateV364toV365(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE INDEX idx_chat_posts_new ON chat_posts(channel_id, seq, author, deleted_at, source, root_id, id)`); err != nil {
		return err
	}
	// A database that a test made of parts may have none.
	if messages, err := txTableExists(tx, "agent_messages"); err != nil {
		return err
	} else if messages {
		if _, err := tx.Exec(`CREATE TRIGGER agent_messages_read_in_chat AFTER UPDATE OF read_at ON agent_messages
WHEN OLD.read_at IS NULL AND NEW.read_at IS NOT NULL AND NEW.chat_post_id <> '' AND NEW.to_agent <> ''
BEGIN
	INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
		SELECT NEW.to_agent, b.id, t.root_id, MIN(t.last_seq, b.upto), NEW.read_at FROM (
			SELECT c.id, COALESCE(r.seq, 0) AS mark, COALESCE((SELECT p.seq FROM chat_posts p
				WHERE p.channel_id = c.id AND p.seq > COALESCE(r.seq, 0) AND p.seq <= COALESCE(r.seq, 0) + 50
				AND p.author <> NEW.to_agent AND p.deleted_at IS NULL AND NOT (
				EXISTS (SELECT 1 FROM agent_messages x WHERE x.chat_post_id = p.id AND x.chat_post_id <> '' AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)
				OR EXISTS (SELECT 1 FROM chat_wakes w JOIN agent_messages x ON x.id = w.message_id WHERE w.post_id = p.id AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL))
				ORDER BY p.seq LIMIT 1) - 1, MIN(c.last_seq, COALESCE(r.seq, 0) + 50)) AS upto
			FROM chat_posts o CROSS JOIN chat_channels c ON c.id = o.channel_id
			LEFT JOIN chat_read r ON r.participant = NEW.to_agent AND r.channel_id = c.id AND r.root_id = ''
			WHERE o.id = NEW.chat_post_id AND c.kind = 'direct') b
		CROSS JOIN chat_threads t ON t.channel_id = b.id AND t.version > b.mark WHERE b.upto > b.mark AND t.last_seq > 0
		-- The channel's mark may be past answers that were not read (chat history).
		AND NOT EXISTS (SELECT 1 FROM chat_posts p WHERE p.root_id = t.root_id AND p.seq <= b.mark
			AND p.seq > COALESCE((SELECT r.seq FROM chat_read r WHERE r.participant = NEW.to_agent AND r.channel_id = b.id AND r.root_id = t.root_id), 0)
			AND p.author <> NEW.to_agent AND p.deleted_at IS NULL AND NOT (
				EXISTS (SELECT 1 FROM agent_messages x WHERE x.chat_post_id = p.id AND x.chat_post_id <> '' AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)
				OR EXISTS (SELECT 1 FROM chat_wakes w JOIN agent_messages x ON x.id = w.message_id WHERE w.post_id = p.id AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)))
		ON CONFLICT DO UPDATE SET seq = excluded.seq, read_at = excluded.read_at WHERE excluded.seq > seq;
	INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
		SELECT NEW.to_agent, b.id, '', b.upto, NEW.read_at FROM (
			SELECT c.id, COALESCE(r.seq, 0) AS mark, COALESCE((SELECT p.seq FROM chat_posts p
				WHERE p.channel_id = c.id AND p.seq > COALESCE(r.seq, 0) AND p.seq <= COALESCE(r.seq, 0) + 50
				AND p.author <> NEW.to_agent AND p.deleted_at IS NULL AND NOT (
				EXISTS (SELECT 1 FROM agent_messages x WHERE x.chat_post_id = p.id AND x.chat_post_id <> '' AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL)
				OR EXISTS (SELECT 1 FROM chat_wakes w JOIN agent_messages x ON x.id = w.message_id WHERE w.post_id = p.id AND x.to_agent = NEW.to_agent AND x.read_at IS NOT NULL))
				ORDER BY p.seq LIMIT 1) - 1, MIN(c.last_seq, COALESCE(r.seq, 0) + 50)) AS upto
			FROM chat_posts o CROSS JOIN chat_channels c ON c.id = o.channel_id
			LEFT JOIN chat_read r ON r.participant = NEW.to_agent AND r.channel_id = c.id AND r.root_id = ''
			WHERE o.id = NEW.chat_post_id AND c.kind = 'direct') b
		WHERE b.upto > b.mark
		ON CONFLICT DO UPDATE SET seq = excluded.seq, read_at = excluded.read_at WHERE excluded.seq > seq;
END`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 365`); err != nil {
		return err
	}
	return tx.Commit()
}
