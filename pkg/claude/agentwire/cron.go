package agentwire

import (
	"unicode/utf8"
)

// Truncate shortens s to at most n bytes, ending in "..." when it cuts. It
// cuts on a rune boundary, so a multi-byte character at the cut is dropped
// whole rather than split into invalid UTF-8.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 3 {
		return s[:runeBoundary(s, n)]
	}
	return s[:runeBoundary(s, n-3)] + "..."
}

// runeBoundary is the largest index at most i that starts a rune in s.
func runeBoundary(s string, i int) int {
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}
