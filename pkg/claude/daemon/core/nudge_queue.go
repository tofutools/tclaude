package core

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const RegularAgentMessageQueueLimit = 10

func AgentMessageQueueFull(err error) (*db.AgentMessageQueueFullError, bool) {
	var full *db.AgentMessageQueueFullError
	ok := errors.As(err, &full)
	return full, ok
}

func QueueFullHint(pending, limit int) string {
	return fmt.Sprintf("target message backlog is full (%d/%d unprocessed regular messages); no message was queued. Wait for the target to process or read pending messages, then retry", pending, limit)
}

func WriteQueueFull(w http.ResponseWriter, target string, full *db.AgentMessageQueueFullError) {
	WriteJSON(w, http.StatusTooManyRequests, map[string]any{
		"error":     QueueFullHint(full.Pending, full.Limit),
		"code":      "queue_full",
		"target":    target,
		"pending":   full.Pending,
		"limit":     full.Limit,
		"retryable": true,
	})
}
