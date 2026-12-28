package harness

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// vibeKnownModels is a SUGGESTION list, not an allow-list. `vibe --model`
// takes an alias from Vibe's own model list, which is the account's Mistral
// catalog plus any provider the operator configured in ~/.vibe/config.toml,
// and Vibe reports an unknown alias itself. These are catalog aliases at
// VibePinnedVersion.
var vibeKnownModels = []string{
	"mistral-large-4",
	"mistral-medium-3.5",
	"mistral-5-flash",
	"mistral-5-nano",
}

// vibeThinkingLevels are the levels `vibe --thinking` documents. Vibe also
// forwards any other word as written, but a level tclaude records should be
// one Vibe names.
var vibeThinkingLevels = []string{"off", "low", "medium", "high", "xhigh", "max"}

const vibeMaxModelLen = 128

// vibeClaudeAliases are Claude Code's model aliases. Naming one under
// --harness vibe can only mean the wrong harness was picked. Other vendors'
// model names are not refused: a Vibe provider may serve any of them.
var vibeClaudeAliases = []string{"fable", "opus", "sonnet", "haiku", "opusplan"}

type vibeModels struct{}

func (vibeModels) ValidateModel(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if len(s) > vibeMaxModelLen {
		return "", fmt.Errorf("invalid model: must be at most %d characters, got %d", vibeMaxModelLen, len(s))
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("invalid model %q: a Vibe model alias is a single token with no "+
				"whitespace (e.g. mistral-large-4, mistral-medium-3.5)", s)
		}
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("invalid model %q: a model alias cannot start with '-'", s)
	}
	if slices.Contains(vibeClaudeAliases, strings.TrimSuffix(strings.ToLower(s), "[1m]")) {
		return "", fmt.Errorf("model %q is a Claude Code alias; Vibe takes an alias from its own model "+
			"list (e.g. mistral-large-4) — did you mean --harness claude?", s)
	}
	return s, nil
}

func (vibeModels) ValidateEffort(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || slices.Contains(vibeThinkingLevels, s) {
		return s, nil
	}
	return "", fmt.Errorf("invalid effort %q: Vibe's --thinking takes one of %s",
		s, strings.Join(vibeThinkingLevels, ", "))
}

func (vibeModels) Models() []string       { return slices.Clone(vibeKnownModels) }
func (vibeModels) EffortLevels() []string { return slices.Clone(vibeThinkingLevels) }
