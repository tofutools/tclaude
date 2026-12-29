package agentwire

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

// ChatText makes stored text safe to print: a post must not move the reader's
// cursor, recolour their terminal or turn the reading direction around. Emoji
// and their joiners stay.
func ChatText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Bidi_Control, r) && r != '\u200e' && r != '\u200f' {
			return -1
		}
		return r
	}, s)
}

// ChatLine is ChatText on one line.
func ChatLine(s string) string { return strings.Join(strings.Fields(ChatText(s)), " ") }

func ChatTime(s string) string {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return at.Local().Format("2006-01-02 15:04")
}

// ChatSeenFlag goes into a printed command for an answer: the number of the newest post of the
// thread that whoever reads the command has seen then, or nothing with 0.
func ChatSeenFlag(seq int64) string {
	if seq <= 0 {
		return ""
	}
	return fmt.Sprintf(" --seen %d", seq)
}
