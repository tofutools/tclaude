package agentd

import (
	"fmt"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/paneinput"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Read both the visible grid and the cursor. A palette may cover only
// part of the screen and leave the underlying chat footer visible.
func captureNoticePane(target string) harness.NoticePane {
	out, err := tmuxOutputWithTimeout("capture-pane", "-p", "-t", target, ";", "display-message", "-p", "-t", target, "#{pane_height} #{cursor_x} #{cursor_y} #{cursor_flag} #{pane_in_mode} #{pane_dead} #{session_created}")
	if err != nil {
		return harness.NoticePane{}
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	var p harness.NoticePane
	var height, visible, mode, dead int
	_, err = fmt.Sscan(lines[len(lines)-1], &height, &p.X, &p.Y, &visible, &mode, &dead, &p.SessionCreated)
	if err != nil || height != len(lines)-1 || visible != 1 || mode != 0 || dead != 0 {
		return harness.NoticePane{}
	}
	p.Lines = lines[:height]
	return p
}

// Hold before claiming so a permission question doesn't spend retries.
func canDeliverNotice(conv, label string) bool {
	s := core.PickNudgeSession(conv)
	if s == nil || core.IsAwaitingHumanInput(s.Status) {
		return false
	}
	if h, ok := harness.Get(s.Harness); ok && h.NoticeReady != nil {
		if !h.NoticeReady(conv, captureNoticePane("="+s.TmuxSession+":0.0"), "") {
			// No callback on cancellation. Retry only while there is mail, coalesced
			// per queue, and let flushQueue enforce notice spacing as usual.
			wakeQueueLater(conv, label, 2*time.Second, false)
			return false
		}
	}
	return true
}

func injectNotice(s *db.SessionRow, text string) error {
	target := s.TmuxSession + ":0.0"
	h, ok := harness.Get(s.Harness)
	if !ok || h.NoticeReady == nil {
		return injectBracketedTextAndSubmit(target, text)
	}
	mu := paneInjectLock(injectLockKey(target))
	if err := acquirePaneInjectLock(mu); err != nil {
		return err
	}
	defer mu.Unlock()
	return paneinput.InjectTextAndSubmit(target, text, paneinput.Options{
		Run: core.RunTmuxCommand, LockTimeout: paneInjectLockTimeout, SettleDelay: injectSettleDelay, SettleDelaySet: true,
		Notice: &paneinput.GuardedNotice{ConvID: s.ConvID, Capture: func() harness.NoticePane { return captureNoticePane("=" + target) }},
	})
}

// OpenCode 2.7.0 folds pastes above 150 characters. Use a conservative
// byte bound across guarded panes and never send a multiline draft.
func needsNoticePointer(text string) bool {
	return len(text) > 150 || strings.ContainsAny(text, "\r\n\t")
}

func noticePointer(msgs []*db.AgentMessage) string {
	if len(msgs) == 1 {
		return fmt.Sprintf("[system: new agent message #%d for you. fetch with: tclaude agent inbox read %d]", msgs[0].ID, msgs[0].ID)
	}
	return fmt.Sprintf("[system: %d messages wait for you (#%d to #%d). All: tclaude agent inbox status]", len(msgs), msgs[0].ID, msgs[len(msgs)-1].ID)
}

func compactNotice(sess *db.SessionRow, msgs []*db.AgentMessage, text string) (string, bool) {
	if sess != nil && needsNoticePointer(text) {
		if h, ok := harness.Get(sess.Harness); ok && h.NoticeReady != nil {
			return noticePointer(msgs), true
		}
	}
	return text, false
}
