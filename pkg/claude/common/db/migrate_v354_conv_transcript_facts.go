package db

import (
	"database/sql"
	"fmt"
)

// migrateV353toV354 adds conv_transcript_facts and
// held_context_reinjections.turn_seen_at, so hook handling never reads a
// transcript.
//
// conv_transcript_facts holds what the transcript follower learned from a
// conversation's transcript that a hook needs: its lineage (the in-process
// continuation marker, a background-copy derived-from record, the
// agent-name record), where the last compact boundary starts, and how far
// the follower has folded. A hook reads these instead of the file; a fact
// the follower has not recorded yet is absent until it does.
//
// turn_seen_at marks a held compaction whose main thread has reached a turn
// event while the follower had not yet folded far enough to tell whose
// compaction it was. The follower settles it once it has.
func migrateV353toV354(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v353→v354 (transcript facts): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS conv_transcript_facts (
		conv_id                 TEXT PRIMARY KEY,
		continues_from          TEXT NOT NULL DEFAULT '',
		derived_from            TEXT NOT NULL DEFAULT '',
		derived_background      INTEGER NOT NULL DEFAULT 0 CHECK(derived_background IN (0, 1)),
		agent_name              TEXT NOT NULL DEFAULT '',
		compact_boundary_offset INTEGER NOT NULL DEFAULT -1,
		folded_offset           INTEGER NOT NULL DEFAULT 0,
		last_record_at          INTEGER NOT NULL DEFAULT 0,
		updated_at              INTEGER NOT NULL DEFAULT 0
	) STRICT`); err != nil {
		return fmt.Errorf("migrate v353→v354 (create conv_transcript_facts): %w", err)
	}
	// held_context_reinjections gains a timestamp column, and timestamp
	// tables are STRICT, so rebuild it as one. Its rows are short-lived
	// holds; they are copied over.
	var haveTable int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'held_context_reinjections'`).Scan(&haveTable); err != nil {
		return fmt.Errorf("migrate v353→v354 (probe holds): %w", err)
	}
	if haveTable > 0 {
		for _, stmt := range []string{
			`CREATE TABLE held_context_reinjections_v354 (
		session_id        TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
		conv_id           TEXT NOT NULL,
		transcript_offset INTEGER NOT NULL,
		turn_seen_at      INTEGER NOT NULL DEFAULT 0
	) STRICT`,
			`INSERT INTO held_context_reinjections_v354 (session_id, conv_id, transcript_offset)
		SELECT session_id, conv_id, transcript_offset FROM held_context_reinjections`,
			`DROP TABLE held_context_reinjections`,
			`ALTER TABLE held_context_reinjections_v354 RENAME TO held_context_reinjections`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("migrate v353→v354 (rebuild held_context_reinjections): %w", err)
			}
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 354`); err != nil {
		return fmt.Errorf("migrate v353→v354 (version): %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v353→v354 (commit): %w", err)
	}
	return nil
}
