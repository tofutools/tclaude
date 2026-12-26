package agentd

import (
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// The gap between two notices (docs/agents-and-groups.md). Whatever the messaging
// system types or sends into an agent's session goes through it: at most one notice in
// noticeGap, and the next one only when the agent took the last. What waits meanwhile
// goes out as one summary.

const (
	// noticeTakenMax is how long a notice waits for the last one to be taken, by a
	// harness that has shown in this conversation that it marks what it takes.
	noticeTakenMax = 10 * time.Minute
	// noticeUnmarkedMax is the same for one that has not.
	noticeUnmarkedMax = time.Minute
)

// noticeNow and noticeAfter are the clock, which tests move.
var (
	noticeNow   = time.Now
	noticeAfter = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
)

// noticeGap is the least time between two notices to one agent, 0 for none.
var noticeGap = func() time.Duration {
	cfg, err := config.Load()
	if err != nil || cfg == nil || cfg.Agent == nil || cfg.Agent.NoticeGapSeconds == nil {
		return config.DefaultNoticeGapSeconds * time.Second
	}
	return max(0, time.Duration(*cfg.Agent.NoticeGapSeconds)*time.Second)
}

var (
	noticeLocksMu sync.Mutex
	noticeLocks   = map[string]*noticeLock{}
)

type noticeLock struct {
	sync.Mutex
	users int
}

// lockNotices lets one sender at a time decide and send for an agent: it has two
// queues, and the reminders.
func lockNotices(convID string) (unlock func()) {
	key := convID
	if agentID, _ := db.AgentIDForConv(convID); agentID != "" {
		key = agentID
	}
	noticeLocksMu.Lock()
	l := noticeLocks[key]
	if l == nil {
		l = &noticeLock{}
		noticeLocks[key] = l
	}
	l.users++
	noticeLocksMu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		noticeLocksMu.Lock()
		if l.users--; l.users == 0 {
			delete(noticeLocks, key)
		}
		noticeLocksMu.Unlock()
	}
}

// noticeWaits says whether the next notice has to wait: anything at all, and one that
// also waits until the last was taken. The caller holds lockNotices.
func noticeWaits(convID, status string, now time.Time) (any, taken bool) {
	gap := noticeGap()
	if gap == 0 {
		return false, false
	}
	last, err := db.LastAgentNotice(convID)
	if err != nil {
		// Rather one too many than none.
		slog.Warn("notice gap: the last notice could not be read", "conv", convID, "error", err)
		return false, false
	}
	if last == nil {
		return false, false
	}
	since := now.Sub(last.SentAt)
	if since < 0 {
		// The clock was set back.
		return false, false
	}
	if since < gap {
		return true, true
	}
	if !last.TakenAt.IsZero() || status == session.StatusIdle {
		return false, false
	}
	limit := noticeUnmarkedMax
	if last.MarksConv == convID {
		limit = noticeTakenMax
	}
	return false, since < limit
}

// noticeInOrder is what goes at once and with its own text: the agent has to have it
// before anything else.
func noticeInOrder(m *db.AgentMessage) bool {
	if m.RegularSend {
		// An agent wrote it, whatever it is called.
		return false
	}
	switch m.Subject {
	case db.StartupContextSubject, db.ReinjectedAfterCompactSubject, db.ReinjectedAfterClearSubject,
		db.ReincarnationHandoffSubject, CloneHandoffSubject, launchTextSubject, compactionFollowUpSubject:
		return true
	}
	return false
}

func noticeStandingOrder(m *db.AgentMessage) bool {
	return strings.HasPrefix(m.Subject, "[standing-order:")
}

// noticeFromOperator is what the operator says themselves, also as an answer or with
// marks on a page; not what only runs in their name.
func noticeFromOperator(m *db.AgentMessage) bool {
	if noticeStandingOrder(m) || strings.HasPrefix(m.Subject, "[taskboard]") || !db.IsOperatorAgentMessage(m.ID) {
		return false
	}
	job, err := db.AgentMessageCronJobID(m.ID)
	return err == nil && job == 0
}
