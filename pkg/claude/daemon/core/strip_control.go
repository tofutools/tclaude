package core

import (
	"strings"
	"unicode"
)

// StripControl drops control characters from untrusted request text before it
// is embedded in a human-facing audit detail line.
func StripControl(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}
