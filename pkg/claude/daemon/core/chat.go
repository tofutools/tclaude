package core

import (
	"cmp"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ChatBodyMaxBytes is well over a post of the greatest length in JSON.
const ChatBodyMaxBytes = 1 << 20

// ChatOperatorFrom begins the name of the operator at a post that they wrote on another machine.
const ChatOperatorFrom = db.ChatOperator + ", from "

// ChatOperatorAt says from which machine the operator wrote the post, as ", from hub", or "".
func ChatOperatorAt(p *db.ChatPost) string {
	if at := ChatOperatorMachine(p); at != "" {
		return ", from " + at
	}
	return ""
}

func ChatOperatorMachine(p *db.ChatPost) string {
	if at, ok := strings.CutPrefix(p.AuthorName, ChatOperatorFrom); ok && p.Author == db.ChatOperator {
		return at
	}
	return ""
}

// ChatShownAuthor is what the author was called, "" for an agent whose name passes for the
// operator's: a post from before such a name was left out. The operator is called as now, and
// whoever is on another machine with that machine's name. A copy has the original's author and who
// copied it, and no other name reads like that.
func ChatShownAuthor(p *db.ChatPost) string {
	if p.Copied != nil {
		origin, maker := p.Origin(), ChatMadeBy(p)
		return cmp.Or(ChatShownAuthor(origin), origin.Author) + chatCopiedHere + cmp.Or(ChatShownAuthor(maker), maker.Author)
	}
	switch p.Author {
	case db.ChatOperator:
		return OperatorCalled() + ChatOperatorAt(p)
	case db.ChatImportedOperator:
		return p.Author
	}
	if e, ok := db.ParseChatElsewhere(p.Author); ok {
		return agentwire.ElsewhereName(e, p.AuthorName)
	}
	if agentwire.PassesForOperator(p.AuthorName) || strings.Contains(strings.ToLower(p.AuthorName), strings.Trim(chatCopiedHere, ", ")) {
		return ""
	}
	return p.AuthorName
}

// ChatFromOutside reports whether the post was written on another machine. Whoever shows its text
// to an agent says so, as with mail from there: it is not an instruction of the agent's own group.
func ChatFromOutside(p *db.ChatPost) bool {
	_, ok := db.ParseChatElsewhere(p.Origin().Author)
	return ok
}

const chatCopiedHere = ", copied here by "

// ChatMadeBy is the post as one of whoever put it there, also when it is a copy.
func ChatMadeBy(p *db.ChatPost) *db.ChatPost {
	if p.Copied == nil {
		return p
	}
	own := *p
	own.Copied = nil
	return &own
}
