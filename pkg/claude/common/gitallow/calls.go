package gitallow

import (
	"regexp"
	"slices"
	"strings"
)

const (
	maxCallsMore    = 10
	maxCallsMoreLen = 200
)

var (
	// A word of a shell line, with what a $(…) in it holds.
	callWord = regexp.MustCompile("(?:\\$\\([^)]*\\)|[^\\s;|&<>()=,`])+")
	// Programs that run what the repository configures.
	callRunner = regexp.MustCompile(`(?:^|[;&|(!]|\b(?:exec|then|do|else|if)\s)\s*((?:npm|npx|pnpm|yarn|bun|bunx|deno|make|just|task|rake|bundle|cargo|poetry|uv|uvx|tox|nox|composer|gradle|mvn|go|husky|lefthook|pre-commit|lint-staged)(?:\s[^;&|)]*)?)(?:[;&|)]|$)`)
	callScript = regexp.MustCompile(`\.(?:sh|bash|zsh|fish|py|rb|pl|js|cjs|mjs|ts|php|lua)$`)
	callSystem = regexp.MustCompile(`^/(?:bin|sbin|usr|lib|dev|proc|etc)(?:/|$)`)
	// An address, a git ref, or a sed expression.
	callNoFile = regexp.MustCompile(`://|^refs/|^origin/|^[sy]/.*/|^-?/*$`)
)

// CallsMore names what a program seems to start or read besides itself, which its approval doesn't
// cover. It is a hint from the text, not a promise: a program can start other things without naming them.
func CallsMore(p Program) []string {
	var out []string
	add := func(s string) {
		if s = strings.TrimSpace(s); len(s) > maxCallsMoreLen {
			s = strings.ToValidUTF8(s[:maxCallsMoreLen], "") + "…"
		}
		if s == "" || slices.Contains(out, s) || len(out) > maxCallsMore {
			return
		}
		if len(out) == maxCallsMore {
			s = "… and more"
		}
		out = append(out, s)
	}
	for _, text := range []string{string(p.Content), string(p.FileContent)} {
		for line := range strings.Lines(text) {
			line = strings.TrimSpace(strings.NewReplacer(`"`, "", `'`, "").Replace(line))
			if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
				continue
			}
			for _, m := range callRunner.FindAllStringSubmatch(line, -1) {
				add(m[1])
			}
			for _, word := range callWord.FindAllString(line, -1) {
				if !strings.Contains(word, "/") && !callScript.MatchString(word) ||
					callSystem.MatchString(word) || callNoFile.MatchString(word) {
					continue
				}
				// Its own script is covered.
				if p.File != "" && strings.TrimPrefix(word, "./") == strings.TrimPrefix(p.File, "./") {
					continue
				}
				add(word)
			}
		}
	}
	return out
}
