package agentd

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// flushSender delivers a single undelivered nudge. The production
// implementation is realFlushSender; tests inject a stub so the
// claim/iteration logic in `flush` can be exercised without a real
// tmux session.
type flushSender func(m *db.AgentMessage, nudge string) (delivered bool)

// flushMinInterval is how often a single conv-id is allowed to
// trigger a flush. Five seconds keeps the cost amortised when an
// agent fires a burst of CLI calls back-to-back, while still being
// short enough that the human perceives "queue clears as soon as
// the agent comes back."
const flushMinInterval = 5 * time.Second

// Failed first-delivery nudges retry exponentially per message, capped so a
// broken pane remains observable/recoverable without being spammed. Attempt
// metadata is durable on agent_messages; these are policy timings only.
var (
	nudgeRetryBase = 30 * time.Second
	nudgeRetryMax  = 5 * time.Minute
)

var (
	flushDebounceMu sync.Mutex
	flushDebounce   = map[string]time.Time{}
	activeNudgeMu   sync.Mutex
	activeNudges    = map[int64]db.AgentMessageNudgeClaim{}
)

func registerActiveNudge(id int64, token db.AgentMessageNudgeClaim) {
	activeNudgeMu.Lock()
	activeNudges[id] = token
	activeNudgeMu.Unlock()
}

func unregisterActiveNudge(id int64, token db.AgentMessageNudgeClaim) {
	activeNudgeMu.Lock()
	if activeNudges[id] == token {
		delete(activeNudges, id)
	}
	activeNudgeMu.Unlock()
}

func isActiveNudge(id int64, token db.AgentMessageNudgeClaim) bool {
	activeNudgeMu.Lock()
	defer activeNudgeMu.Unlock()
	active, ok := activeNudges[id]
	return ok && active == token
}

// maybeFlushUndelivered is the entry point called from the identity
// middleware on every request whose peer resolves to a conv-id. It
// debounces per-conv (a chatty agent doesn't hit SQLite on every
// keypress) and hands the recipient to the async per-target dispatcher
// (JOH-310) so the request it piggy-backed on pays no latency.
func maybeFlushUndelivered(convID string) {
	if convID == "" {
		return
	}
	flushDebounceMu.Lock()
	if last, ok := flushDebounce[convID]; ok && time.Since(last) < flushMinInterval {
		flushDebounceMu.Unlock()
		return
	}
	flushDebounce[convID] = time.Now()
	flushDebounceMu.Unlock()
	// enqueueDeliveryForConv backgrounds + coalesces the actual drain; the
	// debounce above just rate-limits how often a chatty agent re-arms it.
	enqueueDeliveryForConv(convID)
}

// FlushUndeliveredForTest runs the production drains for convID
// synchronously — both the agent-keyed head-following drain and the
// exact-conv (pinned / non-actor) drain that the async dispatcher would
// run — bypassing the debounce and the background goroutine so a flow
// test can assert delivery (and the awaiting-human-input hold) without
// racing a goroutine. Returns the number of messages claimed this call.
//
// It exists only because BuildHandlerForTest serves buildMux() WITHOUT the
// withIdentity middleware that triggers delivery in production, so the
// resume-delivery path has no request-driven entry point under test. Not a
// subprocess mock and not reachable from production — a sanctioned …ForTest
// entry into the real flush path. See CLAUDE.md "In-process session seams".
func FlushUndeliveredForTest(convID string) int {
	n := 0
	if agentID, _ := db.AgentIDForConv(convID); agentID != "" {
		n += flushAgent(agentID)
	}
	n += flush(convID, realFlushSender)
	return n
}

