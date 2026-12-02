package db

import (
	"database/sql"
	"fmt"
)

// migrateV347toV348 adds wheels of context (tk_823d8671): named lists of
// entries a draw picks one from, used as a reminder rotation for cron jobs
// and triggers and as an agent's own memory.
//
//   - wheels: a wheel is a group resource (linked to at most one group) and
//     may be owned by one agent. Retiring the owner deletes its wheels (the
//     daemon's cascade, which keeps a wheel still in use); a hard delete of
//     the agent row only hands them to the operator, so a wheel a cron job
//     draws from is never dropped behind the in-use check. revision is the CAS token, bumped on every
//     change; bag_epoch is bumped only by changes that make the per-recipient
//     bags unfair to keep (a weight change, a removal, a mode change).
//   - wheel_entries: weight 0..100; 0 parks an entry.
//   - wheel_cursors: a recipient's shuffle bag and the entry it last drew,
//     per (wheel, recipient agent). seen_entry_id is the newest entry the bag
//     already accounts for, so an appended entry is shuffled into it.
//   - wheel_draws: one row per draw, with the entry text as drawn, so a log
//     still reads after the entry changes or goes.
func migrateV347toV348(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v347→v348 (wheels): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS wheels (
			id          TEXT PRIMARY KEY,
			name        TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 100),
			description TEXT NOT NULL DEFAULT '' CHECK(length(description) <= 2000),
			owner_agent TEXT REFERENCES agents(agent_id) ON DELETE SET NULL,
			group_id    INTEGER REFERENCES agent_groups(id) ON DELETE SET NULL,
			mode        TEXT NOT NULL DEFAULT 'weighted' CHECK(mode IN ('weighted', 'bag')),
			no_repeat   INTEGER NOT NULL DEFAULT 0,
			enabled     INTEGER NOT NULL DEFAULT 1,
			revision    INTEGER NOT NULL DEFAULT 1,
			bag_epoch   INTEGER NOT NULL DEFAULT 1,
			created_at  INTEGER NOT NULL,
			updated_at  INTEGER NOT NULL,
			updated_by  TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE UNIQUE INDEX IF NOT EXISTS idx_wheels_owner_name ON wheels(COALESCE(owner_agent, ''), name);
		CREATE INDEX IF NOT EXISTS idx_wheels_group ON wheels(group_id);
		CREATE TABLE IF NOT EXISTS wheel_entries (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			wheel_id   TEXT NOT NULL REFERENCES wheels(id) ON DELETE CASCADE,
			position   INTEGER NOT NULL,
			text       TEXT NOT NULL CHECK(length(text) BETWEEN 1 AND 16000),
			subject    TEXT NOT NULL DEFAULT '' CHECK(length(subject) <= 200),
			weight     INTEGER NOT NULL DEFAULT 50 CHECK(weight BETWEEN 0 AND 100),
			created_at INTEGER NOT NULL
		) STRICT;
		CREATE INDEX IF NOT EXISTS idx_wheel_entries_wheel ON wheel_entries(wheel_id, position);
		CREATE TABLE IF NOT EXISTS wheel_cursors (
			wheel_id      TEXT NOT NULL REFERENCES wheels(id) ON DELETE CASCADE,
			recipient     TEXT NOT NULL,
			bag_epoch     INTEGER NOT NULL,
			seen_entry_id INTEGER NOT NULL DEFAULT 0,
			bag_json      TEXT NOT NULL DEFAULT '[]',
			last_entry_id INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wheel_id, recipient)
		) STRICT;
		CREATE TABLE IF NOT EXISTS wheel_draws (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			wheel_id   TEXT NOT NULL,
			wheel_name TEXT NOT NULL,
			entry_id   INTEGER NOT NULL,
			entry_text TEXT NOT NULL,
			subject    TEXT NOT NULL DEFAULT '',
			revision   INTEGER NOT NULL,
			recipient  TEXT NOT NULL DEFAULT '',
			source     TEXT NOT NULL CHECK(source IN ('cron', 'trigger', 'manual')),
			source_id  TEXT NOT NULL DEFAULT '',
			message_id INTEGER,
			drawn_at   INTEGER NOT NULL
		) STRICT;
		CREATE INDEX IF NOT EXISTS idx_wheel_draws_wheel ON wheel_draws(wheel_id, id);
		CREATE INDEX IF NOT EXISTS idx_wheel_draws_message ON wheel_draws(message_id);
		CREATE INDEX IF NOT EXISTS idx_wheel_draws_source ON wheel_draws(source, source_id);
	`); err != nil {
		return fmt.Errorf("migrate v347→v348 (create wheel tables): %w", err)
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 348`); err != nil {
		return fmt.Errorf("migrate v347→v348 (version): %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v347→v348 (commit): %w", err)
	}
	return nil
}
