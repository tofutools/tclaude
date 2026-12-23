package statusbar

import (
	"encoding/json"
	"log/slog"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// --- which rate limits are news ---
//
// Claude Code keeps the rate_limits of its own last API response and sends
// them again every time its status line re-runs: a resize or a mode switch in
// an idle session is enough. Published as they arrive, those old numbers
// overwrite what a busier session reported since. So a render's limits are
// published only when its session has heard from Anthropic since the last
// reading taken from it, which cost.total_api_duration_ms shows: it grows with
// every response and with nothing else.
//
// The last reading taken is
//
//   - the session's stored statusline payload, for a render that owns its
//     session row. It is written after the limits are published, is withheld
//     when publishing failed, and is left alone by renders without rate_limits
//     (a resumed session's, until its first response);
//   - a usageReading keyed by conversation, for a render with no row: Claude
//     Code started outside tclaude, or nested in an agent's pane.

// usageReading is the part of a statusline payload that identifies a reading.
// It decodes from a full payload as well as from its own encoding.
type usageReading struct {
	SessionID  string      `json:"session_id"`
	RateLimits *RateLimits `json:"rate_limits"`
	Cost       struct {
		TotalAPIDurationMs *float64 `json:"total_api_duration_ms"`
	} `json:"cost"`
}

func readingOf(input StatusLineInput) usageReading {
	r := usageReading{SessionID: input.SessionID, RateLimits: input.RateLimits}
	r.Cost.TotalAPIDurationMs = input.Cost.TotalAPIDurationMs
	return r
}

// parseUsageReading returns nil for anything that holds no reading.
func parseUsageReading(raw string) *usageReading {
	var r usageReading
	if raw == "" || json.Unmarshal([]byte(raw), &r) != nil || r.RateLimits == nil {
		return nil
	}
	return &r
}

// isNewSince reports whether r came from a later API response than prev, the
// last reading taken from the same session.
func (r usageReading) isNewSince(prev *usageReading) bool {
	// Without the API time (older Claude Code) a resend cannot be told from a
	// response that left the percentages alone. Take it: a repeated old number
	// is corrected by the next response, a lost one is not.
	if prev == nil || r.Cost.TotalAPIDurationMs == nil {
		return true
	}
	if r.RateLimits.differFrom(prev.RateLimits) {
		return true
	}
	// The API time belongs to a conversation. After /clear or an in-pane
	// /resume it can change without a response, so only the limits count.
	if r.SessionID != prev.SessionID {
		return false
	}
	return prev.Cost.TotalAPIDurationMs == nil ||
		*r.Cost.TotalAPIDurationMs != *prev.Cost.TotalAPIDurationMs
}

// differFrom reports whether rl says something prev did not. A window that is
// merely gone says nothing.
func (rl *RateLimits) differFrom(prev *RateLimits) bool {
	differs := func(now, before *RateLimitBucket) bool {
		return now != nil && (before == nil || *now != *before)
	}
	return differs(rl.FiveHour, prev.FiveHour) ||
		differs(rl.SevenDay, prev.SevenDay) ||
		differs(rl.SevenDaySonnet, prev.SevenDaySonnet)
}

// publishOwnedUsage publishes the limits of a render that owns sessionID's
// row, if they are news. False means the reading is still owed: the caller
// must not store the payload, which would mark it as taken.
func publishOwnedUsage(input StatusLineInput, sessionID string) (ok bool) {
	if input.RateLimits == nil {
		return true
	}
	raw, err := db.GetStatuslineSnapshot(sessionID)
	if err != nil {
		slog.Warn("status-bar: failed to read the last usage reading", "error", err, "module", "hooks")
		return false
	}
	if !readingOf(input).isNewSince(parseUsageReading(raw)) {
		return true
	}
	return updateUsageCacheFromRender(input)
}

// publishUnownedUsage is publishOwnedUsage for a direct render with no session
// row. envSessionID is the session its environment names, if any.
func publishUnownedUsage(input StatusLineInput, envSessionID string) {
	if input.RateLimits == nil {
		return
	}
	if input.SessionID == "" {
		// Nothing to remember a reading by.
		updateUsageCacheFromRender(input)
		return
	}
	key := "usage_reading:" + input.SessionID
	var stored string
	row, err := db.LoadGitCache(key)
	if err == nil && row != nil {
		stored = string(row.Data)
	}
	prev := parseUsageReading(stored)
	if err == nil && prev == nil && envSessionID != "" {
		// Possibly the pane's own session, just after /clear and before its
		// row learned the new conversation: still resending the row's reading.
		var raw string
		raw, err = db.GetStatuslineSnapshot(envSessionID)
		prev = parseUsageReading(raw)
	}
	if err != nil {
		slog.Warn("status-bar: failed to read the last usage reading", "error", err, "module", "hooks")
		return
	}
	reading := readingOf(input)
	if reading.isNewSince(prev) && !updateUsageCacheFromRender(input) {
		return
	}
	data, err := json.Marshal(reading)
	if err != nil || string(data) == stored {
		return
	}
	// git_cache is the shared key/value cache; other keys carry prefixes too.
	if err := db.SaveGitCache(key, data, time.Now()); err != nil {
		slog.Warn("status-bar: failed to save the usage reading", "error", err, "module", "hooks")
	}
}
