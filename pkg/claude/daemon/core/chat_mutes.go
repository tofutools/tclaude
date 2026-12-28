package core

import (
	"log/slog"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// EndChatMutes ends the mutes whose time is up. The push sender's loop calls it, before the
// pushes of posts, which a mute holds back.
func EndChatMutes(now time.Time) {
	if err := db.EndChatMutes(now); err != nil {
		slog.Warn("chat: ending the mutes whose time is up", "err", err)
	}
}
