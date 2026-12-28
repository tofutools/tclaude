package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
)

// ExportChatHeader says in the answer to an export what it took of the chat.
const ExportChatHeader = "X-Tclaude-Export-Chat"

// ImportedChatText is what an import says of the chat it brings, "" for none.
func ImportedChatText(exp *groupexport.Export) string {
	if exp.Chat == nil {
		return ""
	}
	return exp.Chat.Summary()
}
