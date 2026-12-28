package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ChatStartPlace is where the thread with an agent's task goes.
type ChatStartPlace struct {
	// Channel is nil for no thread.
	Channel *db.ChatChannel
	// Thread is the one that is there already, "" for a new one.
	Thread string
	// LetIn: the agent can read there only once it is let in.
	LetIn bool
	// Default: the request leaves it to the group.
	Default bool
}

const ChatIsOff = "the chat is off"