// flushAgent drains an agent's head-following queue (JOH-310): every
// undelivered, non-pinned message addressed to the agent (by stable
// agent_id, across generations) is delivered to the agent's CURRENT head
// conv. Keying on the actor — and resolving the head at drain time — is
// what lets a message queued before a reincarnate/`/clear` reach the live
// generation. Returns the number claimed.
func flushAgent(agentID string) int {
	if agentID == "" {
		return 0
	}
	head, err := db.CurrentConvForAgent(agentID)
	if err != nil {
		slog.Warn("flush: resolve head conv failed", "error", err, "agent", agentID)
		return 0
	}
	if head == "" {
		return 0
	}
	if sess, probe := probeNudgeSession(head); sess == nil {
		if probe == nudgeSessionIndeterminate {
			slog.Warn("flush: holding regular nudges after indeterminate liveness probe", "agent", agentID)
			return 0
		}
		if noticeGap() > 0 {
			// They stay queued, and are one summary when it is back.
			return 0
		}
		suppressed, suppressErr := db.SuppressOfflineRegularNudgesForAgent(agentID, time.Now())
		if suppressErr != nil {
			slog.Warn("flush: suppress offline regular nudges failed", "error", suppressErr, "agent", agentID)
		} else if suppressed > 0 {
			slog.Info("flush: suppressed offline regular nudges", "agent", agentID, "count", suppressed)
		}
		return 0
	}
	return flushQueue(head, "agent:"+agentID,
		func() ([]*db.AgentMessage, error) {
			msgs, err := db.ListUndeliveredForAgent(agentID)
			return withoutChatUnread(agentID, msgs, func() bool { return chatNoticeMayGoTo(agentID, head) }), err
		},
		func() bool { return deliverablePane(head) },
		func(m *db.AgentMessage, nudge string) bool { return sendNudgeBracket(head, m, nudge) })
}

// flush drains the exact-conv queue for convID: undelivered messages that
// must stick to this specific conv — prev-gen-pinned (pin_gen=1) and
// non-actor mail (to_agent=”) — as opposed to head-following agent mail,
// which flushAgent owns. The flushSender seam stays so tests can stub the
// tmux side. Returns the number claimed.
func flush(convID string, send flushSender) int {
	if sess, probe := probeNudgeSession(convID); sess == nil {
		if probe == nudgeSessionIndeterminate {
			slog.Warn("flush: holding regular nudges after indeterminate liveness probe", "conv", convID)
			return 0
		}
		if noticeGap() > 0 {
			return 0
		}
		suppressed, err := db.SuppressOfflineRegularNudgesForExactConv(convID, time.Now())
		if err != nil {
			slog.Warn("flush: suppress offline regular nudges failed", "error", err, "conv", convID)
		} else if suppressed > 0 {
			slog.Info("flush: suppressed offline regular nudges", "conv", convID, "count", suppressed)
		}
		return 0
	}
	return flushQueue(convID, "conv:"+convID,
		func() ([]*db.AgentMessage, error) { return db.ListUndeliveredForExactConv(convID) },
		func() bool { return deliverablePane(convID) },
		send)
}

