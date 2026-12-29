package db

import (
	"database/sql"
	"fmt"
)

// migrateV403toV404 adds the record of the worktrees that the daemon made, and
// of the agent that each was made for (worktrees_made.go). To go back, drop the
// table.
func migrateV403toV404(d *sql.DB) error {
	const about = "migrate v403→v404 (worktrees made)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS worktrees_made (
			path     TEXT PRIMARY KEY,
			repo     TEXT NOT NULL,
			branch   TEXT NOT NULL,
			inode    INTEGER NOT NULL,
			made_by  TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT '',
			made_at  INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX IF NOT EXISTS idx_worktrees_made_agent ON worktrees_made(agent_id)`,
		`UPDATE schema_version SET version = 404`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	return tx.Commit()
}
