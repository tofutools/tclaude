package db

import "database/sql"

// migrateV377toV378 adds the board tasks of the chat's threads. A task that is gone from its
// board stays here, so that the thread can say so.
func migrateV377toV378(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_thread_tasks (
	n        INTEGER PRIMARY KEY AUTOINCREMENT,
	root_id  TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	task_id  TEXT NOT NULL,
	added_by TEXT NOT NULL,
	added_at INTEGER NOT NULL,
	UNIQUE (root_id, task_id)
) STRICT;
CREATE INDEX idx_chat_thread_tasks_task ON chat_thread_tasks(task_id);
UPDATE schema_version SET version = 378;`); err != nil {
		return err
	}
	return tx.Commit()
}