// flushQueue is the shared drain core: list the queue, hold the WHOLE batch
// unless the delivery pane is reachable RIGHT NOW (alive + not blocked on a
// human), else claim each message atomically (so concurrent drains don't
// double-nudge) and deliver. Returns the number successfully completed.
//
// The canDeliver gate runs before the durable nudge claim. Claims no longer
// stamp delivered_at, but taking an attempt while the recipient is mid
// human-input dialog would still create useless retry history and risk the
// dialog swallowing injected text. Offline regular-message nudges are removed
// before this core when there is no gap; internal nudges and online holds remain queued.
//
// All that is sent goes through the gap between two notices (notice_gap.go). What
// has to wait stays queued, and the target is drained again.
func flushQueue(convID, label string, list func() ([]*db.AgentMessage, error), canDeliver func() bool, send flushSender) int {
	unlock := lockNotices(convID)
	defer unlock()
	msgs, err := list()
	if err != nil {
		slog.Warn("flush: list undelivered failed", "error", err, "target", label)
		return 0
	}
	if len(msgs) == 0 {
		return 0
	}
	gap := noticeGap()
	if !canDeliver() {
		slog.Debug("flush: holding queued mail; recipient offline or awaiting human input",
			"target", label, "queued", len(msgs))
		return 0
	}
	var inOrder, alone, rest []*db.AgentMessage
	urgent := false
	for _, m := range msgs {
		if chatIsOffFor(m) {
			continue
		}
		switch {
		case !nudgeRetryDue(m, time.Now()):
		case gap == 0 || noticeInOrder(m):
			inOrder = append(inOrder, m)
		case noticeStandingOrder(m):
			alone = append(alone, m)
		default:
			rest = append(rest, m)
			urgent = urgent || noticeFromOperator(m)
		}
	}
	delivered := 0
	one := func(m *db.AgentMessage) bool {
		// Re-check the gate each time: a settle gap (~1s/message) is long enough for
		// the recipient to enter a human-input dialog or for its pane to die
		// mid-batch. Stopping BEFORE the claim leaves the rest undelivered for the
		// next drain, rather than claiming a message we can no longer safely deliver.
		if !canDeliver() {
			slog.Debug("flush: pausing batch; recipient no longer deliverable", "target", label)
			return false
		}
		delivered += deliverNotice(convID, []*db.AgentMessage{m}, gap > 0, send, func([]*db.AgentMessage) (string, bool) { return messageNudgeTextFor(m) })
		return true
	}
	for _, m := range inOrder {
		if !one(m) {
			return delivered
		}
	}
	if len(alone)+len(rest) == 0 {
		return delivered
	}
	sess := pickNudgeSession(convID)
	if sess != nil && harnessStarting(sess, noticeNow()) {
		wakeQueueLater(convID, label, gap, true)
		return delivered
	}
	anything, taken := noticeWaits(convID, sess, noticeNow())
	if sess == nil || (sess.Status != session.StatusIdle && sess.Status != session.StatusError) {
		// A standing order belongs to a turn of its own, see sendNudgeBracket.
		alone = nil
	}
	waiting := len(alone) + len(rest)
	defer func() {
		if waiting > 0 {
			wakeQueueLater(convID, label, gap, urgent)
		}
	}()
	if anything {
		return delivered
	}
	if taken {
		// Only what the operator says themselves does not wait for the last one, unless
		// that is theirs too.
		ours := lastNoticeFromOperator(convID)
		rest = slices.DeleteFunc(rest, func(m *db.AgentMessage) bool { return ours || !noticeFromOperator(m) })
		urgent = false
	}
	// What is tried now is sent, or due again later.
	switch {
	case len(alone) > 0 && (len(rest) == 0 || alone[0].ID < rest[0].ID):
		waiting--
		one(alone[0])
	case len(rest) == 1 || len(rest) > 1 && !convReadsInbox(convID):
		// A summary names what is to be read. Who cannot read it gets one text after the other.
		waiting--
		one(rest[0])
	case len(rest) > 1 && canDeliver():
		waiting -= len(rest)
		delivered += deliverNotice(convID, rest, true, send, func(claimed []*db.AgentMessage) (string, bool) {
			if len(claimed) == 1 {
				return messageNudgeTextFor(claimed[0])
			}
			items, err := waitingItems(claimed)
			if err != nil {
				slog.Warn("flush: the summary has no list", "target", label, "error", err)
				return fmt.Sprintf("[system: %d messages wait for you (#%d to #%d). All: tclaude agent inbox status]", len(claimed), claimed[0].ID, claimed[len(claimed)-1].ID), false
			}
			return summaryNotice("", items, olderUnread(convID), noticeNow()), false
		})
	}
	return delivered
}

