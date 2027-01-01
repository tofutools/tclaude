package agentd

import (
	"log/slog"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// Vibe saves a turn's tokens just after the turn's last hook, so a hook can
// only report the turns before (session.VibeSpend at a prompt and at the
// session's end). What the last turn used is noticed here, where a session row
// is read, as for Gemini. The file read is about 1 KB, whatever the
// conversation's length.

const vibeUsageRefreshInterval = 2 * time.Second

type vibeUsageSeen struct {
	convID string
	at     time.Time
	usage  harness.VibeUsage
}

var vibeUsageRefresh struct {
	sync.Mutex
	sessions map[string]vibeUsageSeen
}

// refreshVibeUsageOnRead brings one live Vibe session's tokens and estimated
// cost up to date. A no-op for every other harness.
func refreshVibeUsageOnRead(sess *db.SessionRow, alive bool) {
	if sess == nil || !alive || sess.Harness != harness.VibeName || sess.ID == "" || sess.ConvID == "" {
		return
	}
	now := time.Now()
	vibeUsageRefresh.Lock()
	seen := vibeUsageRefresh.sessions[sess.ID]
	if seen.convID != sess.ConvID {
		seen = vibeUsageSeen{convID: sess.ConvID}
	}
	if now.Sub(seen.at) < vibeUsageRefreshInterval {
		vibeUsageRefresh.Unlock()
		return
	}
	seen.at = now
	if vibeUsageRefresh.sessions == nil {
		vibeUsageRefresh.sessions = map[string]vibeUsageSeen{}
	}
	for id, other := range vibeUsageRefresh.sessions {
		if now.Sub(other.at) > time.Hour {
			delete(vibeUsageRefresh.sessions, id)
		}
	}
	vibeUsageRefresh.sessions[sess.ID] = seen
	vibeUsageRefresh.Unlock()

	usage, err := harness.ReadVibeUsage(sess.ConvID)
	if err != nil {
		slog.Debug("vibe-usage: cannot read the session's total", "session_id", sess.ID, "error", err, "module", "agentd")
		return
	}
	if usage == seen.usage {
		return
	}
	// The row may be older than a /clear in the pane: the total belongs to
	// the conversation it was read from, never to the next one.
	if current, err := db.LoadSession(sess.ID); err != nil || current == nil || current.ConvID != sess.ConvID {
		return
	}
	if err := db.UpdateSessionSpend(sess.ID, session.VibeSpend(usage)); err != nil {
		slog.Warn("vibe-usage: failed to persist the total", "session_id", sess.ID, "error", err, "module", "agentd")
		return
	}
	seen.usage = usage
	vibeUsageRefresh.Lock()
	vibeUsageRefresh.sessions[sess.ID] = seen
	vibeUsageRefresh.Unlock()
}
