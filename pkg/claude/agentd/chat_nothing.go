package agentd

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

// A post says something: names alone are not a message. dashboard/js/chat-tab-nothing.js
// has the same rule for the field, and testdata/chat-nothing.json the cases of both.

var (
	chatFencePattern = regexp.MustCompile("^[\\s>]*(?:[-*+]\\s+)?(?:`{3,}|~{3,})[^`]*$")
	chatBoxPattern   = regexp.MustCompile(`([-*+.)])[ \t]+\[[ xX]\]`)
	chatBarePattern  = regexp.MustCompile(`^(?:[,;:]+|>*(?:[-*+]|#{1,6})?)$`)
	// Without a blank after it a number is an answer.
	chatNumberPattern = regexp.MustCompile(`(^|[\s>])[0-9]{1,9}[.)]\s`)
	chatAnyName       = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]*`)
)

// chatSaysNothing: the text has nothing but blanks, names, and the marks of a list, a quote
// or a block of code with nothing in them. Whatever word follows an "@" is a name, and names
// are those that have more than one word. named are the ones it has.
func chatSaysNothing(text string, names []string) (nothing bool, named []string) {
	var rest strings.Builder
	prev := ' '
	for len(text) > 0 {
		r, n := utf8.DecodeRuneInString(text)
		if r == '@' && !strings.ContainsRune("_/.@`", prev) && !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
			after := text[n:]
			length := len(chatAnyName.FindString(after))
			for _, name := range names {
				if len(name) > length && len(after) >= len(name) && strings.EqualFold(after[:len(name)], name) && agentwire.ChatNameEnds(after[len(name):]) {
					length = len(name)
				}
			}
			if length > 0 {
				if name := text[:n+length]; !slices.Contains(named, name) {
					named = append(named, name)
				}
				rest.WriteByte(' ')
				text, prev = after[length:], 'a'
				continue
			}
		}
		if r == '\n' || r == '\t' || !unicode.In(r, unicode.Cf, unicode.Cc) {
			rest.WriteRune(r)
		}
		text, prev = text[n:], r
	}
	for line := range strings.SplitSeq(rest.String(), "\n") {
		if chatFencePattern.MatchString(line) {
			continue
		}
		for _, word := range strings.Fields(chatNumberPattern.ReplaceAllString(chatBoxPattern.ReplaceAllString(line, "$1 "), "$1 ")) {
			if !chatBarePattern.MatchString(word) {
				return false, nil
			}
		}
	}
	return true, named
}

// checkChatSays refuses such a post. who are those that it names, as far as they are known.
func checkChatSays(text string, who ...string) error {
	nothing, named := chatSaysNothing(text, who)
	switch {
	case !nothing:
		return nil
	case len(named) > 0:
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "the post has nothing but " + strings.Join(named, ", ") + ": add a message, or a file"}
	default:
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "the post is empty"}
	}
}
