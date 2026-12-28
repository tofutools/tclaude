package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// chatEndedLine says to an agent that reads the question how it ended.
func chatEndedLine(p *db.ChatPost) string {
	line := "\n(No answer is needed any more"
	switch p.EndedHow() {
	case db.ChatEndDismissed:
		line = "\n(Dismissed, no option was chosen"
	case db.ChatEndWillExplain:
		line = "\n(Dismissed, no option was chosen; what to do instead is to be explained in the thread"
	}
	if p.Ended.Why != "" {
		line += ": " + p.Ended.Why
	}
	return line + ")"
}