// deliverNotice claims the messages, sends one text for those that it got and completes
// them. It returns how many.
func deliverNotice(convID string, msgs []*db.AgentMessage, gap bool, send flushSender, text func(claimed []*db.AgentMessage) (nudge string, consumed bool)) int {
	type claim struct {
		m     *db.AgentMessage
		token db.AgentMessageNudgeClaim
	}
	var claims []claim
	var claimed []*db.AgentMessage
	for _, m := range msgs {
		token, ok, err := db.ClaimAgentMessageNudge(m.ID, time.Now())
		if err != nil {
			slog.Warn("flush: claim failed", "error", err, "msg_id", m.ID)
		}
		if err != nil || !ok {
			// Another drain got there first, or it was read meanwhile.
			continue
		}
		// The periodic orphan reaper must not recycle a claim still owned by
		// this daemon. Session selection is a bounded sequence of probes but
		// may span many historical rows; process-local ownership closes the
		// lease-expiry window without weakening restart recovery.
		registerActiveNudge(m.ID, token)
		defer unregisterActiveNudge(m.ID, token)
		claims, claimed = append(claims, claim{m, token}), append(claimed, m)
	}
	release := func() {
		for _, c := range claims {
			if released, err := db.ReleaseAgentMessageNudge(c.m.ID, c.token); err != nil || !released {
				slog.Warn("flush: failed to release nudge claim", "error", err, "released", released, "msg_id", c.m.ID)
			}
		}
	}
	if len(claims) == 0 {
		return 0
	}
	// The newest names the notice, as the text does.
	last := claims[len(claims)-1].m
	nudge, consumed := text(claimed)
	// Command-input panes (currently the shell pseudo-harness) use the
	// durable inbox as their only delivery surface. sendNudgeBracket returns
	// true for those panes to record delivery without typing peer-authored
	// bytes, so never mark that inbox copy read here.
	if commandInputConv(last.ToConv) {
		consumed = false
	}
	told := func() {}
	if !commandInputConv(last.ToConv) && !noticeInOrder(last) && !noticeStandingOrder(last) {
		nudge, told = withReactionNews(convID, nudge)
	}
	var before *db.AgentNotice
	if gap {
		before, _ = db.LastAgentNotice(convID)
		// Before it is sent: the harness may take it before the sender returns.
		if err := db.SetAgentNotice(convID, last.ID, noticeNow()); err != nil {
			slog.Warn("flush: the notice's time could not be stored", "error", err, "msg_id", last.ID)
		}
	}
	if !send(last, nudge) {
		release()
		if gap {
			_ = db.RestoreAgentNotice(convID, last.ID, before)
		}
		slog.Warn("flush: nudge failed; queued for retry", "msg_id", last.ID, "messages", len(claims), "to", last.ToConv,
			"attempt", last.NudgeAttempts+1, "retry_in", nudgeRetryDelay(last.NudgeAttempts+1))
		return 0
	}
	told()
	delivered := 0
	for _, c := range claims {
		stamped, err := db.CompleteAgentMessageNudgeState(c.m.ID, c.token, time.Now(), consumed)
		if err != nil || !stamped {
			// The pane may have received the nudge, but without the durable
			// completion stamp we must preserve at-least-once semantics. Release
			// our token if it is still ours; a later retry may duplicate the
			// bracket, which is safe because it names the stable message id.
			_, _ = db.ReleaseAgentMessageNudge(c.m.ID, c.token)
			slog.Warn("flush: nudge landed but completion stamp failed; queued for retry",
				"error", err, "completed", stamped, "msg_id", c.m.ID)
			continue
		}
		if consumed {
			chatToldWhole(c.m)
		}
		forgetChatThereText(c.m.ID)
		delivered++
	}
	return delivered
}

func nudgeRetryDue(m *db.AgentMessage, now time.Time) bool {
	if m.NudgeAttempts <= 0 || m.NudgeAttemptedAt.IsZero() {
		return true
	}
	return !now.Before(m.NudgeAttemptedAt.Add(nudgeRetryDelay(m.NudgeAttempts)))
}

