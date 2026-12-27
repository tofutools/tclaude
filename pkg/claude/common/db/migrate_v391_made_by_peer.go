package db

import (
	"database/sql"
	"fmt"
)

// migrateV390toV391 keeps with each schedule, trigger, standing order, process run and staged
// deployment the linked machine that set it up here, or changed it or switched it on, and with a
// launch that isn't enrolled yet the machine that asked for it. When the trust in that machine
// ends, what it set up is paused (pausePeerSetupsTx). A row from before names none, and says that
// it is from before: whose those are can no longer be told. A trigger also gets the reason it is
// off, as the others have.
func migrateV390toV391(d *sql.DB) error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("migrate v390→v391 (made by peer): begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range []struct{ table, column string }{
		{"agent_cron_jobs", "made_by_peer"}, {"agent_cron_jobs", "made_by_act"},
		{"trigger_rules", "made_by_peer"}, {"trigger_rules", "made_by_act"}, {"trigger_rules", "disabled_reason"},
		{"agent_standing_orders", "made_by_peer"}, {"agent_standing_orders", "made_by_act"},
		{"process_runs", "made_by_peer"}, {"process_runs", "made_by_act"},
		{"group_wave_choreography", "made_by_peer"},
		{"pending_spawns", "made_by_peer"},
	} {
		// A partial database that is healed may lack some of the tables.
		ok, err := txTableExists(tx, c.table)
		if err != nil {
			return fmt.Errorf("migrate v390→v391 (made by peer): %w", err)
		}
		if !ok {
			continue
		}
		if err := addColumnIfMissing(tx, c.table, c.column,
			`ALTER TABLE `+c.table+` ADD COLUMN `+c.column+` TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("migrate v390→v391 (made by peer): %w", err)
		}
	}
	for _, table := range []string{"agent_cron_jobs", "trigger_rules", "agent_standing_orders", "process_runs"} {
		if ok, err := txTableExists(tx, table); err != nil {
			return fmt.Errorf("migrate v390→v391 (made by peer): %w", err)
		} else if !ok {
			continue
		}
		if _, err := tx.Exec(`UPDATE ` + table + ` SET made_by_act = 'before' WHERE made_by_peer = '' AND made_by_act = ''`); err != nil {
			return fmt.Errorf("migrate v390→v391 (made by peer): %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 391`); err != nil {
		return fmt.Errorf("migrate v390→v391 (made by peer): version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate v390→v391 (made by peer): commit: %w", err)
	}
	return nil
}
