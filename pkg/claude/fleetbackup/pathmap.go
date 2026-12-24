package fleetbackup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

// PathMap turns a path of the old machine into its place on this one. It only
// ever matches whole path parts: /home/al is not a part of /home/alice.
type PathMap struct {
	// pairs are the mapped folders, the longest first.
	pairs [][2]string
	// folders are directories whose entries are named after a working
	// folder, so that the names change with it.
	folders []renamedFolder
	// exact are whole values derived from a working folder, such as a hash.
	exact map[string]string
}

type renamedFolder struct {
	parent string // on the old machine
	names  map[string]string
}

// NewPathMap maps each folder to its new place. The same folder on both sides
// is allowed, and keeps what is below it from being moved by a shorter entry.
func NewPathMap(folders map[string]string) (*PathMap, error) {
	m := &PathMap{exact: map[string]string{}}
	for from, to := range folders {
		for _, p := range []string{from, to} {
			if !filepath.IsAbs(p) || filepath.Clean(p) == "/" {
				return nil, fmt.Errorf("cannot map %q to %q: both must be absolute folders", from, to)
			}
			if strings.ContainsFunc(p, func(r rune) bool { return r < ' ' || strings.ContainsRune("\"'\\", r) }) {
				return nil, fmt.Errorf("cannot map %q to %q: quotes and backslashes in a folder's name are not supported", from, to)
			}
		}
		m.pairs = append(m.pairs, [2]string{filepath.Clean(from), filepath.Clean(to)})
	}
	slices.SortFunc(m.pairs, func(a, b [2]string) int {
		if d := len(b[0]) - len(a[0]); d != 0 {
			return d
		}
		return strings.Compare(a[0], b[0])
	})
	return m, nil
}

// Same reports that every path stays what it is.
func (m *PathMap) Same() bool {
	return !slices.ContainsFunc(m.pairs, func(p [2]string) bool { return p[0] != p[1] })
}

// at maps what s starts with. It returns the new text and how much of s it
// replaces, or 0. ends says whether a folder's name ends before s[i].
func (m *PathMap) at(s string, ends func(s string, i int) bool) (string, int) {
	for _, f := range m.folders {
		rest, ok := strings.CutPrefix(s, f.parent+"/")
		if !ok {
			continue
		}
		name := rest
		if i := strings.IndexFunc(rest, func(r rune) bool { return r > 127 || !isNameByte(byte(r)) }); i >= 0 {
			name = rest[:i]
		}
		if to, ok := f.names[name]; ok {
			parent, _ := m.Path(f.parent)
			return parent + "/" + to, len(f.parent) + 1 + len(name)
		}
	}
	for _, p := range m.pairs {
		if strings.HasPrefix(s, p[0]) && ends(s, len(p[0])) {
			return p[1], len(p[0])
		}
	}
	return "", 0
}

// Path maps a value that is a path, and reports whether it changed.
func (m *PathMap) Path(s string) (string, bool) {
	if to, ok := m.exact[s]; ok {
		return to, to != s
	}
	if !strings.HasPrefix(s, "/") {
		return s, false
	}
	to, n := m.at(s, func(s string, i int) bool { return i == len(s) || s[i] == '/' })
	if n == 0 {
		return s, false
	}
	to += s[n:]
	return to, to != s
}

