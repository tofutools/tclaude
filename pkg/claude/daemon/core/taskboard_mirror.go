package core

import (
	"unicode/utf8"
)

// TruncateBytes cuts s to at most n bytes on a rune boundary.
func TruncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

const MirrorActorOperator = "human:operator"

const MirrorActorSystem = "system"
