package core

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

func MessageInlineMaxChars() int {
	cfg, err := config.Load()
	if err != nil || cfg == nil || cfg.Agent == nil || cfg.Agent.MessageInlineMaxChars == nil {
		return config.DefaultMessageInlineMaxChars
	}
	return *cfg.Agent.MessageInlineMaxChars
}

// PasteSafe reports whether s may be pasted into an agent's pane as is. The
// inline nudge carries text another agent or a peer wrote into the
// recipient's harness through tmux bracketed paste, so it must hold nothing a
// terminal or that harness could interpret rather than show, and nothing that
// reads differently from what it is: invalid UTF-8 (a raw 0x9b byte is an
// 8-bit CSI), any control character except newline and tab (C0, DEL, C1), and
// any format character (Unicode Cf: the bidi embedding, override, isolate and
// mark controls, zero-width characters, the BOM). This is a strict superset of
// termtext's terminal rule. Text that fails is not altered; the recipient gets
// the inbox pointer and reads the message unchanged (awb tcl-dih161).
func PasteSafe(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

// PasteSafeLine is pasteSafe for a one-line field of the nudge header (the
// subject, the sender, an attachment name), which may not break the line:
// no newline or tab, and no Unicode line or paragraph separator, which some
// renderers also break on.
func PasteSafeLine(s string) bool {
	return !strings.ContainsAny(s, "\n\t\u2028\u2029") && PasteSafe(s)
}
