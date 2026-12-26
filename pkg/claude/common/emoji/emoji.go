// Package emoji knows every emoji and its names, for reactions in the chat. The page's
// picker shows the same list.
package emoji

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
	"unicode"
)

// JSON is the list: groups of [emoji, its names, more words to search for], the names and
// words with spaces between them. It has all but those with a skin tone.
//
//go:embed emoji.json
var JSON []byte

type table struct {
	// byKey has the emojis by their key, byName by each of their names.
	byKey, byName map[string]string
	// names has the first name by key.
	names map[string]string
}

var list = sync.OnceValue(func() table {
	var groups []struct {
		Emojis [][3]string `json:"emojis"`
	}
	if err := json.Unmarshal(JSON, &groups); err != nil {
		panic("emoji: the list cannot be read: " + err.Error())
	}
	t := table{map[string]string{}, map[string]string{}, map[string]string{}}
	for _, g := range groups {
		for _, e := range g.Emojis {
			key, _, _ := keyOf(e[0])
			t.byKey[key] = e[0]
			for i, name := range strings.Fields(e[1]) {
				if t.byName[name] = e[0]; i == 0 {
					t.names[key] = name
				}
			}
		}
	}
	return t
})

// modifierBase are the characters that take a skin tone (Unicode's Emoji_Modifier_Base).
var modifierBase = &unicode.RangeTable{
	R16: []unicode.Range16{{Lo: 0x261D, Hi: 0x261D, Stride: 1}, {Lo: 0x26F9, Hi: 0x26F9, Stride: 1}, {Lo: 0x270A, Hi: 0x270D, Stride: 1}},
	R32: []unicode.Range32{
		{Lo: 0x1F385, Hi: 0x1F385, Stride: 1}, {Lo: 0x1F3C2, Hi: 0x1F3C4, Stride: 1}, {Lo: 0x1F3C7, Hi: 0x1F3C7, Stride: 1},
		{Lo: 0x1F3CA, Hi: 0x1F3CC, Stride: 1}, {Lo: 0x1F442, Hi: 0x1F443, Stride: 1}, {Lo: 0x1F446, Hi: 0x1F450, Stride: 1},
		{Lo: 0x1F466, Hi: 0x1F478, Stride: 1}, {Lo: 0x1F47C, Hi: 0x1F47C, Stride: 1}, {Lo: 0x1F481, Hi: 0x1F483, Stride: 1},
		{Lo: 0x1F485, Hi: 0x1F487, Stride: 1}, {Lo: 0x1F48F, Hi: 0x1F48F, Stride: 1}, {Lo: 0x1F491, Hi: 0x1F491, Stride: 1},
		{Lo: 0x1F4AA, Hi: 0x1F4AA, Stride: 1}, {Lo: 0x1F574, Hi: 0x1F575, Stride: 1}, {Lo: 0x1F57A, Hi: 0x1F57A, Stride: 1},
		{Lo: 0x1F590, Hi: 0x1F590, Stride: 1}, {Lo: 0x1F595, Hi: 0x1F596, Stride: 1}, {Lo: 0x1F645, Hi: 0x1F647, Stride: 1},
		{Lo: 0x1F64B, Hi: 0x1F64F, Stride: 1}, {Lo: 0x1F6A3, Hi: 0x1F6A3, Stride: 1}, {Lo: 0x1F6B4, Hi: 0x1F6B6, Stride: 1},
		{Lo: 0x1F6C0, Hi: 0x1F6C0, Stride: 1}, {Lo: 0x1F6CC, Hi: 0x1F6CC, Stride: 1}, {Lo: 0x1F90C, Hi: 0x1F90C, Stride: 1},
		{Lo: 0x1F90F, Hi: 0x1F90F, Stride: 1}, {Lo: 0x1F918, Hi: 0x1F91F, Stride: 1}, {Lo: 0x1F926, Hi: 0x1F926, Stride: 1},
		{Lo: 0x1F930, Hi: 0x1F939, Stride: 1}, {Lo: 0x1F93C, Hi: 0x1F93E, Stride: 1}, {Lo: 0x1F977, Hi: 0x1F977, Stride: 1},
		{Lo: 0x1F9B5, Hi: 0x1F9B6, Stride: 1}, {Lo: 0x1F9B8, Hi: 0x1F9B9, Stride: 1}, {Lo: 0x1F9BB, Hi: 0x1F9BB, Stride: 1},
		{Lo: 0x1F9CD, Hi: 0x1F9CF, Stride: 1}, {Lo: 0x1F9D1, Hi: 0x1F9DD, Stride: 1}, {Lo: 0x1FAC3, Hi: 0x1FAC5, Stride: 1},
		{Lo: 0x1FAF0, Hi: 0x1FAF8, Stride: 1},
	},
}

func isTone(r rune) bool { return r >= 0x1F3FB && r <= 0x1F3FF }

// isStyle: it asks for the picture or for the plain sign. Keyboards leave it out at times.
func isStyle(r rune) bool { return r == 0xFE0F || r == 0xFE0E }

// keyOf is an emoji without styles and skin tones. tones has these by the place in the key
// of what they colour; ok is false when one is where it colours nothing.
func keyOf(s string) (key string, tones map[int]rune, ok bool) {
	var out []rune
	for _, r := range s {
		switch {
		case isStyle(r):
		case isTone(r):
			at := len(out) - 1
			if at < 0 || tones[at] != 0 || !unicode.Is(modifierBase, out[at]) {
				return "", nil, false
			}
			if tones == nil {
				tones = map[int]rune{}
			}
			tones[at] = r
		default:
			out = append(out, r)
		}
	}
	return string(out), tones, true
}

// Find returns the emoji that s is or names ("eyes", ":eyes:"), in the one form in which it
// is stored: with all styles that belong to it.
func Find(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) > 100 {
		return "", false
	}
	t := list()
	if e, ok := t.byName[strings.ToLower(strings.Trim(s, ":"))]; ok {
		return e, true
	}
	key, tones, ok := keyOf(s)
	e := t.byKey[key]
	if !ok || e == "" || len(tones) == 0 {
		return e, ok && e != ""
	}
	// A tone takes the place of the style behind what it colours.
	var out strings.Builder
	at := -1
	for _, r := range e {
		if isStyle(r) {
			if tones[at] == 0 {
				out.WriteRune(r)
			}
			continue
		}
		at++
		out.WriteRune(r)
		if tone := tones[at]; tone != 0 {
			out.WriteRune(tone)
		}
	}
	return out.String(), true
}

// Is reports whether s is an emoji in the form that Find returns.
func Is(s string) bool {
	e, ok := Find(s)
	return ok && e == s
}

// Name returns what an emoji is called, without its skin tone, and "" for anything else.
func Name(e string) string {
	key, _, _ := keyOf(e)
	return list().names[key]
}
