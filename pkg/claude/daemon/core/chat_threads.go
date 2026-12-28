package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ChatAnswerable: the message is a post in the chat, so that a reply to it is an
// answer in the thread, also to the operator.
func ChatAnswerable(messageID int64) bool {
	if cfg, _ := config.Load(); !cfg.ChatEnabled() {
		return false
	}
	p, err := db.ChatPostOfMessage(messageID)
	return err == nil && p != nil
}
