package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// usageResetMaxAge is how long after a reset it still fires: a night asleep, not a week off.
	usageResetMaxAge = 24 * time.Hour
	// usageResetSame is how far apart two readings may say one reset is.
	usageResetSame = 5 * time.Minute
)

// UsageReset is a usage limit whose reported reset time has passed.
type UsageReset struct {
	Window   string // "<provider>:<window>", as in SubscriptionUsageWindowSpecs
	ResetsAt time.Time
	Percent  float64 // the most that was used of it before
}

// splitUsageWindow is a limit's provider and window; ok is false for anything else.
func splitUsageWindow(spec string) (provider, window string, ok bool) {
	provider, window, ok = strings.Cut(spec, ":")
	return provider, window, ok && provider != "" && window != "" && !strings.ContainsAny(spec, " \t\r\n")
}

// RecordPassedUsageResets finds the limits whose reset time has passed since the last look, marks
// each as handled and, when a rule is there for it, stores a trigger event. The clock alone tells:
// once a limit is used up no new readings come.
//
// Only the newest passed reset of a limit counts, so a time switched off brings no row of them, and
// none older than usageResetMaxAge. A reset time counts only if the last reading before it that has
// a reset time still named it: a window that is not in use moves on with each reading, and a provider may move one.
func RecordPassedUsageResets(now time.Time) ([]UsageReset, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	now = now.UTC()
	handled := map[string]time.Time{}
	type mark struct {
		window string
		at     dbTimestamp
	}
	marks, err := queryRows(d, func(r rowScanner) (m mark, err error) { return m, r.Scan(&m.window, &m.at) },
		`SELECT usage_window, resets_at FROM usage_resets_passed`)
	if err != nil {
		return nil, fmt.Errorf("read handled usage resets: %w", err)
	}
	for _, m := range marks {
		handled[m.window] = m.at.Time()
	}
	passed, err := queryRows(d, func(r rowScanner) (m mark, err error) { return m, r.Scan(&m.window, &m.at) },
		`SELECT s.provider || ':' || w.window_name, MAX(w.resets_at)
		FROM subscription_usage_windows w JOIN subscription_usage_samples s ON s.id = w.sample_id
		WHERE w.resets_at > ? AND w.resets_at <= ? AND w.observed_at < w.resets_at AND w.excluded = 0
		GROUP BY 1 ORDER BY 1`, dbTime(now.Add(-usageResetMaxAge)), dbTime(now))
	if err != nil {
		return nil, fmt.Errorf("read passed usage resets: %w", err)
	}
	var out []UsageReset
	for _, m := range passed {
		at := m.at.Time()
		if last, ok := handled[m.window]; ok && !at.After(last.Add(usageResetSame)) {
			continue
		}
		reset, ok, err := usageResetHeld(d, m.window, at)
		if err != nil {
			return out, err
		}
		if !ok {
			continue
		}
		if err := recordUsageReset(d, reset, now); err != nil {
			return out, err
		}
		out = append(out, reset)
	}
	return out, nil
}

// usageResetHeld says whether the last reading of window before at still named at, and how full it was.
func usageResetHeld(d *sql.DB, spec string, at time.Time) (UsageReset, bool, error) {
	provider, window, ok := splitUsageWindow(spec)
	if !ok {
		return UsageReset{}, false, nil
	}
	var named dbTimestamp
	err := d.QueryRow(`SELECT w.resets_at FROM subscription_usage_samples s
		JOIN subscription_usage_windows w ON w.sample_id = s.id AND w.window_name = ?
		WHERE s.provider = ? AND s.sampled_at <= ? AND w.observed_at < ? AND w.resets_at IS NOT NULL AND w.excluded = 0
		ORDER BY s.sampled_at DESC LIMIT 1`, window, provider, dbTime(at), dbTime(at)).Scan(&named)
	if errors.Is(err, sql.ErrNoRows) {
		return UsageReset{}, false, nil
	}
	if err != nil {
		return UsageReset{}, false, fmt.Errorf("read usage reset of %s: %w", spec, err)
	}
	if named.Time().Sub(at).Abs() > usageResetSame {
		return UsageReset{}, false, nil
	}
	reset := UsageReset{Window: spec, ResetsAt: at}
	err = d.QueryRow(`SELECT COALESCE(MAX(w.used_percent), 0) FROM subscription_usage_windows w
		JOIN subscription_usage_samples s ON s.id = w.sample_id
		WHERE w.resets_at BETWEEN ? AND ? AND w.observed_at < ? AND w.excluded = 0 AND w.window_name = ? AND s.provider = ?`,
		dbTime(at.Add(-usageResetSame)), dbTime(at.Add(usageResetSame)), dbTime(at), window, provider).Scan(&reset.Percent)
	if err != nil {
		return UsageReset{}, false, fmt.Errorf("read usage before the reset of %s: %w", spec, err)
	}
	return reset, true, nil
}

func recordUsageReset(d *sql.DB, reset UsageReset, now time.Time) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO usage_resets_passed(usage_window, resets_at, handled_at) VALUES(?,?,?)
		ON CONFLICT(usage_window) DO UPDATE SET resets_at=excluded.resets_at, handled_at=excluded.handled_at`,
		reset.Window, dbTime(reset.ResetsAt), dbTime(now)); err != nil {
		return fmt.Errorf("mark usage reset of %s: %w", reset.Window, err)
	}
	// It happened when it reset, so a rule made after that does not fire for it.
	if _, err := tx.Exec(`INSERT INTO trigger_pr_events
		(source, event_ref, usage_window, usage_percent, usage_resets_at, occurred_at, updated_at, status)
		SELECT ?,?,?,?,?,?,?,? WHERE EXISTS (SELECT 1 FROM trigger_rules WHERE enabled=1 AND source=?)
		ON CONFLICT(event_ref) DO NOTHING`,
		TriggerSourceUsageReset, fmt.Sprintf("%s:%s:%d", TriggerSourceUsageReset, reset.Window, reset.ResetsAt.Unix()),
		reset.Window, reset.Percent, dbTime(reset.ResetsAt), dbTime(reset.ResetsAt), dbTime(now), TriggerEventPending,
		TriggerSourceUsageReset); err != nil {
		return fmt.Errorf("store usage reset of %s: %w", reset.Window, err)
	}
	return tx.Commit()
}
