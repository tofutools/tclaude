package paneinput

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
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
	// Legacy, unmanaged task panes may have no tclaude database at all.
	if _, err := os.Stat(db.DBPath()); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read pane input state: %w", err)
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(lockTarget, "="), ":")
	status, err := db.LatestSessionStatusForTmux(name)
	if err != nil {
		return fmt.Errorf("read pane input state: %w", err)
	}
	if IsAwaitingHumanInput(status) {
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
// on a tool approval.
func ScreenAwaitsHumanInput(screen string) bool {
	screen = strings.ToLower(screen)
	for _, signature := range humanInputScreens {
		if containsAll(screen, signature...) {
			return true
		}
	}
	return false
}

var humanInputScreens = [][]string{
	// Claude Code: permission prompt.
	{"do you want to proceed?", "esc to cancel"},
	// Vibe: tool approval ("Permission for the file_system.bash tool …").
	{"permission for the ", "enter select", "esc reject"},
	// Vibe: the ask-the-user question tool.
	{"user input required", "enter select", "esc cancel"},
	// Vibe: folder trust, shown for a folder with AGENTS.md, .vibe/ or .agents/.
	{"trust this folder?", "1. trust folder", "2. don't trust"},
}

func containsAll(s string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(s, part) {
			return false
		}
	}
	return true
}
