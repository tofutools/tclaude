package db

import (
	"database/sql"
	"fmt"
)

// migrateV406toV407 adds cumulative token and call counters (input_tokens,
// output_tokens, calls) to session_cost_daily so harnesses that report token
// counts (starting with pi) can surface tokens in costs and budget on tokens
// in usage rules even when a provider's price catalog is wrong.
func migrateV406toV407(d *sql.DB) error {
	const about = "migrate v406→v407 (session_cost_daily tokens)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()

	haveTable, err := txTableExists(tx, "session_cost_daily")
	if err != nil {
		return fmt.Errorf("%s: probe session_cost_daily: %w", about, err)
	}
	if haveTable {
		for _, col := range []string{"input_tokens", "output_tokens", "calls", "cache_read_tokens", "cache_write_tokens"} {
			var have int
			if err := tx.QueryRow(
				`SELECT COUNT(*) FROM pragma_table_info('session_cost_daily') WHERE name = ?`, col,
			).Scan(&have); err != nil {
				return fmt.Errorf("%s: probe %s: %w", about, col, err)
			}
			if have == 0 {
				if _, err := tx.Exec(
					`ALTER TABLE session_cost_daily ADD COLUMN ` + col + ` INTEGER NOT NULL DEFAULT 0`,
				); err != nil {
					return fmt.Errorf("%s: add %s: %w", about, col, err)
				}
			}
		}

		haveOpening, err := txTableExists(tx, "cost_opening_meta")
		if err != nil {
			return fmt.Errorf("%s: probe cost_opening_meta: %w", about, err)
		}
		if haveOpening {
			if _, err := tx.Exec(`
				DROP TRIGGER IF EXISTS cost_opening_stale_update;
				CREATE TRIGGER cost_opening_stale_update AFTER UPDATE ON session_cost_daily
				WHEN (OLD.day < (SELECT day FROM cost_opening_meta) OR NEW.day < (SELECT day FROM cost_opening_meta))
				 AND (OLD.session_id IS NOT NEW.session_id OR OLD.conv_id IS NOT NEW.conv_id OR OLD.day IS NOT NEW.day
				  OR OLD.cost_usd IS NOT NEW.cost_usd OR OLD.virtual_cost_usd IS NOT NEW.virtual_cost_usd
				  OR OLD.input_tokens IS NOT NEW.input_tokens OR OLD.output_tokens IS NOT NEW.output_tokens OR OLD.calls IS NOT NEW.calls
				  OR OLD.cache_read_tokens IS NOT NEW.cache_read_tokens OR OLD.cache_write_tokens IS NOT NEW.cache_write_tokens
				  OR OLD.updated_at IS NOT NEW.updated_at OR OLD.model IS NOT NEW.model OR OLD.harness IS NOT NEW.harness)
				BEGIN UPDATE cost_opening_meta SET stale = 1; END;
				UPDATE cost_opening_meta SET stale = 1;`); err != nil {
				return fmt.Errorf("%s: update cost_opening trigger: %w", about, err)
			}
		}
	}

	if _, err := tx.Exec(`UPDATE schema_version SET version = 407`); err != nil {
		return fmt.Errorf("%s: version: %w", about, err)
	}
	return tx.Commit()
}
