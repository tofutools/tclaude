package agent

import (
	"testing"
	"time"
)

func TestParseWhen(t *testing.T) {
	zone := time.FixedZone("somewhere", 2*3600)
	now := time.Date(2026, 12, 26, 13, 30, 0, 0, zone)
	for in, want := range map[string]time.Time{
		"2026-12-24":           time.Date(2026, 12, 24, 0, 0, 0, 0, zone),
		"2026-12-24T09:05":     time.Date(2026, 12, 24, 9, 5, 0, 0, zone),
		"2026-12-24 09:05":     time.Date(2026, 12, 24, 9, 5, 0, 0, zone),
		"2026-12-24T09:05:00Z": time.Date(2026, 12, 24, 9, 5, 0, 0, time.UTC),
		"09:05":                time.Date(2026, 12, 26, 9, 5, 0, 0, zone),
		"2h":                   now.Add(-2 * time.Hour),
		"3d":                   now.Add(-72 * time.Hour),
	} {
		if got, err := parseWhen(in, now); err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "yesterday", "0d", "-2h", "26/12"} {
		if got, err := parseWhen(in, now); err == nil {
			t.Errorf("%q: %v, want an error", in, got)
		}
	}
}

func TestParseUntil(t *testing.T) {
	zone := time.FixedZone("somewhere", 2*3600)
	now := time.Date(2026, 12, 31, 13, 30, 0, 0, zone)
	for in, want := range map[string]time.Time{
		"14:00":            time.Date(2026, 12, 31, 14, 0, 0, 0, zone),
		"08:00":            time.Date(2027, 1, 1, 8, 0, 0, 0, zone),
		"tomorrow":         time.Date(2027, 1, 1, 8, 0, 0, 0, zone),
		"2027-02-01T09:00": time.Date(2027, 2, 1, 9, 0, 0, 0, zone),
	} {
		if got, err := parseUntil(in, now); err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "2026-12-30", "4h", "soon"} {
		if got, err := parseUntil(in, now); err == nil {
			t.Errorf("%q: %v, want an error", in, got)
		}
	}
}
