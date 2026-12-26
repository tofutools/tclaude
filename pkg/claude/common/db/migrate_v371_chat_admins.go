package db

import "database/sql"

// migrateV370toV371 adds the admins of a channel, the invitations to one, and
// members_version, which goes up when somebody comes, goes or changes standing in it. Who
// made a channel becomes its first admin, if they are in it.
func migrateV370toV371(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_channels ADD COLUMN members_version INTEGER NOT NULL DEFAULT 0;
CREATE TABLE chat_admins (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	added_by    TEXT NOT NULL DEFAULT '',
	added_at    INTEGER NOT NULL,
	PRIMARY KEY(channel_id, participant)
) STRICT, WITHOUT ROWID;
CREATE TABLE chat_invitations (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	invited_by  TEXT NOT NULL,
	invited_at  INTEGER NOT NULL,
	-- Invited from outside the channel's group.
	guest       INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(channel_id, participant)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_invitations_participant ON chat_invitations(participant);
UPDATE schema_version SET version = 371;`); err != nil {
		return err
	}
	// A half-migrated database from long ago can lack them, and has no channels then.
	for _, table := range []string{"agent_group_members", "agent_group_owners"} {
		if is, err := txTableExists(tx, table); err != nil {
			return err
		} else if !is {
			return tx.Commit()
		}
	}
	if _, err := tx.Exec(`INSERT INTO chat_admins (channel_id, participant, added_by, added_at)
	SELECT c.id, c.created_by, c.created_by, c.created_at FROM chat_channels c
	WHERE c.kind = 'topic' AND c.created_by NOT IN ('', 'operator') AND (
		EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = c.created_by AND m.guest = 1)
		OR (EXISTS (SELECT 1 FROM agent_group_members g WHERE g.group_id = c.group_id AND g.agent_id = c.created_by)
			OR EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = c.group_id AND o.agent_id = c.created_by))
		AND (c.private = 0 OR EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = c.created_by)));
CREATE TRIGGER chat_member_joined_group AFTER INSERT ON agent_group_members BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = NEW.group_id;
END;
CREATE TRIGGER chat_owner_joined_group AFTER INSERT ON agent_group_owners BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = NEW.group_id;
END;
CREATE TRIGGER chat_member_left_group AFTER DELETE ON agent_group_members BEGIN
	DELETE FROM chat_admins WHERE participant = OLD.agent_id
		AND channel_id IN (SELECT id FROM chat_channels WHERE group_id = OLD.group_id)
		AND NOT EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = OLD.group_id AND o.agent_id = OLD.agent_id)
		AND NOT EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = chat_admins.channel_id AND m.participant = OLD.agent_id AND m.guest = 1);
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = OLD.group_id;
END;
CREATE TRIGGER chat_owner_left_group AFTER DELETE ON agent_group_owners BEGIN
	DELETE FROM chat_admins WHERE participant = OLD.agent_id
		AND channel_id IN (SELECT id FROM chat_channels WHERE group_id = OLD.group_id)
		AND NOT EXISTS (SELECT 1 FROM agent_group_members g WHERE g.group_id = OLD.group_id AND g.agent_id = OLD.agent_id)
		AND NOT EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = chat_admins.channel_id AND m.participant = OLD.agent_id AND m.guest = 1);
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE group_id = OLD.group_id;
END;`); err != nil {
		return err
	}
	return tx.Commit()
}
