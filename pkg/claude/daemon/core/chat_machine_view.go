package core

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// ChatOutsideText is a text from another machine without what moves a cursor or turns the reading
// direction around.
func ChatOutsideText(s string) string { return proto.StripControls(strings.ToValidUTF8(s, "")) }

// ChatOutsideLine is chatOutsideText on one line, of limit characters at most.
func ChatOutsideLine(s string, limit int) string {
	s = strings.Join(strings.Fields(ChatOutsideText(s)), " ")
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit])
	}
	return s
}
