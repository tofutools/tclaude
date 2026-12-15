package db

import (
	"database/sql"
	"fmt"
)

// migrateV350toV351 adds sessions.forks_json: the parent session's ledger of
// Claude Code forks (background sessions /fork copied its conversation into).
// See ForkSet in forks.go.
//
// TEXT NOT NULL DEFAULT '', where '' is an empty ledger, which is right for
// every existing row. Additive and probe-guarded in one transaction, so a
// half-applied run converges on re-run.
func migrateV350toV351(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v350→v351 (forks): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var haveTable int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sessions'`,
	).Scan(&haveTable); err != nil {
		return fmt.Errorf("migrate v350→v351 (probe sessions): %w", err)
	}
	if haveTable > 0 {
		var haveColumn int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name = 'forks_json'`,
		).Scan(&haveColumn); err != nil {
			return fmt.Errorf("migrate v350→v351 (probe sessions.forks_json): %w", err)
		}
		if haveColumn == 0 {
			if _, err := tx.Exec(
				`ALTER TABLE sessions ADD COLUMN forks_json TEXT NOT NULL DEFAULT ''`,
			); err != nil {
				return fmt.Errorf("migrate v350→v351 (add sessions.forks_json): %w", err)
			}
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 351`); err != nil {
		return fmt.Errorf("migrate v350→v351 (version): %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v350→v351 (commit): %w", err)
	}
	return nil
}
