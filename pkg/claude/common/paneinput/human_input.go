package paneinput

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// ErrAwaitingHumanInput means nothing may be typed or submitted until the
// human closes the active permission/question dialog. Async callers retry;
// synchronous callers return this refusal to the user.
var ErrAwaitingHumanInput = errors.New("pane is awaiting human input; close the permission or question dialog and retry")

// IsAwaitingHumanInput reports the two modal states that own the keyboard.
func IsAwaitingHumanInput(status string) bool {
	return status == "awaiting_permission" || status == "awaiting_input"
}

// CheckHumanInput reads the current projection, rather than a session row
// captured before waiting for a pane lock. lockTarget is session-shaped even
// when the actual send uses a pane ID.
func CheckHumanInput(lockTarget string) error {
	return checkInput(lockTarget, nil, "")
}

func checkInput(lockTarget string, notice *GuardedNotice, draft string) error {
	// Legacy, unmanaged task panes may have no tclaude database at all.
	if _, err := os.Stat(db.DBPath()); errors.Is(err, os.ErrNotExist) {
		if notice != nil {
			return ErrAwaitingHumanInput
		}
		return nil
	} else if err != nil {
		return fmt.Errorf("read pane input state: %w", err)
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(lockTarget, "="), ":")
	status, cli, conv, err := db.LatestSessionInputStateForTmux(name)
	if err != nil {
		return fmt.Errorf("read pane input state: %w", err)
	}
	if IsAwaitingHumanInput(status) {
		return ErrAwaitingHumanInput
	}
	h, ok := harness.Get(cli)
	if notice != nil {
		if !ok || h.NoticeReady == nil || conv == "" || conv != notice.ConvID || notice.Capture == nil || !h.NoticeReady(conv, notice.Capture(), draft) {
			return ErrAwaitingHumanInput
		}
		return nil
	}
	if ok && h.ManualPaneOnly {
		return ErrAwaitingHumanInput
	}
	return nil
}

// ScreenAwaitsHumanInput recognizes a harness dialog that owns the keyboard
// before (or without) a hook reporting it. Each signature pairs the dialog's
// question with its modal footer or option row; ordinary model text mentioning
// permissions alone must not hold a pane.
//
// Claude Code's permission UI is caught here ahead of its async hook. Mistral
// Vibe has no tclaude hook at all, so its three modals are recognised only
// here, and a pasted message with Enter would otherwise answer them: in Vibe
// 3.2.9 it selects "Trust folder" on the folder-trust dialog and "Allow once"
// on a tool approval. Copilot CLI reports no status for its questions, so they
// too are recognised only here.
func ScreenAwaitsHumanInput(screen string) bool {
	screen = strings.ToLower(screen)
	if containsAll(screen, "do you want to proceed?", "esc to cancel") {
		return true
	}
	lines := modalLines(screen)
	for _, modal := range vibeModals {
		if hasModal(lines, modal) {
			return true
		}
	}
	return endsWithKeyHints(lines)
}

// endsWithKeyHints reports a dialog of Copilot CLI (checked against 1.0.129):
// it takes the place of the input box and the status bar, so its key hints are
// the last thing on the screen. In a narrow pane they wrap, hence the joined
// lines; a wrap may take the separator dot with it, so dots don't count. The
// same words higher up are only text.
func endsWithKeyHints(lines []string) bool {
	lines = slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return line == "" })
	end := strings.ReplaceAll(strings.Join(lines[max(0, len(lines)-6):], " "), "·", " ")
	end = strings.Join(strings.Fields(end), " ")
	return strings.HasSuffix(end, "enter to select esc to cancel") ||
		strings.HasSuffix(end, "enter accept ctrl+d decline esc cancel")
}

type modalLine struct {
	text   string
	prefix bool
}

// Vibe's modals are matched line by line: a line, stripped of its border,
// spinner and arrow glyphs and with runs of spaces collapsed, must be the
// dialog's own header or footer, so prose quoting the same words does not hold
// a pane.
var vibeModals = [][]modalLine{
	// Tool approval ("Permission for the file_system.bash tool …").
	{{"permission for the ", true}, {"jk navigate enter select esc reject", false}},
	// The ask-the-user question tool ("User input required… (0s)").
	{{"user input required", true}, {"jk navigate enter select esc cancel", false}},
	// Folder trust, shown for a folder with AGENTS.md, .vibe/ or .agents/.
	{{"trust this folder", false}, {"1. trust folder 2. don't trust", false}},
}

func modalLines(screen string) []string {
	var lines []string
	for line := range strings.SplitSeq(screen, "\n") {
		line = strings.TrimFunc(line, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}
	return lines
}

func hasModal(lines []string, modal []modalLine) bool {
	for _, want := range modal {
		if !slices.ContainsFunc(lines, func(line string) bool {
			return line == want.text || want.prefix && strings.HasPrefix(line, want.text)
		}) {
			return false
		}
	}
	return true
}

func containsAll(s string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(s, part) {
			return false
		}
	}
	return true
}
