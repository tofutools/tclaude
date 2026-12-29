package agentwire

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A post can cover what gives something away. ||A few words|| are covered in their sentence, and a
// line that begins with "spoiler>" covers all that follows, up to a line "spoiler<" or to the end,
// under the title after it; the files of the post are covered along with it. Agents read the
// text as it was written. In code and in the rows of a table the marks mean nothing, and
// neither do two bars with a space inside or a word outside, as in a || b. In a quote such a line
// covers what is left of the quote. The dashboard's
// chat-spoiler-text.js goes by the same rule, and testdata/chat_spoilers.json is for both.

// ChatSpoilerWord stands where words are left out.
const ChatSpoilerWord = "(spoiler)"

var (
	chatSpoilerBegins = regexp.MustCompile(`(?i)^ {0,3}((?:> {0,3})*)spoiler>(?:[ \t]+(.*?))?[ \t]*$`)
	chatSpoilerEnds   = regexp.MustCompile(`(?i)^ {0,3}(?:> {0,3})*spoiler<[ \t]*$`)
	chatQuoted        = regexp.MustCompile(`^ {0,3}(?:> {0,3})*`)
	// Code can begin on the first line of a list's item, and in a quote.
	chatFence    = regexp.MustCompile("^((?:[ \t]*(?:[-*+]|[0-9]{1,9}[.)])[ \t]+|[ \t]*> ?)*)[ \t]*(```+|~~~+)(.*)$")
	chatTableRow = regexp.MustCompile(`^\s*\|(?:[^|]|$)`)
)

// ChatSpoiler is a covered piece of a text: its bytes From to To, with the marks. In a line that
// covers what follows, Title is that line's.
type ChatSpoiler struct {
	From, To int
	Block    bool
	Title    string
}

// Shown is what stands in its place where a text is shown short.
func (s ChatSpoiler) Shown() string {
	if s.Title != "" {
		return "Spoiler: " + s.Title
	}
	return ChatSpoilerWord
}

// ChatSpoilers finds the covered pieces of a post, in their order.
func ChatSpoilers(body string) []ChatSpoiler {
	if !strings.Contains(body, "||") && !strings.Contains(strings.ToLower(body), "spoiler>") {
		return nil
	}
	var out []ChatSpoiler
	open, quoted, at := -1, 0, 0 // open is the place in out of the one that lines still belong to, in so many quotes
	fence, within := "", false   // within: of an item or a quote, with which it ends
	for line := range strings.SplitAfterSeq(body, "\n") {
		text := strings.TrimRight(line, "\r\n")
		from := at
		at += len(line)
		if open >= 0 && strings.Count(chatQuoted.FindString(text), ">") < quoted {
			out[open].To, open, fence = len(strings.TrimRight(body[:from], "\r\n")), -1, ""
		}
		if within && text != "" && !strings.ContainsRune(" \t>", rune(text[0])) {
			fence, within = "", false
		}
		if m := chatFence.FindStringSubmatch(text); m != nil {
			switch {
			case fence == "" && (m[2][0] == '~' || !strings.Contains(m[3], "`")):
				fence, within = m[2], m[1] != ""
				continue
			case fence != "" && strings.Trim(m[1], " \t>") == "" && m[2][0] == fence[0] && len(m[2]) >= len(fence) && strings.TrimSpace(m[3]) == "":
				fence, within = "", false
				continue
			}
		}
		if fence != "" {
			continue
		}
		if open >= 0 {
			if chatSpoilerEnds.MatchString(text) {
				out[open].To, open = from+len(text), -1
			}
			continue
		}
		if m := chatSpoilerBegins.FindStringSubmatch(text); m != nil {
			open, quoted = len(out), strings.Count(m[1], ">")
			out = append(out, ChatSpoiler{From: from, To: len(body), Block: true, Title: m[2]})
			continue
		}
		if !chatTableRow.MatchString(text) {
			out = chatSpoilersIn(out, text, from)
		}
	}
	return out
}

// chatSpoilersIn adds the covered words of a line that begins at from.
func chatSpoilersIn(out []ChatSpoiler, line string, from int) []ChatSpoiler {
	begun := -1
	for i := 0; i < len(line); {
		switch {
		case line[i] == '\\' && i+1 < len(line):
			_, size := utf8.DecodeRuneInString(line[i+1:])
			i += 1 + size
		case line[i] == '`':
			i = chatCodeEnd(line, i)
		case strings.HasPrefix(line[i:], "||"):
			end := i
			for end < len(line) && line[end] == '|' {
				end++
			}
			before, _ := utf8.DecodeLastRuneInString(line[:i])
			after, _ := utf8.DecodeRuneInString(line[end:])
			switch {
			case end-i != 2:
				begun = -1
			case begun >= 0 && !unicode.IsSpace(before) && (end == len(line) || !chatWordRune(after)):
				out, begun = append(out, ChatSpoiler{From: from + begun, To: from + end}), -1
			case end < len(line) && !unicode.IsSpace(after) && (i == 0 || !chatWordRune(before)):
				begun = i
			default:
				begun = -1
			}
			i = end
		default:
			i++
		}
	}
	return out
}

func chatWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

// chatCodeEnd is where the code ends that begins with the backticks at i, or where they end.
func chatCodeEnd(line string, i int) int {
	begun := i
	for i < len(line) && line[i] == '`' {
		i++
	}
	ticks, after := i-begun, i
	for i < len(line) {
		if line[i] != '`' {
			i++
			continue
		}
		from := i
		for i < len(line) && line[i] == '`' {
			i++
		}
		if i-from == ticks {
			return i
		}
	}
	return after
}

// ChatWithoutSpoilers is the text for where it is shown short, with nothing of what is covered.
func ChatWithoutSpoilers(body string) string {
	found := ChatSpoilers(body)
	if len(found) == 0 {
		return body
	}
	var b strings.Builder
	at := 0
	for _, s := range found {
		b.WriteString(body[at:s.From])
		b.WriteString(s.Shown())
		at = s.To
	}
	b.WriteString(body[at:])
	return b.String()
}

// ChatCoversFiles reports whether the post covers its files, as a line that covers what follows does.
func ChatCoversFiles(body string) bool {
	return slices.ContainsFunc(ChatSpoilers(body), func(s ChatSpoiler) bool { return s.Block })
}