// Text maps every path in a value that holds more than one path, such as a
// command or a search path.
func (m *PathMap) Text(s string) (string, bool) {
	if !m.touches(s) {
		return s, false
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '/' && (i == 0 || !isNameByte(s[i-1])) {
			if to, n := m.at(s[i:], func(s string, i int) bool { return i == len(s) || !isNameByte(s[i]) }); n > 0 {
				b.WriteString(to)
				i += n
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String(), b.String() != s
}

// touches is a cheap test for text that cannot hold a mapped path.
func (m *PathMap) touches(s string) bool {
	return slices.ContainsFunc(m.pairs, func(p [2]string) bool { return strings.Contains(s, p[0]) })
}

// isNameByte reports whether b continues a file name. Everything outside
// ASCII does.
func isNameByte(b byte) bool {
	return b >= 0x80 || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
		strings.IndexByte("._-+@~%", b) >= 0
}

// proseKeys hold what somebody wrote. A text may start with a path.
var proseKeys = []string{
	"initial_message", "instructions", "startup_context", "profile_context", "group_context",
	"prompt", "body", "message", "text", "content", "descr", "description", "title", "brief", "summary",
}

// textKeys hold text with paths in it: environment values and commands.
var textKeys = []string{"value", "script", "command"}

// JSON maps the paths in a JSON document: strings and object keys that are a
// path, and the paths in environment values and commands. Every other byte
// stays as it is.
func (m *PathMap) JSON(raw string) (string, bool, error) {
	if !m.touches(raw) && len(m.exact) == 0 {
		return raw, false, nil
	}
	out, changed, err := editJSON([]byte(raw), func(path []string, isKey bool, s string) string {
		name := ""
		if !isKey {
			name = lastName(path)
		}
		switch {
		case slices.Contains(proseKeys, name):
		case slices.Contains(textKeys, name):
			s, _ = m.Text(s)
		case len(s) > 1 && (s[0] == '{' || s[0] == '['):
			// JSON inside a string.
			if inner, ok, err := m.JSON(s); err == nil && ok {
				s = inner
			}
		default:
			s, _ = m.Path(s)
		}
		return s
	})
	return string(out), changed, err
}

// lastName is the innermost object key that names a value. A list's elements
// have the list's name.
func lastName(path []string) string {
	for _, p := range slices.Backward(path) {
		if p != "[]" {
			return p
		}
	}
	return ""
}

// editJSON passes each string in raw to edit, with the keys that lead to it
// ("[]" for a list), and replaces those that come back changed.
func editJSON(raw []byte, edit func(path []string, isKey bool, s string) string) ([]byte, bool, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	type frame struct{ object, wantKey bool }
	var frames []frame
	var path []string
	var out bytes.Buffer
	copied, changed := 0, false
	for {
		start := int(dec.InputOffset())
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return raw, false, err
		}
		end := int(dec.InputOffset())
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			frames, path = frames[:len(frames)-1], path[:len(path)-1]
		} else {
			isKey := len(frames) > 0 && frames[len(frames)-1].wantKey
			if s, ok := tok.(string); ok {
				if to := edit(path, isKey, s); to != s {
					start += bytes.IndexByte(raw[start:end], '"')
					out.Write(raw[copied:start])
					out.WriteString(quoteJSON(to))
					copied, changed = end, true
				}
				if isKey {
					frames[len(frames)-1].wantKey = false
					path[len(path)-1] = s
					continue
				}
			}
			if d, ok := tok.(json.Delim); ok {
				frames = append(frames, frame{object: d == '{', wantKey: d == '{'})
				name := "[]"
				if d == '{' {
					name = ""
				}
				path = append(path, name)
				continue
			}
		}
		// A value ended; in an object a key follows.
		if len(frames) > 0 && frames[len(frames)-1].object {
			frames[len(frames)-1].wantKey = true
		}
	}
	if len(frames) > 0 {
		return raw, false, io.ErrUnexpectedEOF
	}
	if !changed {
		return raw, false, nil
	}
	out.Write(raw[copied:])
	return out.Bytes(), true, nil
}

func quoteJSON(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // A string always encodes.
	return strings.TrimSuffix(b.String(), "\n")
}

// Settings maps the paths in the quoted strings of a settings file, in JSON
// (with or without comments) or TOML, and leaves comments and layout alone.
func (m *PathMap) Settings(raw string, toml bool) (string, bool) {
	if !m.touches(raw) {
		return raw, false
	}
	var b strings.Builder
	copyTo := func(n int) { b.WriteString(raw[:n]); raw = raw[n:] }
	upTo := func(from int, end string) int {
		if i := strings.Index(raw[from:], end); i >= 0 {
			return from + i + len(end)
		}
		return len(raw)
	}
	before := raw
	for raw != "" {
		switch {
		case toml && raw[0] == '#', !toml && strings.HasPrefix(raw, "//"):
			copyTo(upTo(0, "\n"))
		case !toml && strings.HasPrefix(raw, "/*"):
			copyTo(upTo(2, "*/"))
		case toml && (strings.HasPrefix(raw, `"""`) || strings.HasPrefix(raw, "'''")):
			n := upTo(3, raw[:3])
			s, _ := m.Text(raw[:n])
			b.WriteString(s)
			raw = raw[n:]
		case toml && raw[0] == '\'':
			n := upTo(1, "'")
			s, _ := m.Text(raw[:n])
			b.WriteString(s)
			raw = raw[n:]
		case raw[0] == '"':
			n := 1
			for n < len(raw) && raw[n] != '"' {
				if raw[n] == '\\' {
					n++
				}
				n++
			}
			n = min(n+1, len(raw))
			var s string
			if json.Unmarshal([]byte(raw[:n]), &s) == nil {
				if to, ok := m.Text(s); ok {
					b.WriteString(quoteJSON(to))
					raw = raw[n:]
					continue
				}
			}
			copyTo(n)
		default:
			copyTo(1)
		}
	}
	return b.String(), b.String() != before
}
