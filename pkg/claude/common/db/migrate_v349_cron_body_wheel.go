package db

import "database/sql"

// migrateV348toV349 lets a cron job send a message drawn from a wheel of
// context (tk_decec661): agent_cron_jobs.body_wheel_id names the wheel, ''
// for a fixed body. With a wheel set, the job's body is an optional prefix.
func migrateV348toV349(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// A sparse database with no cron subsystem has nothing to change.
	var hasCronJobs int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='agent_cron_jobs')`).Scan(&hasCronJobs); err != nil {
		return err
	}
	stmts := []string{`UPDATE schema_version SET version = 349`}
	if hasCronJobs != 0 {
		stmts = append([]string{`ALTER TABLE agent_cron_jobs ADD COLUMN body_wheel_id TEXT NOT NULL DEFAULT ''`}, stmts...)
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
