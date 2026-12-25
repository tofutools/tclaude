package db

import "database/sql"

// migrateV356toV357 adds chat_posts.source: which part of tclaude wrote an
// automatic notice ("cron", say), empty for a post that somebody wrote. A trigger
// raises the version of a group's channels when the group is renamed, archived
// or unarchived, since all of them show in the channel.
func migrateV356toV357(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_posts ADD COLUMN source TEXT NOT NULL DEFAULT '';
CREATE TRIGGER chat_channels_group_changed AFTER UPDATE OF name, archived_at ON agent_groups
WHEN OLD.name <> NEW.name OR (OLD.archived_at IS NULL) <> (NEW.archived_at IS NULL)
BEGIN
	UPDATE chat_channels SET version = version + 1 WHERE group_id = NEW.id;
END;
UPDATE schema_version SET version = 357;`); err != nil {
		return err
	}
	return tx.Commit()
}
