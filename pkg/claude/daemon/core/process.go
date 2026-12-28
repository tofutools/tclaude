package core

import (
	"strings"
)

// RoleLabelMatches reports whether two role labels are the same, the
// case-insensitive trimmed-equality rule the work-pattern --role routing uses
// (messages_send.go). Extracted so the process phase-role matcher and the message
// router share ONE rule rather than inventing a second.
func RoleLabelMatches(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
