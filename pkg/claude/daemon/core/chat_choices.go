package core

import (
	"fmt"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ChatOptionLines are the options of a question as an agent reads them, with the
// command that picks when it is the one asked, and that it is to wait when an explanation follows;
// "" for any other post. target is what the
// command takes for the channel.
func ChatOptionLines(p *db.ChatPost, reader, target string) (out string) {
	var b strings.Builder
	if p.EndsToExplain() && p.Author != reader {
		return "\n(" + agentwire.ChatWaitToHear + ")"
	}
	if p.IsEnded() {
		defer func() { out += chatEndedLine(p) }()
	}
	if p.Choices == nil {
		return ""
	}
	for i, o := range p.Choices.Options {
		fmt.Fprintf(&b, "\n%d. %s", i+1, o.Label)
		if o.Descr != "" {
			b.WriteString(": " + o.Descr)
		}
		if p.Choices.Recommend == i+1 {
			b.WriteString(" (recommended)")
		}
	}
	if reader == "" || p.Asks != reader || p.IsEnded() {
		return b.String()
	}
	several := ""
	if p.Choices.Multi {
		several = ", or several: --pick 1,2"
	}
	fmt.Fprintf(&b, "\nPick with: tclaude agent message %s --thread %s --pick 1%s. Or answer in words. To pick none: tclaude agent chat withdraw %s", target, p.Thread(), several, p.ID)
	return b.String()
}

// MailOptionLines are the options of a direct message that asks, or how to confirm what it
// proposes as done.
func MailOptionLines(m *db.AgentMessage) string {
	if m.Body == "" || m.ToAgent == "" || !ChatEnabled() {
		return ""
	}
	p, err := db.ChatPostOfMessage(m.ID)
	if err != nil || p == nil {
		return ""
	}
	if to, err := db.ChatPostConfirmer(p); err == nil && to == m.ToAgent {
		return "\nThe thread is proposed as done, and you confirm. Do it " + ChatConfirmWith(p.Thread())
	}
	return ChatOptionLines(p, m.ToAgent, "dm:"+p.Author)
}
