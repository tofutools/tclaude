package agentd

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// unreadReminderInterval is how long an idle agent hears nothing before it is reminded
// of its unread mail. With nothing new the next reminders are rarer:
// unreadReminderSteps times that, the last step for ever (10 minutes, 30, then every 2
// hours). A new message starts again.
var unreadReminderInterval = 10 * time.Minute

var unreadReminderSteps = [...]time.Duration{1, 3, 12}

// unreadReminderSweepInterval is how often the sweep wakes to look for due
// reminders. It must be well under unreadReminderInterval so a reminder fires
// within a minute or so of becoming due (rather than up to a full interval
// late). 1 minute keeps the actual cadence close to "every 10 minutes" while
// costing one cheap SELECT per minute on a daemon that is otherwise idle.
const unreadReminderSweepInterval = 1 * time.Minute

// unreadReminderState tracks, per recipient conv, when that agent was last
// reminded about its unread mail, and how often since the last new message.
//
// In-memory (not a DB column) is a deliberate, low-risk choice: a reminder is
// best-effort UX, the map is tiny (one entry per agent with outstanding mail),
// and the worst a daemon restart can do is fire one extra reminder per agent
// — which only lands if the message is still unread AND the agent is online,
// idle and not retired. Surviving a restart precisely is not worth a schema
// migration here.
type unreadReminderState struct {
	mu         sync.Mutex
	remindedAt map[string]unreadReminded // by to_conv
	// epoch is the floor a never-yet-reminded conv's reference is clamped to:
	// the time the sweep started observing. A message delivered before this
	// process started is therefore not due until a full interval AFTER
	// startup, so a daemon restart can't re-nudge a backlog of long-delivered
	// mail on its first ticks. Zero ⇒ no floor (the tests' default).
	epoch time.Time
}

// unreadReminded is the last reminder of a recipient.
type unreadReminded struct {
	at time.Time
	// times is how often in a row, with the same newest message.
	times  int
	newest int64
}

func newUnreadReminderState() *unreadReminderState {
	return &unreadReminderState{remindedAt: map[string]unreadReminded{}}
}

func (st *unreadReminderState) setEpoch(t time.Time) {
	st.mu.Lock()
	st.epoch = t
	st.mu.Unlock()
}

// the daemon's single sweep state, shared by the goroutine and the ForTest
// entry point.
var unreadReminders = newUnreadReminderState()

// startUnreadReminderSweep spins up the unread-message reminder loop in its
// own goroutine. It ticks every unreadReminderSweepInterval, re-nudging any
// online, idle, non-retired agent that has had a delivered message sit unread
// for unreadReminderInterval. Returns when stop is closed (the daemon-wide
// quit channel) — it shares cronStop with the other housekeeping sweeps.
//
// The sweep's start time is recorded as the cadence-clock epoch: a message
// delivered before this process started is not due until a full interval
// AFTER startup, so a daemon restart never re-nudges a backlog of long-
// delivered mail on its first tick. (Messages delivered while the daemon runs
// are unaffected — their own delivery time already follows the epoch.) Unlike
// the cron scheduler, the first tick is therefore not fired immediately; one
// sweep interval later is soon enough and keeps startup uncontended.
func startUnreadReminderSweep(stop <-chan struct{}) {
	unreadReminders.setEpoch(time.Now())
	go func() {
		t := time.NewTicker(unreadReminderSweepInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-t.C:
				runUnreadReminderTick(now)
			}
		}
	}()
}

// runUnreadReminderTick is a single sweep: it lists every delivered-but-unread
// message, groups them by recipient, and for each recipient whose reminder is
// due, re-nudges the live pane — unless the agent is offline, retired, or has
// tmux input effectively blocked (a permission prompt or elicitation dialog is
// up), in which case the recipient is skipped without advancing its clock, so
// it is reconsidered next tick.
func runUnreadReminderTick(now time.Time) {
	runUnreadReminderTickWith(now, unreadReminders)
}

