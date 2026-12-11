package agentd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// Inline delivery confirmation.
//
// Typing a message into a pane can succeed at the tmux level and still never
// reach the agent: the harness TUI can swallow the paste or the Enter. That
// happened to two inline messages while the recipient sat idle with a
// background shell open. Both were stamped delivered and read, never appeared
// in the recipient's transcript, and a later message's start then swept them
// processed. The sender saw them as handled and the recipient never saw them.
//
// So for a harness whose transcript tclaude follows (the JSONL transcript the
// conv index locates: Claude Code and Codex), an inline delivery is not
// counted as read when it is typed. It is counted as read once its
// "[system: new agent message #<id>" marker shows up in the recipient's
// transcript. That is a contains check over the recent tail, because a harness
// may wrap the typed text: prefixes, attachment framing, merged queued input.
// Until then the row is delivered but unread, so the processed sweeps
// (which only take read rows) cannot mark it processed.
//
// If the marker is still missing nudgeLandingCheckDelay after the typing, the
// message is typed again, at most nudgeLandingMaxRetries times, each retry
// nudgeLandingCheckDelay apart. After that the row is left unread, where the
// inbox and the unread surfaces still show it. Never a loop.
//
// No duplicate when the transcript is merely slow:
//   - the transcript and the message's own started_at/read_at (stamped by the
//     recipient's UserPromptSubmit hook) are checked again right before each
//     retry, and either one means it arrived;
//   - a retry is only typed while the recipient is quiescent (idle,
//     main_agent_idle or error). A recipient that is working may have the
//     text queued behind its turn, so the check waits for the turn to end
//     without using up a retry;
//   - a transcript that cannot be read counts as arrived (today's behaviour);
//   - a retry goes through sendNudgeBracket and deliverablePane, the same
//     gate and holds as the first attempt.
//
// Watches live in daemon memory. A daemon restart drops them and leaves the
// row delivered but unread, the same state a pointer nudge is in: the inbox
// shows it until the agent reads it.

const (
	nudgeLandingCheckDelay = 10 * time.Second
	nudgeLandingMaxRetries = 2
	// nudgeLandingMaxWaits bounds how long a busy recipient is waited for
	// (30 × 10s) before the watch gives up and leaves the row unread.
	nudgeLandingMaxWaits = 30
	// nudgeLandingTailBytes is the bounded window of recent transcript
	// searched for the marker.
	nudgeLandingTailBytes = 1 << 20
)

// nudgeLandingAfter schedules fn after d. Tests swap it for a manual clock.
var nudgeLandingAfter = func(d time.Duration, fn func()) {
	time.AfterFunc(d, func() { goBackground(fn) })
}

type nudgeLandingWatch struct {
	msgID   int64
	toConv  string
	path    string
	nudge   string
	retries int
	waits   int
}

var (
	nudgeLandingMu      sync.Mutex
	nudgeLandingWatches = map[int64]*nudgeLandingWatch{}
)

// nudgeLandingTranscript returns the transcript tclaude follows for convID,
// or "" when its harness has none, in which case delivery keeps today's
// behaviour (read on typing, no confirmation).
func nudgeLandingTranscript(convID string) string {
	if convID == "" {
		return ""
	}
	h := harnessForConv(convID)
	if h == nil || (h.Name != harness.DefaultName && h.Name != harness.CodexName) {
		return ""
	}
	row, err := db.GetConvIndex(convID)
	if err != nil || row == nil || row.FullPath == "" || (row.Harness != "" && row.Harness != h.Name) {
		return ""
	}
	return row.FullPath
}

// watchNudgeLanding starts confirming that message msgID, typed into toConv's
// pane, reaches the transcript at path. A message already watched (a retry
// re-entering the send path) keeps its watch.
func watchNudgeLanding(toConv, path string, msgID int64, nudge string) {
	nudgeLandingMu.Lock()
	defer nudgeLandingMu.Unlock()
	if _, ok := nudgeLandingWatches[msgID]; ok {
		return
	}
	w := &nudgeLandingWatch{msgID: msgID, toConv: toConv, path: path, nudge: nudge}
	nudgeLandingWatches[msgID] = w
	nudgeLandingAfter(nudgeLandingCheckDelay, w.check)
}

func (w *nudgeLandingWatch) finish() {
	nudgeLandingMu.Lock()
	defer nudgeLandingMu.Unlock()
	if nudgeLandingWatches[w.msgID] == w {
		delete(nudgeLandingWatches, w.msgID)
	}
}

