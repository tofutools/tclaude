package db

import "database/sql"

// migrateV355toV356 adds the chat (chat.go): channels, posts, threads,
// mentions, members and read positions, and a full-text index over the posts.
//
// A participant (an author, a member, a reader) is text: an agent id, or
// "operator". It has no foreign key to agents, because a post outlives its
// author and an author can be on another machine.
//
// chat_threads has a row from the first reply on, with the thread's newest
// number: what is unread in the threads somebody follows is then found
// without visiting posts.
//
// chat_posts has a number of its own as the key, for the index: rows without
// one can be renumbered by a VACUUM.
func migrateV355toV356(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`
CREATE TABLE chat_channels (
	id          TEXT PRIMARY KEY,
	kind        TEXT NOT NULL CHECK(kind IN ('main','topic','direct')),
	group_id    INTEGER REFERENCES agent_groups(id) ON DELETE SET NULL,
	-- A deleted group's name and id, to tell two of the same name apart.
	group_name  TEXT NOT NULL DEFAULT '',
	former_group_id INTEGER,
	name        TEXT NOT NULL DEFAULT '',
	descr       TEXT NOT NULL DEFAULT '',
	private     INTEGER NOT NULL DEFAULT 0,
	created_by  TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL,
	archived_at INTEGER,
	last_seq    INTEGER NOT NULL DEFAULT 0,
	version     INTEGER NOT NULL DEFAULT 0,
	CHECK((kind = 'topic') = (name <> '')),
	CHECK(kind <> 'main' OR private = 0),
	CHECK(kind <> 'direct' OR (private = 1 AND group_id IS NULL))
) STRICT;
CREATE UNIQUE INDEX idx_chat_channels_main ON chat_channels(group_id) WHERE kind = 'main';
CREATE UNIQUE INDEX idx_chat_channels_name ON chat_channels(group_id, name) WHERE kind = 'topic' AND archived_at IS NULL;
CREATE INDEX idx_chat_channels_group ON chat_channels(group_id);

CREATE TABLE chat_posts (
	n           INTEGER PRIMARY KEY AUTOINCREMENT,
	id          TEXT NOT NULL UNIQUE,
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	seq         INTEGER NOT NULL,
	root_id     TEXT REFERENCES chat_posts(id) ON DELETE CASCADE,
	author      TEXT NOT NULL,
	author_name TEXT NOT NULL DEFAULT '',
	body        TEXT NOT NULL,
	client_key  TEXT,
	version     INTEGER NOT NULL,
	created_at  INTEGER NOT NULL,
	edited_at   INTEGER,
	deleted_at  INTEGER,
	UNIQUE(channel_id, seq)
) STRICT;
CREATE UNIQUE INDEX idx_chat_posts_key ON chat_posts(channel_id, author, client_key) WHERE client_key IS NOT NULL;
CREATE INDEX idx_chat_posts_root ON chat_posts(root_id, seq) WHERE root_id IS NOT NULL;
CREATE INDEX idx_chat_posts_top ON chat_posts(channel_id, seq) WHERE root_id IS NULL;
CREATE INDEX idx_chat_posts_version ON chat_posts(channel_id, version);
CREATE INDEX idx_chat_posts_author ON chat_posts(author, n);

CREATE TABLE chat_threads (
	root_id    TEXT PRIMARY KEY REFERENCES chat_posts(id) ON DELETE CASCADE,
	channel_id TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	state      TEXT NOT NULL DEFAULT 'open' CHECK(state IN ('open','done')),
	waits_for  TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL DEFAULT '',
	task_id    TEXT NOT NULL DEFAULT '',
	replies    INTEGER NOT NULL DEFAULT 0,
	last_seq   INTEGER NOT NULL DEFAULT 0,
	updated_by TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL,
	version    INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_chat_threads_channel ON chat_threads(channel_id, version);
CREATE INDEX idx_chat_threads_waits ON chat_threads(waits_for, channel_id) WHERE waits_for <> '' AND state = 'open';

CREATE TABLE chat_mentions (
	participant TEXT NOT NULL,
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	seq         INTEGER NOT NULL,
	post_id     TEXT NOT NULL REFERENCES chat_posts(id) ON DELETE CASCADE,
	PRIMARY KEY(participant, channel_id, seq)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_mentions_post ON chat_mentions(post_id);
CREATE INDEX idx_chat_mentions_channel ON chat_mentions(channel_id);

CREATE TABLE chat_members (
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	participant TEXT NOT NULL,
	added_by    TEXT NOT NULL DEFAULT '',
	added_at    INTEGER NOT NULL,
	PRIMARY KEY(channel_id, participant)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_members_participant ON chat_members(participant);

CREATE TABLE chat_read (
	participant TEXT NOT NULL,
	channel_id  TEXT NOT NULL REFERENCES chat_channels(id) ON DELETE CASCADE,
	root_id     TEXT NOT NULL DEFAULT '',
	seq         INTEGER NOT NULL,
	read_at     INTEGER NOT NULL,
	follows     INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(participant, channel_id, root_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_chat_read_channel ON chat_read(channel_id);

CREATE VIRTUAL TABLE chat_posts_fts USING fts5(
	body, content='chat_posts', content_rowid='n',
	tokenize='unicode61 remove_diacritics 2');
CREATE TRIGGER chat_posts_fts_ai AFTER INSERT ON chat_posts BEGIN
	INSERT INTO chat_posts_fts(rowid, body) VALUES (new.n, new.body);
END;
CREATE TRIGGER chat_posts_fts_ad AFTER DELETE ON chat_posts BEGIN
	INSERT INTO chat_posts_fts(chat_posts_fts, rowid, body) VALUES ('delete', old.n, old.body);
END;
CREATE TRIGGER chat_posts_fts_au AFTER UPDATE OF body ON chat_posts BEGIN
	INSERT INTO chat_posts_fts(chat_posts_fts, rowid, body) VALUES ('delete', old.n, old.body);
	INSERT INTO chat_posts_fts(rowid, body) VALUES (new.n, new.body);
END;
UPDATE schema_version SET version = 356;`)
	if err != nil {
		return err
	}
	return tx.Commit()
}
