package db

import (
	"regexp"
	"strings"
)

// generatedAgentNameRe matches session.FreeFloatingAgentName.
var generatedAgentNameRe = regexp.MustCompile(
	`^(?:(?:session-)?[0-9]{8}-[0-9]{6}|[0-9]{8}-[0-9]{4})-[a-zA-Z0-9]{1,8}$`,
)

// IsGeneratedAgentName reports whether name is the one that a session without a name gets, from the
// time and its agent's id.
func IsGeneratedAgentName(name string) bool {
	return generatedAgentNameRe.MatchString(strings.TrimSpace(name))
}

// AgentDisplayTitle applies the canonical precedence for an agent's readable
// name from already-loaded identity parts. Keeping the pure rule beside the DB
// row types lets transactional writers and higher-level listing surfaces share
// it without creating an import cycle.
func AgentDisplayTitle(row *ConvIndexRow, pendingName string) string {
	if row != nil && row.CustomTitle != "" {
		return row.CustomTitle
	}
	if pendingName != "" {
		return pendingName
	}
	if row != nil && row.Summary != "" {
		return row.Summary
	}
	if row != nil {
		return row.FirstPrompt
	}
	return ""
}
