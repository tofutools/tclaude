package agentwire

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// How the time of a mute is written. The dashboard reads the same words (chat-tab-mute-time.js);
// testdata/mute_times.json holds both to it.

var (
	muteLength = regexp.MustCompile(`^(?:([0-9]{1,4})w)?(?:([0-9]{1,4})d)?(?:([0-9]{1,4})h)?(?:([0-9]{1,4})m)?$`)
	muteClock  = regexp.MustCompile(`^(tomorrow ?)?(?:([01]?[0-9]|2[0-3]):([0-5][0-9]))?$`)
	muteUnits  = [...]time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute}
)

// MuteLength reads for how long: 20m, 3h45m, 3h 45m, 2d or 1w.
func MuteLength(words string) (length time.Duration, ok bool) {
	m := muteLength.FindStringSubmatch(strings.ToLower(strings.Join(strings.Fields(words), "")))
	if m == nil {
		return 0, false
	}
	for i, unit := range muteUnits {
		n, _ := strconv.Atoi(m[i+1]) // "" is 0
		length += time.Duration(n) * unit
	}
	return length, length > 0
}

// MuteClock reads a time of day: 16:30 is the next time it is that, and tomorrow alone is 08:00.
func MuteClock(words string, now time.Time) (at time.Time, ok bool) {
	m := muteClock.FindStringSubmatch(strings.ToLower(strings.Join(strings.Fields(words), " ")))
	if m == nil || m[0] == "" {
		return at, false
	}
	hour, minute, day := 8, 0, now.Day()
	if m[2] != "" {
		hour, _ = strconv.Atoi(m[2])
		minute, _ = strconv.Atoi(m[3])
	}
	on := func(day int) time.Time {
		return time.Date(now.Year(), now.Month(), day, hour, minute, 0, 0, now.Location())
	}
	if m[1] != "" || !on(day).After(now) {
		day++
	}
	return on(day), true
}
