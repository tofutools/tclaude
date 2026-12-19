package db

import (
	"database/sql"
	"fmt"
)

// migrateV351toV352 adds subscription_usage_ignored_resets: detected quota
// resets the operator marked as false. A provider sometimes reports a reset
// that never happened (a declared resets_at that passes while usage carries
// on), and the dashboard then splits the window and restarts the prediction
// from a fake baseline. An ignored reset is keyed by the observation it was
// detected at, but matched by time range (see IgnoredSubscriptionUsageResets),
// so the mark survives a newer in-bucket observation replacing that row.
// Pruned with the history it refers to.
func migrateV351toV352(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v351→v352 (ignored resets): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS subscription_usage_ignored_resets (
		provider    TEXT NOT NULL,
		window_name TEXT NOT NULL,
		reset_at    INTEGER NOT NULL,
		created_at  INTEGER NOT NULL,
		PRIMARY KEY (provider, window_name, reset_at)
	) STRICT`); err != nil {
		return fmt.Errorf("migrate v351→v352 (create ignored resets): %w", err)
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 352`); err != nil {
		return fmt.Errorf("migrate v351→v352 (version): %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v351→v352 (commit): %w", err)
	}
	return nil
}
