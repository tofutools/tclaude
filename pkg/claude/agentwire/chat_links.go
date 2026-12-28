package agentwire

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// ChatLink is a channel that a post names with "#", for one reader: only those that they
// can read are told of. Text is what stands after the "#" in the post, folded; Name and
// Group are what the channel is called now.
type ChatLink struct {
	Text       string `json:"text"`
	ID         string `json:"id"`
	Address    string `json:"address"`
	Name       string `json:"name"`
	Group      string `json:"group"`
	NoGroup    bool   `json:"no_group,omitempty"`
	Kind       string `json:"kind"`
	Private    bool   `json:"private,omitempty"`
	ArchivedAt string `json:"archived_at,omitempty"`
}

// ChatFold is the form in which names in the chat are compared.
func ChatFold(name string) string { return norm.NFC.String(strings.ToLower(name)) }

// ChatNameEnds reports whether a name can end in front of rest: "@ann-b" and
// "@ann.example" name no Ann, "@ann." does.
func ChatNameEnds(rest string) bool {
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	r, n := utf8.DecodeRuneInString(rest)
	if n == 0 {
		return true
	}
	if r == '-' || r == '.' || r == '/' || r == '@' {
		next, n := utf8.DecodeRuneInString(rest[n:])
		return n == 0 || !word(next)
	}
	return !word(r)
}

var chatFencePattern = regexp.MustCompile("^ {0,3}(?:(```+)[^`]*|(~~~+).*)$")

// ChatWithoutCode is a post with its code blocks and code spans blanked, in which a name
// means nobody. Every byte outside of them stays at its place.
func ChatWithoutCode(body string) string {
	out := []byte(body)
	fence, paragraph, at := "", 0, 0
	for line := range strings.Lines(body) {
		from := at
		at += len(line)
		text := strings.TrimRight(line, "\r\n")
		m := chatFencePattern.FindStringSubmatch(text)
		if m == nil && fence == "" {
			if strings.TrimSpace(text) == "" {
				// A code span ends with its paragraph.
				blankCodeSpans(out[paragraph:from])
				paragraph = at
			}
			continue
		}
		blankCodeSpans(out[paragraph:from])
		paragraph = at
		for i := from; i < at; i++ {
			out[i] = '\n'
		}
		if m == nil {
			continue
		}
		if mark := m[1] + m[2]; fence == "" {
			fence = mark
		} else if strings.HasPrefix(mark, fence) && strings.HasSuffix(strings.TrimRight(text, " \t"), mark) {
			fence = ""
		}
	}
	blankCodeSpans(out[paragraph:])
	return string(out)
}

func blankCodeSpans(text []byte) {
	ticks := func(i int) (n int) {
		for i+n < len(text) && text[i+n] == '`' {
			n++
		}
		return n
	}
	// The runs from a place on, by length, are looked for once: many that never close
	// must not each read all of the rest.
	last := map[int]int{}
	for i := 0; i < len(text); {
		n := ticks(i)
		if n > 0 {
			last[n] = i
		}
		i += max(n, 1)
	}
	for i := 0; i < len(text); {
		n := ticks(i)
		if n == 0 || last[n] <= i {
			i += max(n, 1)
			continue
		}
		end := i + n
		for m := ticks(end); m != n; m = ticks(end) {
			end += max(m, 1)
		}
		for ; i < end+n; i++ {
			text[i] = '`'
		}
	}
}

// ChatLinkAt is a "#name" in a post, from the "#" to the end of the name.
type ChatLinkAt struct {
	Start, End int
	Text       string
}

// FindChatLinks finds the channels of these names, which are folded, in a post. The
// longest name wins. What only looks like one, as in code, an address or "C#", is none.
func FindChatLinks(body string, names []string) (found []ChatLinkAt) {
	if len(names) == 0 || !strings.Contains(body, "#") {
		return nil
	}
	names = slices.Clone(names)
	slices.Sort(names)
	text := ChatWithoutCode(body)
	for i := 0; i < len(text); i++ {
		if text[i] != '#' || !chatLinkBegins(text[:i]) {
			continue
		}
		end, name := 0, ""
		rest := text[i+1:]
		for n := 0; n < len(rest); {
			_, size := utf8.DecodeRuneInString(rest[n:])
			n += size
			next, _ := utf8.DecodeRuneInString(rest[n:])
			if unicode.IsMark(next) {
				// It belongs to the letter before it.
				continue
			}
			typed := ChatFold(rest[:n])
			at, is := slices.BinarySearch(names, typed)
			if is && ChatNameEnds(rest[n:]) {
				end, name = n, typed
			}
			if at == len(names) || !strings.HasPrefix(names[at], typed) {
				break
			}
		}
		if end > 0 {
			found = append(found, ChatLinkAt{Start: i, End: i + 1 + end, Text: name})
			i += end
		}
	}
	return found
}

func chatLinkBegins(before string) bool {
	r, n := utf8.DecodeLastRuneInString(before)
	if n == 0 {
		return true
	}
	if r == '(' && strings.HasSuffix(before, "](") {
		// Where a Markdown link leads to.
		return false
	}
	return !strings.ContainsRune("_./@`#\\&=?", r) && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
}

// ChatBodyWithAddresses puts the address behind each channel that a post names, once, for
// a reader who works with addresses.
func ChatBodyWithAddresses(body string, links []ChatLink) string {
	address := map[string]string{}
	var names []string
	for _, l := range links {
		address[l.Text] = l.Address
		names = append(names, l.Text)
	}
	var out strings.Builder
	from := 0
	for _, at := range FindChatLinks(body, names) {
		if address[at.Text] == "" {
			continue
		}
		out.WriteString(body[from:at.End] + " (" + address[at.Text] + ")")
		from = at.End
		delete(address, at.Text)
	}
	return out.String() + body[from:]
}
