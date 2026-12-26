package agent

import (
	"fmt"
	"net/url"
	"time"
)

// parseWhen reads a time as it is typed: a day, a day with a time, a time of today, or
// how long ago ("2h", "3d").
func parseWhen(s string, now time.Time) (time.Time, error) {
	for _, layout := range []string{time.DateOnly, "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse("15:04", s); err == nil {
		return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location()), nil
	}
	if d, err := parseDurationDays(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%q is no time: write a day (2026-12-26), a day and time (2026-12-26T09:00), a time today (09:00) or how long ago (2h, 3d)", s)
}

// setWhen adds --since and --until to a request.
func setWhen(q url.Values, since, until string) error {
	for name, value := range map[string]string{"since": since, "until": until} {
		if value == "" {
			continue
		}
		t, err := parseWhen(value, time.Now())
		if err != nil {
			return fmt.Errorf("--%s: %w", name, err)
		}
		q.Set(name, t.UTC().Format(time.RFC3339Nano))
	}
	return nil
}
