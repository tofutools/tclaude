package harness

import (
	"fmt"
	"slices"
	"strings"
)

// Vibe's tool policies. Deny is `--disabled-tools=*`, tried with
// VibePinnedVersion on new and resumed sessions, in the terminal and headless,
// under auto-approve: Vibe still offers the model some tools, but refuses files,
// shell, processes and the web, also from its script tool and in subagents. It
// holds for one launch, so a resume renders it again. There is no "ask": Vibe
// asks nobody about what it deems read-only.
const (
	VibeToolsAllow = "allow"
	VibeToolsDeny  = "deny"
)

var vibeToolModes = []string{VibeToolsAllow, VibeToolsDeny}

type vibeToolGovernance struct{}

func (vibeToolGovernance) DefaultPolicy() string        { return VibeToolsAllow }
func (vibeToolGovernance) Modes() []string              { return slices.Clone(vibeToolModes) }
func (vibeToolGovernance) RunsTclaude(mode string) bool { return oneOf(mode, VibeToolsAllow) }

func (vibeToolGovernance) ValidatePolicy(policy string) (string, error) {
	mode := strings.TrimSpace(policy)
	if mode == "" || slices.Contains(vibeToolModes, mode) {
		return mode, nil
	}
	return "", fmt.Errorf("invalid Vibe tool policy %q (want %s)", policy, strings.Join(vibeToolModes, "|"))
}

func (vibeToolGovernance) ModeHelp(policy string) string {
	switch strings.TrimSpace(policy) {
	case VibeToolsAllow:
		return "Keep Vibe's tools and the chosen approval policy."
	case VibeToolsDeny:
		return "Refuse every file, shell, web and plugin tool. The agent can only talk, and cannot run tclaude commands."
	default:
		return ""
	}
}

func vibeToolArgs(policy string) []string {
	if strings.TrimSpace(policy) == VibeToolsDeny {
		return []string{"--disabled-tools=*"}
	}
	return nil
}