func nudgeRetryDelay(attempts int) time.Duration {
	if attempts <= 0 || nudgeRetryBase <= 0 {
		return 0
	}
	d := nudgeRetryBase
	for i := 1; i < attempts && d < nudgeRetryMax; i++ {
		if d > nudgeRetryMax/2 {
			return nudgeRetryMax
		}
		d *= 2
	}
	if d > nudgeRetryMax {
		return nudgeRetryMax
	}
	return d
}

// realFlushSender is the production sender for the exact-conv drain. Looks
// up an alive tmux session for the message's recorded ToConv and types the
// nudge into its CC pane. Returns false (no error) if no alive session is
// found — the message stays in the inbox; the recipient will see it on next
// `inbox ls`.
func realFlushSender(m *db.AgentMessage, nudge string) bool {
	return sendNudgeBracket(m.ToConv, m, nudge)
}

// sendNudgeBracket finds an alive session for toConv and sends the bracketed
// nudge for msgID. Server-authoritative OpenCode receives the same text through
// its managed prompt API; every other harness keeps the established tmux
// injectTextAndSubmit path byte-for-byte unchanged.
//
// Caller is responsible for marking delivered_at; this function
// only does the external delivery work.
func sendNudgeBracket(toConv string, m *db.AgentMessage, nudge string) bool {
	if m == nil {
		return false
	}
	sess := pickNudgeSession(toConv)
	if sess == nil || isAwaitingHumanInput(sess.Status) {
		return false
	}
	var (
		standingOrderOrigin *db.StandingOrderAgentMessageOrigin
		err                 error
	)
	if strings.HasPrefix(m.Subject, "[standing-order:") {
		standingOrderOrigin, err = db.AgentMessageStandingOrderOrigin(m.ID)
		if err != nil {
			slog.Warn("standing-order nudge origin lookup failed; holding message",
				"error", err, "conv", toConv, "msg_id", m.ID)
			return false
		}
	}
	if standingOrderOrigin != nil &&
		sess.Status != session.StatusIdle &&
		sess.Status != session.StatusError {
		// Standing-order reminders wait for a quiescent delivery boundary.
		// Hook-based harnesses cannot otherwise correlate later tool hooks to
		// an exact submitted prompt ID, while OpenCode already follows this
		// rule so a reminder is not queued behind a known-active turn. A real
		// hook-harness prompt racing this check clears the pending marker at
		// its UserPromptSubmit boundary before any of its tool hooks run.
		return false
	}
	if !allowsPaneNudge(sess.Harness) {
		// The durable inbox is the delivery surface for command-input panes.
		// Typing peer-authored text into a shell would execute it.
		return true
	}
	// Keep this name-keyed until TCL-675 defines the coherent managed-server
	// delivery capability. ServerAuthoritative alone does not promise an
	// OpenCode-compatible prompt sender for future harnesses.
	if sess.Harness == harness.OpenCodeName {
		if standingOrderOrigin != nil {
			err = sendOpenCodeStandingOrderNudge(
				toConv, m.ToAgent, standingOrderOrigin, nudge)
		} else {
			err = sendOpenCodeNudge(toConv, nudge)
		}
		if err != nil {
			slog.Warn("OpenCode nudge prompt failed",
				"error", err, "conv", toConv, "msg_id", m.ID,
				"tmux", sess.TmuxSession)
			return false
		}
		return true
	}
	if standingOrderOrigin != nil {
		if err := db.ArmStandingOrderTurnOrigin(
			m.ToAgent, toConv, m.ID, standingOrderOrigin.OpenCodeMessageID,
			time.Now(), standingOrderOriginPendingTTL); err != nil {
			slog.Warn("standing-order hook turn origin arm failed; holding message",
				"error", err, "conv", toConv, "msg_id", m.ID)
			return false
		}
	}
	// An API-connected Copilot agent receives the same text as one whole user
	// turn over session.send instead of as keystrokes. This is the message
	// half of the injection sink CLAUDE.md names: a nudge carries another
	// agent's subject line and body, which is the most caller-controlled text
	// tclaude ever puts near a pane's input stream.
	//
	// The standing-order arm above still applies, and that rests on a
	// measurement rather than an assumption: tclaude's hooks were observed
	// firing for a session created and driven over RPC (UserPromptSubmit and
	// Stop both arrived, carrying the conversation's own id) against Copilot
	// CLI 1.0.78 — which follows from TCL-1056 pinning the RPC session to the
	// conversation id. So the correlation the marker exists for is unaffected
	// by the transport. If that ever stops holding, the symptom is silent: the
	// origin markers armed above expire and standing-order attribution is lost
	// without an error anywhere.
	//
	// Never a fallback pair with the keystrokes below: returning false leaves
	// the durable inbox row for the queue to retry, which is the right outcome
	// for a channel that is temporarily unavailable, whereas typing the message
	// in would hand an agent that opted out of the keystroke path exactly the
	// delivery it opted out of.
	if copilotAPIDriven(toConv) {
		if err := sendCopilotAPIMessage(toConv, nudge); err != nil {
			if standingOrderOrigin != nil {
				_ = db.CancelPendingStandingOrderTurnOrigin(
					m.ToAgent, toConv, m.ID, standingOrderOrigin.OpenCodeMessageID)
			}
			slog.Warn("copilot API nudge failed",
				"error", err, "conv", toConv, "msg_id", m.ID, "tmux", sess.TmuxSession)
			return false
		}
		return true
	}
	// A pi agent on the extension drive is equally fail-closed: the message
	// goes to its extension as one user turn (steered in while pi is busy, as
	// a typed Enter would be), and a channel that is down holds the row.
	piSelected := false
	if sess.Harness == harness.PiName {
		var piSelectionErr error
		piSelected, piSelectionErr = piDriveSelected(toConv)
		if piSelectionErr != nil {
			slog.Warn("pi drive posture unreadable; holding durable message without pane fallback",
				"error", piSelectionErr, "conv", toConv, "msg_id", m.ID)
			return false
		}
	}
	if piSelected {
		deliver := "steer"
		if m.ID < 0 {
			// A reminder does not go into a running turn.
			deliver = "followUp"
		}
		if err := piDriveMessage(toConv, nudge, deliver); err != nil {
			if standingOrderOrigin != nil {
				_ = db.CancelPendingStandingOrderTurnOrigin(
					m.ToAgent, toConv, m.ID, standingOrderOrigin.OpenCodeMessageID)
			}
			slog.Warn("pi drive nudge failed; holding durable message",
				"error", err, "conv", toConv, "msg_id", m.ID, "tmux", sess.TmuxSession)
			return false
		}
		return true
	}
	// An explicitly selected Codex app-server launch is equally fail-closed:
	// warming or unavailable control leaves the durable message queued and is
	// never permission to put caller-controlled bytes into the TUI composer.
	codexSelected := false
	if sess.Harness == harness.CodexName {
		var codexSelectionErr error
		codexSelected, codexSelectionErr = codexAppServerSelected(toConv)
		if codexSelectionErr != nil {
			slog.Warn("Codex app-server posture unreadable; holding durable message without pane fallback",
				"error", codexSelectionErr, "conv", toConv, "msg_id", m.ID)
			return false
		}
	}
	if codexSelected {
		if err := sendCodexAppServerMessage(toConv, m.ID, nudge); err != nil {
			if standingOrderOrigin != nil {
				_ = db.CancelPendingStandingOrderTurnOrigin(
					m.ToAgent, toConv, m.ID, standingOrderOrigin.OpenCodeMessageID)
			}
			slog.Warn("Codex app-server nudge failed; holding durable message",
				"error", err, "conv", toConv, "msg_id", m.ID, "tmux", sess.TmuxSession)
			return false
		}
		return true
	}
	// The shared pane-input guard rechecks persisted status after the pane
	// locks and before every submit, including the hook-lag screen check.
	// This recheck belongs to the exact row selected for injection: the
	// pre-claim gate may have observed a different live session, or this pane
	// may have entered a human-input dialog meanwhile.
	if err := injectBracketedTextAndSubmit(sess.TmuxSession+":0.0", nudge); err != nil {
		if standingOrderOrigin != nil {
			_ = db.CancelPendingStandingOrderTurnOrigin(
				m.ToAgent, toConv, m.ID, standingOrderOrigin.OpenCodeMessageID)
		}
		slog.Warn("nudge bracket failed", "error", err, "tmux", sess.TmuxSession)
		return false
	}
	return true
}

