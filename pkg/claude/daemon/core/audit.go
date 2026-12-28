package core

import "strings"

// AuditClip trims and length-caps a free-text value for the Detail
// column / a label, collapsing whitespace so a multi-line message body
// reads as one symbolic line.
func AuditClip(s string, max int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}
