package db

import (
	"database/sql"
	"fmt"
)

// migrateV400toV401 adds git_programs: the hooks and filters that repositories name, which of them the
// operator allowed, and which wait (git_programs.go). The table stands alone; to go back, drop it.
func migrateV400toV401(d *sql.DB) error {
	const about = "migrate v400→v401 (git programs)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		// allowed_at 0 is one that waits. refused says why one can't be allowed: 'too_long' or 'binary'.
		`CREATE TABLE IF NOT EXISTS git_programs (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			repo         TEXT NOT NULL,
			kind         TEXT NOT NULL,
			name         TEXT NOT NULL,
			fingerprint  TEXT NOT NULL,
			origin       TEXT NOT NULL,
			file         TEXT NOT NULL,
			refused      TEXT NOT NULL CHECK (refused IN ('', 'too_long', 'binary')),
			found_at     INTEGER NOT NULL,
			seen_at      INTEGER NOT NULL,
			allowed_at   INTEGER NOT NULL DEFAULT 0,
			content      BLOB NOT NULL, -- last, so that a check doesn't read past them
			file_content BLOB NOT NULL,
			CHECK (refused = '' OR allowed_at = 0),
			UNIQUE (repo, kind, name, fingerprint)
		) STRICT`,
		`UPDATE schema_version SET version = 401`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	return tx.Commit()
}
