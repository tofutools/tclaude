package agentwire

import "testing"

func TestChatWaking(t *testing.T) {
	for body, want := range map[string]string{
		"@silent thanks":   "silent",
		" \n@Only @ann go": "only",
		"@silent":          "silent",
		"@only: @ann":      "only",
		"@silently":        "",
		"@only-ann hi":     "",
		"say @silent":      "",
		"`@silent` is new": "",
		"@ann @only":       "",
	} {
		word, rest := ChatWaking(body)
		if word != want {
			t.Errorf("ChatWaking(%q) = %q, want %q", body, word, want)
		}
		if len(rest) != len(body) {
			t.Errorf("ChatWaking(%q) moves what follows: %q", body, rest)
		}
	}
}