// arrived reports whether the message reached the agent: its marker is in
// the transcript, or the recipient's own prompt hook already stamped it.
// A transcript that cannot be read counts as arrived, so a broken read never
// turns into a duplicate.
func (w *nudgeLandingWatch) arrived(m *db.AgentMessage) bool {
	if !m.StartedAt.IsZero() || !m.ReadAt.IsZero() || !m.ProcessedAt.IsZero() {
		return true
	}
	found, err := transcriptHasNudgeMarker(w.path, w.msgID)
	if err != nil {
		slog.Warn("nudge landing: transcript unreadable; treating message as delivered",
			"error", err, "msg_id", w.msgID, "conv", w.toConv)
		return true
	}
	return found
}

func (w *nudgeLandingWatch) confirm() {
	if _, err := db.ConfirmAgentMessageInlineLanding(w.msgID, time.Now()); err != nil {
		slog.Warn("nudge landing: confirm failed", "error", err, "msg_id", w.msgID)
	}
	w.finish()
}

func (w *nudgeLandingWatch) giveUp(reason string) {
	slog.Warn("nudge landing: message never reached the transcript; left unread",
		"reason", reason, "msg_id", w.msgID, "conv", w.toConv, "retries", w.retries)
	w.finish()
}

func (w *nudgeLandingWatch) wait() {
	if w.waits >= nudgeLandingMaxWaits {
		w.giveUp("recipient stayed busy")
		return
	}
	w.waits++
	nudgeLandingAfter(nudgeLandingCheckDelay, w.check)
}

func (w *nudgeLandingWatch) check() {
	m, err := db.GetAgentMessage(w.msgID)
	if err != nil || m == nil {
		w.finish() // deleted, or unreadable: nothing to confirm
		return
	}
	if w.arrived(m) {
		w.confirm()
		return
	}
	sess := pickNudgeSession(w.toConv)
	if sess == nil {
		w.giveUp("recipient pane gone")
		return
	}
	if !nudgeLandingQuiescent(sess.Status) {
		w.wait()
		return
	}
	if w.retries >= nudgeLandingMaxRetries {
		w.giveUp("retries exhausted")
		return
	}
	// The same gate as a first delivery. A held pane is waited for, not
	// retried into.
	if !deliverablePane(w.toConv) {
		w.wait()
		return
	}
	// The probes above take time; look once more right before typing.
	if m, err = db.GetAgentMessage(w.msgID); err != nil || m == nil {
		w.finish()
		return
	}
	if w.arrived(m) {
		w.confirm()
		return
	}
	w.retries++
	slog.Warn("nudge landing: message not in transcript; typing it again",
		"msg_id", w.msgID, "conv", w.toConv, "retry", w.retries)
	if !sendNudgeBracket(w.toConv, m, w.nudge) {
		slog.Warn("nudge landing: retry was not typed", "msg_id", w.msgID, "conv", w.toConv)
	}
	nudgeLandingAfter(nudgeLandingCheckDelay, w.check)
}

// nudgeLandingQuiescent: a recipient whose turn is over, so text typed into
// it is either a new turn by now or was lost.
func nudgeLandingQuiescent(status string) bool {
	switch status {
	case session.StatusIdle, session.StatusMainAgentIdle, session.StatusError:
		return true
	}
	return false
}

// transcriptHasNudgeMarker reports whether the recent tail of the JSONL
// transcript at path carries message msgID's marker in a record that is not
// the agent's own output. The id must end at a non-digit, so #12 never
// matches #123.
func transcriptHasNudgeMarker(path string, msgID int64) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	start := max(info.Size()-nudgeLandingTailBytes, 0)
	buf, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return false, err
	}
	marker := fmt.Appendf(nil, "[system: new agent message #%d", msgID)
	for off := 0; ; {
		i := bytes.Index(buf[off:], marker)
		if i < 0 {
			return false, nil
		}
		at := off + i
		end := at + len(marker)
		off = end
		if end < len(buf) && buf[end] >= '0' && buf[end] <= '9' {
			continue
		}
		lineStart := bytes.LastIndexByte(buf[:at], '\n') + 1
		lineEnd := len(buf)
		if j := bytes.IndexByte(buf[end:], '\n'); j >= 0 {
			lineEnd = end + j
		}
		if !assistantTranscriptRecord(buf[lineStart:lineEnd]) {
			return true, nil
		}
	}
}

// assistantTranscriptRecord reports whether a JSONL record is the agent's own
// output (Claude Code {"type":"assistant"}, or a message whose role is
// assistant in Claude Code or a Codex rollout). Text the agent wrote itself
// does not prove the message arrived. A record that does not decode (the
// tail's cut first line) is not treated as the agent's, so it can only
// prevent a retry, never cause one.
func assistantTranscriptRecord(line []byte) bool {
	var rec struct {
		Type    string `json:"type"`
		Message struct {
			Role string `json:"role"`
		} `json:"message"`
		Payload struct {
			Role string `json:"role"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &rec); err != nil {
		return false
	}
	return rec.Type == "assistant" || rec.Message.Role == "assistant" || rec.Payload.Role == "assistant"
}
