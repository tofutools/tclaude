package core

import (
	"log/slog"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ChatAgentName is the name that an agent has everywhere in tclaude, "" for
// none and for one that would pass for the operator.
func ChatAgentName(conv string) string {
	if name := agentwire.CachedTitle(conv); name != agentwire.UnknownTitle && !agentwire.PassesForOperator(name) {
		return name
	}
	return ""
}

// ChatParticipantName is what a participant is called now, its id when it has
// no name.
func ChatParticipantName(id string) string {
	switch id {
	case db.ChatSteward:
		return "Steward"
	case db.ChatOperator:
		return OperatorCalled()
	}
	if e, ok := db.ParseChatElsewhere(id); ok {
		name, err := db.ChatNameElsewhere(id)
		if err != nil {
			slog.Warn("chat: the name of an agent on another machine could not be read", "participant", id, "error", err)
		}
		if name == "" {
			// Named here, and never wrote.
			name = chatNameInCatalog(e)
		}
		return agentwire.ElsewhereName(e, name)
	}
	if !strings.HasPrefix(id, "agt_") {
		return id
	}
	if conv, err := db.CurrentConvForAgent(id); err == nil && conv != "" {
		if name := ChatAgentName(conv); name != "" {
			return name
		}
	}
	return id
}
