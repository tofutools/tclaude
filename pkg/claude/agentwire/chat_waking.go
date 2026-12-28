package agentwire

import (
	"regexp"
	"strings"
)

// The words that a post can begin with to choose whom it wakes.
const (
	// ChatSilent wakes nobody.
	ChatSilent = "silent"
	// ChatOnly wakes those whom the post names or asks, and nobody else of its thread.
	ChatOnly = "only"
)

var chatWakingPattern = regexp.MustCompile(`(?i)^\s*@(` + ChatSilent + `|` + ChatOnly + `)`)

// ChatWaking returns the word that the post begins with, "" for none, and the post with that word
// blanked, as it names nobody. Anywhere else in a post the word means nothing.
func ChatWaking(body string) (word, rest string) {
	at := chatWakingPattern.FindStringSubmatchIndex(body)
	if at == nil || !ChatNameEnds(body[at[1]:]) {
		return "", body
	}
	return strings.ToLower(body[at[2]:at[3]]), strings.Repeat(" ", at[1]) + body[at[1]:]
}
