package agentwire

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The words with an "@" that choose whom a post wakes, wherever they stand in it.
const (
	// ChatSilent wakes nobody.
	ChatSilent = "silent"
	// ChatOnly wakes those whom the post names or asks, and nobody else of its thread.
	ChatOnly = "only"
	// ChatSilentAndOnly is for a post with both, which nobody can send.
	ChatSilentAndOnly = "silent and only"
)

var (
	chatWakingPattern = regexp.MustCompile(`(?i)@(` + ChatSilent + `|` + ChatOnly + `)`)
	// Somebody else's words, and an address with what it is called.
	chatNotSaidPattern = regexp.MustCompile(`(?m)^[ \t]*(?:(?:[-*+]|[0-9]{1,9}[.)])[ \t]+)*>.*$|\[[^\[\]\n]*\](?:\((?:[^()\n]|\([^()\n]*\))*\)|\[[^\[\]\n]*\])|[A-Za-z][A-Za-z0-9+.-]*://\S+`)
)

// ChatNameBegins reports whether a name can begin with an "@" behind this text.
func ChatNameBegins(before string) bool {
	r, n := utf8.DecodeLastRuneInString(before)
	return n == 0 || !strings.ContainsRune("_/.@`", r) && !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// ChatWaking returns the word in the post that chooses whom it wakes, "" for none, and the post
// without these words, as they name nobody: with blanks for them. A word counts where a name does,
// but not in a quote or a link.
func ChatWaking(body string) (word, rest string) {
	if !chatWakingPattern.MatchString(body) {
		return "", body
	}
	text := ChatWithoutCode(body)
	said := chatNotSaidPattern.ReplaceAllStringFunc(text, func(not string) string { return strings.Repeat("`", len(not)) })
	out := []byte(body)
	for _, at := range chatWakingPattern.FindAllStringSubmatchIndex(text, -1) {
		one := strings.ToLower(text[at[2]:at[3]])
		if one != ChatSilent && one != ChatOnly || !ChatNameBegins(text[:at[0]]) || !ChatNameEnds(text[at[1]:]) {
			continue
		}
		switch {
		case said[at[0]] != '@':
		case word == "":
			word = one
		case word != one:
			word = ChatSilentAndOnly
		}
		for i := at[0]; i < at[1]; i++ {
			out[i] = ' '
		}
	}
	return word, string(out)
}
