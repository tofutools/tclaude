package db

import "database/sql"

// migrateV373toV374 adds chat_reactions: the emojis that participants put on posts.
func migrateV373toV374(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE chat_reactions (
	post_id     TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	emoji       TEXT NOT NULL,
	participant TEXT NOT NULL,
	name        TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL,
	-- The emoji's place among those on the post, which it keeps while anybody's is there.
	place       INTEGER NOT NULL,
	-- The agent that wrote the post and was not told of this yet.
	tell        TEXT NOT NULL DEFAULT '',
	PRIMARY KEY(post_id, emoji, participant)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_reactions_tell ON chat_reactions(tell) WHERE tell <> '';
UPDATE schema_version SET version = 374;`); err != nil {
		return err
	}
	return tx.Commit()
}
