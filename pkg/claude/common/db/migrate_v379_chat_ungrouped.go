package db

import "database/sql"

// migrateV378toV379 adds channels that are in no group. They say so themselves: without a
// group alone a channel is one of a deleted group. The Steward can be in a channel as such
// (ChatSteward), so who is in it changes with the seat.
func migrateV378toV379(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_channels ADD COLUMN ungrouped INTEGER NOT NULL DEFAULT 0
	CHECK(ungrouped = 0 OR (kind = 'topic' AND private = 1 AND group_id IS NULL));
CREATE UNIQUE INDEX idx_chat_channels_ungrouped ON chat_channels(name) WHERE ungrouped = 1 AND archived_at IS NULL;
CREATE TRIGGER chat_steward_seated AFTER INSERT ON steward_roster WHEN NEW.seat = 'active' BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE id IN (SELECT channel_id FROM chat_members WHERE participant = 'steward');
END;
CREATE TRIGGER chat_steward_left AFTER DELETE ON steward_roster WHEN OLD.seat = 'active' BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE id IN (SELECT channel_id FROM chat_members WHERE participant = 'steward');
END;
CREATE TRIGGER chat_steward_moved AFTER UPDATE OF seat ON steward_roster WHEN NEW.seat <> OLD.seat BEGIN
	UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE id IN (SELECT channel_id FROM chat_members WHERE participant = 'steward');
END;
UPDATE schema_version SET version = 379;`); err != nil {
		return err
	}
	return tx.Commit()
}
