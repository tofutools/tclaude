//ci:reads docs/learn/
//ci:reads docs/changing-organization.md
//ci:reads docs/install.md
//ci:reads docs/working-with-agents.md
//ci:reads docs/how-much-they-may-do.md

package claude

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// TestLearnDocsCommandsResolve keeps the Learn tutorials honest: every
// `tclaude …` command in a fenced bash block under docs/learn/, and in
// the front pages listed below, must name a
// real subcommand, only real flags, and an accepted number of arguments.
// Nothing is executed — each line is resolved against the live Cobra tree —
// so a renamed command or flag fails here instead of in a new user's
// terminal.
func TestLearnDocsCommandsResolve(t *testing.T) {
	pages, err := filepath.Glob(filepath.Join("..", "..", "docs", "learn", "*.md"))
	if err != nil || len(pages) == 0 {
		t.Fatalf("no Learn pages found: %v", err)
	}
	for _, front := range []string{"install.md", "changing-organization.md", "working-with-agents.md", "how-much-they-may-do.md"} {
		pages = append(pages, filepath.Join("..", "..", "docs", front))
	}
	root := Cmd()
	checked := 0
	for _, page := range pages {
		for _, c := range learnDocCommands(t, page) {
			checked++
			if msg := checkLearnCommand(root, c.args); msg != "" {
				t.Errorf("%s:%d: %s\n    %s", filepath.Base(page), c.line, msg, c.text)
			}
		}
	}
	if checked == 0 {
		t.Fatal("found no tclaude commands in docs/learn; is the parser broken?")
	}
}

type learnDocCommand struct {
	line int
	text string
	args []string // without the leading "tclaude"
}

// learnDocCommands extracts the tclaude invocations from a page's ```bash
// blocks, joining backslash continuations and splitting pipelines.
func learnDocCommands(t *testing.T, path string) []learnDocCommand {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	var out []learnDocCommand
	inBash := false
	pending, pendingLine := "", 0
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			lang, _, _ := strings.Cut(strings.ToLower(strings.TrimLeft(trimmed, "`~")), " ")
			inBash = !inBash && (lang == "bash" || lang == "sh" || lang == "shell" || lang == "console")
			pending = ""
			continue
		}
		if !inBash {
			continue
		}
		if pending == "" {
			pendingLine = n
		}
		if strings.HasSuffix(trimmed, "\\") {
			pending += strings.TrimSuffix(trimmed, "\\") + " "
			continue
		}
		full := strings.TrimPrefix(pending+trimmed, "$ ")
		full = strings.ReplaceAll(full, "$(", " ")
		full = strings.ReplaceAll(full, ")", " ")
		pending = ""
		for _, segment := range shellWords(full) {
			for len(segment) > 0 && strings.Contains(segment[0], "=") { // VAR=… prefix
				segment = segment[1:]
			}
			if len(segment) > 0 && segment[0] == "tclaude" {
				out = append(out, learnDocCommand{line: pendingLine, text: full, args: segment[1:]})
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// shellWords splits a command line into words, honoring quotes, stopping at
// an unquoted comment, and starting a new segment at each unquoted | ; &&.
func shellWords(s string) [][]string {
	var segments [][]string
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	endWord := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	endSegment := func() {
		endWord()
		if len(words) > 0 {
			segments = append(segments, words)
		}
		words = nil
	}
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == '#' && !inWord:
			endSegment()
			return segments
		case r == '|' || r == ';' || r == '&':
			endSegment()
		case r == ' ' || r == '\t':
			endWord()
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	endSegment()
	return segments
}

// checkLearnCommand resolves args against root and returns a problem, or "".
func checkLearnCommand(root *cobra.Command, args []string) string {
	cmd, rest, err := root.Find(args)
	if err != nil {
		return "unknown command: " + err.Error()
	}
	// root.Find leaves an unknown subcommand as a positional arg of its parent.
	// A parent with subcommands whose usage line declares no arguments (no
	// "<arg>" or "[arg]") does not take one, so that word is a typo. The root
	// accepts arbitrary args (passthrough to the harness), but no tutorial
	// gives it one, so a stray word there is a misspelled command.
	positionals := positionalArgs(cmd, rest)
	if cmd.HasSubCommands() && (cmd == root || !strings.ContainsAny(cmd.Use, "<[")) {
		if len(positionals) > 0 {
			return "unknown subcommand " + positionals[0] + " of " + cmd.CommandPath()
		}
	}
	if cmd != root {
		if err := cmd.ValidateArgs(positionals); err != nil {
			return "bad arguments for " + cmd.CommandPath() + ": " + err.Error()
		}
	}
	for _, a := range rest {
		if a == "--" {
			break
		}
		switch {
		case strings.HasPrefix(a, "--"):
			name, _, _ := strings.Cut(strings.TrimPrefix(a, "--"), "=")
			if cmd.Flags().Lookup(name) == nil && cmd.InheritedFlags().Lookup(name) == nil {
				return "unknown flag --" + name + " for " + cmd.CommandPath()
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			for _, short := range strings.TrimPrefix(a, "-") {
				if cmd.Flags().ShorthandLookup(string(short)) == nil && cmd.InheritedFlags().ShorthandLookup(string(short)) == nil {
					return "unknown flag -" + string(short) + " for " + cmd.CommandPath()
				}
			}
		}
	}
	return ""
}

// positionalArgs returns the arguments that are neither flags nor the value
// of a preceding flag that takes one.
func positionalArgs(cmd *cobra.Command, args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(out, args[i+1:]...)
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			out = append(out, a)
			continue
		}
		if strings.Contains(a, "=") {
			continue
		}
		var f *pflag.Flag
		if strings.HasPrefix(a, "--") {
			name := strings.TrimPrefix(a, "--")
			if f = cmd.Flags().Lookup(name); f == nil {
				f = cmd.InheritedFlags().Lookup(name)
			}
		} else {
			last := a[len(a)-1:]
			if f = cmd.Flags().ShorthandLookup(last); f == nil {
				f = cmd.InheritedFlags().ShorthandLookup(last)
			}
		}
		if f != nil && f.NoOptDefVal == "" {
			i++ // the flag consumes the next word as its value
		}
	}
	return out
}
