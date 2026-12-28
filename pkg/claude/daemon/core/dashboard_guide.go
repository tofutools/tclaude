package core

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// GuideText keeps printable text only (newlines become spaces), trimmed and
// clipped to max bytes on a rune boundary. Everything an agent sends here is
// rendered as text by the dashboard; this bounds it and strips control bytes.
func GuideText(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsPrint(r):
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if len(out) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = out[:cut]
	}
	return out
}