func allowsPaneNudge(harnessName string) bool {
	deliveryHarness, err := harness.Resolve(harnessName)
	return err == nil && !deliveryHarness.UsesCommandInput()
}

var findCommandInputSessions = db.FindSessionsByConvID

// commandInputConv checks the durable session rows without probing tmux. It
// is used only to decide whether a successful durable delivery should also
// mark the inbox copy read; a transient pane-probe failure must not make that
// security-sensitive decision fail open.
func commandInputConv(convID string) bool {
	rows, err := findCommandInputSessions(convID)
	if err != nil {
		// This result controls whether the durable inbox copy is marked read
		// after delivery. Uncertainty must fail closed: a later session lookup
		// may still identify a command-input pane whose successful "delivery"
		// deliberately consists only of leaving that inbox copy available.
		slog.Warn("flush: session harness lookup failed; preserving durable inbox copy",
			"error", err, "conv", convID)
		return true
	}
	for _, row := range rows {
		if !allowsPaneNudge(row.Harness) {
			return true
		}
	}
	return false
}

// pickNudgeSession returns the most-recent row whose tmux pane answers the
// timeout-bounded delivery liveness probe. Keeping the gate and sender on one
// selector ensures the status checked before a claim belongs to the pane the
// nudge will target afterward.
func pickNudgeSession(convID string) *db.SessionRow {
	sess, _ := probeNudgeSession(convID)
	return sess
}

