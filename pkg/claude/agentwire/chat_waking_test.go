package agentwire

import (
	"strings"
	"testing"
)

func TestChatWaking(t *testing.T) {
	for body, want := range map[string]string{
		"@silent thanks":                                        "silent",
		" \n@Only @ann go":                                      "only",
		"@silent":                                               "silent",
		"@only: @ann":                                           "only",
		"done, @ann @only":                                      "only",
		"All is merged. (@silent)":                              "silent",
		"Two things:\n\n- one @silent\n- two":                   "silent",
		"@silent a\n\n@silent b":                                "silent",
		"thanks @only @ann, or not? @SILENT":                    "silent and only",
		"@silently":                                             "",
		"@only-ann hi":                                          "",
		"ann@only.example and a/@only":                          "",
		"`@silent` is new":                                      "",
		"so ``@only `` it":                                      "",
		"```\n@only\n```\nyes":                                  "",
		"> @silent thanks\n\nwhy?":                              "",
		"- > @only @ann\n":                                      "",
		"see [@only](https://a.example/@only)":                  "",
		"see https://a.example/?who=@silent ok":                 "",
		"see [the @only rule](https://a.example/A_(b)) @ann":    "",
		"see [the @only rule](https://a.example \"docs\") @ann": "",
		"[the @silent rule][1]":                                 "",
		"> @silent thanks\n@only @ann why?":                     "only",
		"a > b @silent":                                         "silent",
	} {
		word, rest := ChatWaking(body)
		if word != want {
			t.Errorf("ChatWaking(%q) = %q, want %q", body, word, want)
		}
		if len(rest) != len(body) {
			t.Errorf("ChatWaking(%q) moves what follows: %q", body, rest)
		}
	}
	if _, rest := ChatWaking("hi @ann, @only you"); rest != "hi @ann,       you" {
		t.Errorf("only the word is blanked: %q", rest)
	}
	for body, want := range map[string]string{
		"> @silent, @ann\n\nwhy?":  ">        , @ann\n\nwhy?",
		"`@silent` @ann @only-bob": "`@silent` @ann @only-bob",
	} {
		if word, rest := ChatWaking(body); word != "" || rest != want {
			t.Errorf("ChatWaking(%q) = %q, %q", body, word, rest)
		}
	}
	if _, rest := ChatWaking(strings.Repeat("[@only", 50_000)); rest == "" {
		t.Error("a long post")
	}
}