// reminderTargetConv returns the conv whose pane an unread message should be
// re-nudged into: the recipient agent's CURRENT head generation when the
// message is head-following (to_agent set), else the recorded to_conv. This
// keeps the reminder correct across a reincarnate/`/clear` that rotated the
// recipient's conv-id after delivery (JOH-310).
func reminderTargetConv(m *db.AgentMessage) string {
	if m.ToAgent != "" {
		if head, err := db.CurrentConvForAgent(m.ToAgent); err == nil && head != "" {
			return head
		}
	}
	return m.ToConv
}

// runUnreadReminderTickWith is the testable core: the state is passed in so a
// test can drive the cadence with a fresh clock.
func runUnreadReminderTickWith(now time.Time, st *unreadReminderState) {
	msgs, err := db.ListDeliveredUnreadAgentMessages()
	if err != nil {
		slog.Warn("unread-reminder: list failed", "error", err)
		return
	}

	// Group by recipient's LIVE conv, preserving id order (oldest first) within
	// each. We key on the agent's current head generation, not the recorded
	// to_conv (JOH-310): a head-following message delivered across a
	// reincarnate/`/clear` keeps to_conv = the old, now-dead generation, so
	// grouping by to_conv would target a dead pane and the agent would never be
	// reminded. reminderTargetConv resolves to_agent → current head; non-actor
	// mail falls back to to_conv unchanged.
	byConv := map[string][]*db.AgentMessage{}
	order := []string{}
	for _, m := range msgs {
		conv := reminderTargetConv(m)
		if _, seen := byConv[conv]; !seen {
			order = append(order, conv)
		}
		byConv[conv] = append(byConv[conv], m)
	}

	// Decide which recipients are due, and prune clock entries for recipients
	// with nothing outstanding (mail read or deleted since last tick). Both
	// touch the cadence map, so do them under the lock — then release it
	// before any DB / tmux I/O, so the map is never held across blocking work.
	notices := map[string]time.Time{}
	for _, conv := range order {
		if last, err := db.LastAgentNotice(conv); err == nil && last != nil {
			notices[conv] = last.SentAt
		}
	}
	st.mu.Lock()
	for conv := range st.remindedAt {
		if _, still := byConv[conv]; !still {
			delete(st.remindedAt, conv)
		}
	}
	due := make([]string, 0, len(order))
	for _, conv := range order {
		if st.dueLocked(conv, byConv[conv], notices[conv], now) {
			due = append(due, conv)
		}
	}
	st.mu.Unlock()

	for _, conv := range due {
		if live, err := db.IsLiveAgentConv(conv); err != nil || !live {
			// Retired, a superseded predecessor generation, or not an agent at
			// all. Per the brief, reminders apply only to live agents. A real
			// DB error is logged (and retried next tick) rather than buried.
			if err != nil {
				slog.Debug("unread-reminder: liveness check failed", "error", err, "conv", conv)
			}
			continue
		}
		// Select and status-check the actual pane only after the other DB gate,
		// keeping the check as close to injection as practical. As with first
		// delivery, status can still change while the pane lock is awaited.
		sess := core.PickNudgeSession(conv)
		if sess == nil {
			continue // offline — nothing to nudge; reconsider next tick
		}
		if !remindableStatus(sess.Status) || core.HarnessStarting(sess, time.Now()) {
			continue // it works, or a dialog is up — look again next tick
		}
		// Command-input panes use the durable inbox rather than a prompt
		// channel. In particular, never type a peer-authored reminder into a
		// shell, where it would execute as a command.
		if !allowsPaneNudge(sess.Harness) {
			continue
		}
		if !sendUnreadReminder(conv, sess, byConv[conv], now) {
			continue // leave the clock unadvanced so we retry next tick
		}
		st.mu.Lock()
		times, newest := 1, byConv[conv][len(byConv[conv])-1].ID
		if before := st.remindedAt[conv]; before.newest >= newest {
			// Nothing new; the newest may have been read.
			times, newest = times+before.times, before.newest
		}
		st.remindedAt[conv] = unreadReminded{at: now, times: times, newest: newest}
		st.mu.Unlock()
		slog.Info("unread-reminder: nudged", "conv", conv, "unread", len(byConv[conv]))
	}
}

