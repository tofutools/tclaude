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
	cfg, _ := config.Load()
	return cfg.NoticeGap()
}

var (
	noticeWakesMu sync.Mutex
	// noticeWakes are the queues that are drained again soon, and whether urgently.
	noticeWakes = map[string]bool{}
)

// wakeQueueLater drains the queue again after d. While the last notice is still not
// taken that is only a look into the database, unless something that does not wait
// for it (urgent) is in the queue. Whatever else waits (for a retry, for a standing
// order's turn, for the end of a dialog, or since the daemon stopped) is not hurried: the
// reaper drains the queues of every live session twice a minute.
func wakeQueueLater(convID, label string, d time.Duration, urgent bool) {
	noticeWakesMu.Lock()
	defer noticeWakesMu.Unlock()
	if before, armed := noticeWakes[label]; armed {
		noticeWakes[label] = before || urgent
		return
	}
	noticeWakes[label] = urgent
	noticeAfter(d, func() {
		noticeWakesMu.Lock()
		urgent := noticeWakes[label]
		delete(noticeWakes, label)
		noticeWakesMu.Unlock()
		agentID, isAgent := strings.CutPrefix(label, "agent:")
		conv := convID
		if isAgent {
			// It may have a new conversation meanwhile.
			if head, err := db.CurrentConvForAgent(agentID); err == nil && head != "" {
				conv = head
			}
		}
		if gap := noticeGap(); gap > 0 && !urgent {
			var sess *db.SessionRow
			if rows, err := db.FindSessionsByConvID(conv); err == nil && len(rows) > 0 {
				sess = rows[0]
			}
			if sess != nil && sess.Status == session.StatusExited {
				return // the reaper sees when it is back
			}
			if _, taken := noticeWaits(conv, sess, noticeNow()); taken {
				wakeQueueLater(conv, label, gap, false)
				return
			}
		}
		if isAgent {
			enqueueAgentNudge(agentID)
		} else if conv, ok := strings.CutPrefix(label, "conv:"); ok {
			enqueueConvNudge(conv)
		}
	})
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
func noticeWaits(convID string, sess *db.SessionRow, now time.Time) (any, taken bool) {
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
	if !last.TakenAt.IsZero() {
		return false, false
	}
	if sess != nil && (noticeAtRest(sess.Status) || sess.CreatedAt.After(last.SentAt)) {
		// It does nothing, or was started again since: what was not taken is lost.
		return false, false
	}
	limit := noticeUnmarkedMax
	if last.MarksConv == convID {
		limit = noticeTakenMax
	}
	return false, since < limit
}

// noticeStartMax is how long mail waits for a harness that was just started to report
// anything at all.
var noticeStartMax = 30 * time.Second

// harnessStarting: the pane is there, but what is typed into it may be lost. Each launch
// stamps CreatedAt anew, so a LastHook from before it does not count.
func harnessStarting(sess *db.SessionRow, now time.Time) bool {
	return noticeGap() > 0 && !sess.LastHook.After(sess.CreatedAt) && now.Sub(sess.CreatedAt).Abs() < noticeStartMax
}

// noticeAtRest: the agent does nothing, so whatever was sent to it is taken or lost.
func noticeAtRest(status string) bool {
	return status == session.StatusIdle || status == session.StatusMainAgentIdle || status == session.StatusError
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
		db.ReincarnationHandoffSubject, CloneHandoffSubject, launchTextSubject, managedLaunchSubject, compactionFollowUpSubject:
		return true
	}
	return false
}

func noticeStandingOrder(m *db.AgentMessage) bool {
	return strings.HasPrefix(m.Subject, "[standing-order:")
}

// lastNoticeFromOperator: the last notice tells of the operator's own message, so that
// more of theirs wait until it was taken, and are one.
func lastNoticeFromOperator(convID string) bool {
	last, err := db.LastAgentNotice(convID)
	if err != nil || last == nil || last.MessageID == 0 {
		return false
	}
	m, err := db.GetAgentMessage(last.MessageID)
	return err == nil && m != nil && noticeFromOperator(m)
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
