// Package filelink is what the daemon and the `tclaude agent notify-human` CLI
// share about files a notification names by path: which parts of the text are
// file links (Find), and how a sender proves it can read such a file without
// the daemon telling it anything about the file (Prove).
package filelink

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Link is one file link in a text: text[Start:End] is what it covers. Label is
// the link text of a Markdown link, "" for a path or file:// URL written out.
type Link struct {
	Start, End int
	Label      string
	Path       string
}

// maxPathBytes also bounds what a message stores and every dashboard poll sends.
const maxPathBytes = 1024

var (
	webURL       = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
	markdownLink = regexp.MustCompile("(?i)\\[([^\\[\\]\\n]+)\\]\\((?:<([^<>\\n]+)>|([^\\s<>]+?))\\)")
	codeSpan     = regexp.MustCompile("`([^`\\n]+)`")
	fileURL      = regexp.MustCompile("(?i)file://(?:localhost)?/[^\\s\"'<>`“”]+")
	rawPath      = regexp.MustCompile("/[^\\s\"'<>`“”]+")
)

// Find returns the file links of a text in order. It reads only the text, never
// the disk. A link is a Markdown link to a file:// URL or an absolute path, a
// file:// URL, or an absolute path of at least two parts; a path with spaces
// counts inside a code span or a Markdown link's <…>.
func Find(text string) []Link {
	var links []Link
	taken := webURL.FindAllStringIndex(text, -1)
	overlaps := func(start, end int) bool {
		for _, t := range taken {
			if start < t[1] && t[0] < end {
				return true
			}
		}
		return false
	}
	add := func(start, end int, label, path string) {
		taken = append(taken, []int{start, end})
		links = append(links, Link{Start: start, End: end, Label: label, Path: path})
	}

	for _, m := range markdownLink.FindAllStringSubmatchIndex(text, -1) {
		if overlaps(m[0], m[1]) {
			continue
		}
		start, end := m[4], m[5]
		if start < 0 {
			start = m[6]
			end = closeParen(text, m[6], m[7])
		}
		label := strings.TrimSpace(text[m[2]:m[3]])
		path, ok := target(text[start:end])
		if !ok || label == "" || spoofs(label) {
			continue
		}
		stop := end + 1 // the closing parenthesis
		if m[4] >= 0 {
			stop = m[1]
		}
		add(m[0], stop, label, path)
	}
	for _, m := range codeSpan.FindAllStringSubmatchIndex(text, -1) {
		inner := text[m[2]:m[3]]
		if path, ok := target(inner); ok && !overlaps(m[2], m[3]) && deep(path) {
			add(m[2], m[3], "", path)
		} else {
			// A command line in a code span names no file to download.
			taken = append(taken, []int{m[0], m[1]})
		}
	}
	for _, m := range fileURL.FindAllStringIndex(text, -1) {
		raw := trimPunctuation(text[m[0]:m[1]])
		if path, ok := target(raw); ok && !overlaps(m[0], m[0]+len(raw)) {
			add(m[0], m[0]+len(raw), "", path)
		}
	}
	for _, m := range rawPath.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:m[0]])
		if m[0] > 0 && !unicode.IsSpace(before) && !strings.ContainsRune("([{\"'<>=*_“‘", before) {
			continue
		}
		raw := text[m[0]:m[1]]
		if before == '*' || before == '_' {
			raw = strings.TrimRight(trimPunctuation(raw), string(before))
		}
		raw = trimPunctuation(raw)
		if path, ok := target(raw); ok && deep(path) && !overlaps(m[0], m[0]+len(raw)) {
			add(m[0], m[0]+len(raw), "", path)
		}
	}
	for i := 1; i < len(links); i++ {
		for j := i; j > 0 && links[j].Start < links[j-1].Start; j-- {
			links[j], links[j-1] = links[j-1], links[j]
		}
	}
	return links
}

// Paths returns the distinct paths of links in order: the first max of them,
// and the ones past it.
func Paths(links []Link, max int) (kept, over []string) {
	seen := map[string]bool{}
	for _, l := range links {
		if seen[l.Path] {
			continue
		}
		seen[l.Path] = true
		if len(kept) < max {
			kept = append(kept, l.Path)
		} else {
			over = append(over, l.Path)
		}
	}
	return kept, over
}

// closeParen widens a Markdown destination over balanced parentheses, so
// [x](/a/film(1).mp4) keeps its closing one.
func closeParen(text string, start, end int) int {
	depth := 0
	for i := start; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return i
			}
			depth--
		case ' ', '\t', '\n', '<', '>':
			return end
		}
	}
	return end
}

// target is the absolute local path a file:// URL or a path names.
func target(raw string) (string, bool) {
	path := raw
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "file://") {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
			return "", false
		}
		// '?' and '#' written out are part of a file's name far more often
		// than a query: file URLs have none.
		path = u.Path
		if u.RawQuery != "" || u.Fragment != "" {
			return "", false
		}
	}
	return path, showable(path)
}

// Clean reports whether path is one a proof may name: absolute, with no "." or
// ".." part, and safe to show.
func Clean(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && showable(path)
}

func showable(path string) bool {
	if len(path) < 2 || path[0] != '/' || path[1] == '/' || strings.HasSuffix(path, "/") ||
		len(path) > maxPathBytes || !utf8.ValidString(path) {
		return false
	}
	for _, r := range path {
		// Control and format characters (bidi overrides, zero-width ones)
		// could make the shown path read as another.
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

// deep reports whether path has at least two parts: "/compact" in prose is a
// command, not a file.
func deep(path string) bool { return strings.Contains(path[1:], "/") }

// spoofs reports whether a label could reorder or hide the text around it.
// Joiners stay allowed: emoji use them.
func spoofs(label string) bool {
	return strings.ContainsFunc(label, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
	})
}

// trimPunctuation drops sentence punctuation and unbalanced closing brackets
// off the end, as the terminals' trimPathPunctuation does.
func trimPunctuation(raw string) string {
	for len(raw) > 1 {
		last := raw[len(raw)-1]
		if strings.IndexByte(".,;:!?", last) >= 0 {
			raw = raw[:len(raw)-1]
			continue
		}
		if i := strings.IndexByte(")]}", last); i >= 0 &&
			strings.Count(raw, string(last)) > strings.Count(raw, string("([{"[i])) {
			raw = raw[:len(raw)-1]
			continue
		}
		short := strings.TrimSuffix(strings.TrimSuffix(raw, "’"), "…")
		if short == raw {
			break
		}
		raw = short
	}
	return raw
}
