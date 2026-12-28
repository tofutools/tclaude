package agent

import (
	"cmp"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

// chatAuthorMarked is an author's name for the output, with the mark of a post from outside.
func chatAuthorMarked(name, id string, outside bool) string {
	name = agentwire.ChatLine(cmp.Or(name, id))
	if outside {
		name += agentwire.ChatOutsideMark
	}
	return name
}