type nudgeSessionProbe int

const (
	nudgeSessionOffline nudgeSessionProbe = iota
	nudgeSessionAlive
	nudgeSessionIndeterminate
)

// probeNudgeSession distinguishes a positively absent pane from a probe that
// failed before it could establish liveness. Only the former is safe for the
// irreversible offline-notification suppression policy.
func probeNudgeSession(convID string) (*db.SessionRow, nudgeSessionProbe) {
	candidates, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return nil, nudgeSessionIndeterminate
	}
	indeterminate := false
	for _, c := range candidates {
		if c.TmuxSession == "" {
			continue
		}
		switch probeNudgeTmuxSession(c.TmuxSession) {
		case nudgeSessionAlive:
			return c, nudgeSessionAlive
		case nudgeSessionIndeterminate:
			indeterminate = true
		}
	}
	if indeterminate {
		return nil, nudgeSessionIndeterminate
	}
	return nil, nudgeSessionOffline
}

// probeNudgeTmuxSession is the delivery-specific liveness probe. It mirrors
// session.IsTmuxSessionAlive's exact target, but runs under the same deadline
// as send-keys so a stuck has-session cannot hold nudgeState.running forever.
func probeNudgeTmuxSession(sessionName string) nudgeSessionProbe {
	err := runTmuxCommand("has-session", "-t", clcommon.ExactTarget(sessionName))
	if err == nil {
		return nudgeSessionAlive
	}
	if errors.Is(err, errTmuxCommandTimeout) {
		slog.Warn("nudge liveness probe timed out", "tmux", sessionName, "error", err)
		return nudgeSessionIndeterminate
	}
	// tmux ran has-session and said no: an exit status over exec, a %error
	// over control mode.
	if clcommon.IsTmuxCommandFailure(err) {
		return nudgeSessionOffline
	}
	slog.Warn("nudge liveness probe failed", "tmux", sessionName, "error", err)
	return nudgeSessionIndeterminate
}