// sendUnreadReminder sends one reminder, through the gap that every notice goes
// through, and by the same sender.
func sendUnreadReminder(conv string, sess *db.SessionRow, list []*db.AgentMessage, now time.Time) bool {
	unlock := lockNotices(conv)
	defer unlock()
	if anything, taken := noticeWaits(conv, sess, core.NoticeNow()); anything || taken {
		return false
	}
	newest, gap := list[len(list)-1].ID, core.NoticeGap() > 0
	last, _ := db.LastAgentNotice(conv)
	if gap {
		if err := db.SetAgentNotice(conv, newest, core.NoticeNow()); err != nil {
			slog.Warn("unread-reminder: the notice's time could not be stored", "error", err, "conv", conv)
		}
	}
	text, told := theChat.Notices.WithNews(conv, unreadReminderText(list))
	if pointer, short := compactNotice(sess, list, text); short {
		text, told = pointer, func() {}
	}
	// A number of its own: a harness that keeps the ids of what it was sent would
	// take the message's own for a repeat.
	if !sendNudgeBracket(conv, &db.AgentMessage{ID: -now.UnixNano(), ToConv: conv, ToAgent: list[0].ToAgent}, text) {
		if gap {
			_ = db.RestoreAgentNotice(conv, newest, last)
		}
		slog.Warn("unread-reminder: not sent", "tmux", sess.TmuxSession, "conv", conv)
		return false
	}
	told()
	return true
}

// dueLocked reports whether `conv` is due for a reminder at `now`. The caller
// holds st.mu. It counts from the last that the agent heard: a notice of any kind, a
// delivery or a reminder, and at the earliest from st.epoch, so that a freshly-restarted
// daemon doesn't treat a long-delivered backlog as instantly due.
func (st *unreadReminderState) dueLocked(conv string, list []*db.AgentMessage, notice, now time.Time) bool {
	ref := lastDelivered(list)
	if ref.IsZero() {
		return false // no usable delivery timestamp; skip defensively
	}
	step := 0
	last := st.remindedAt[conv]
	if last.newest >= list[len(list)-1].ID {
		step = min(last.times, len(unreadReminderSteps)-1)
	}
	for _, t := range []time.Time{notice, last.at, st.epoch} {
		if t.After(ref) {
			ref = t
		}
	}
	return !now.Before(ref.Add(unreadReminderSteps[step] * unreadReminderInterval))
}

// lastDelivered returns the newest delivered_at across the messages, which need not be
// that of the highest id.
func lastDelivered(list []*db.AgentMessage) time.Time {
	var newest time.Time
	for _, m := range list {
		if m.DeliveredAt.After(newest) {
			newest = m.DeliveredAt
		}
	}
	return newest
}

// remindableStatus: only an agent that does nothing is reminded. StatusRunning is a session
// whose harness has not reported a status.
func remindableStatus(status string) bool {
	return status == session.StatusIdle || status == session.StatusMainAgentIdle || status == session.StatusRunning
}

// unreadReminderText builds the bracketed reminder injected into the
// recipient's pane. A single outstanding message names its sender (stable
// agent_id, like messageNudgeText) and points at `inbox read`; several
// collapse to a count + oldest id pointing at `inbox ls`, so a backlog is one
// terse line rather than a flood. list is id-ordered, so list[0] is the
// lowest-id (oldest-sent) unread message.
func unreadReminderText(list []*db.AgentMessage) string {
	if len(list) == 1 {
		m := list[0]
		// Pasted into the recipient's pane like the nudge, so the sender is
		// named only when the label is paste-safe.
		if sender := agentwire.MessageSenderLabel(m.FromConv, m.FromAgent); sender != "" && core.PasteSafeLine(sender) {
			return fmt.Sprintf(
				"[system: reminder — unread agent message #%d from %s is still unread. read it with: tclaude agent inbox read %d]",
				m.ID, sender, m.ID)
		}
		return fmt.Sprintf(
			"[system: reminder — agent message #%d is still unread. read it with: tclaude agent inbox read %d]",
			m.ID, m.ID)
	}
	if items, err := waitingItems(list); core.NoticeGap() > 0 && err == nil && len(items) > 0 {
		return summaryNotice("reminder — still unread: ", items, 0, core.NoticeNow())
	}
	return fmt.Sprintf(
		"[system: reminder — you have %d unread agent messages (oldest #%d). list them with: tclaude agent inbox ls]",
		len(list), list[0].ID)
}
