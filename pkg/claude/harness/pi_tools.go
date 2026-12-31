package harness

import (
	"fmt"
	"slices"
	"strings"
)

// Tool governance can only narrow the approval posture. Allow leaves the
// operator's selection alone, including any read-only allowlist.
const (
	PiToolsAllow = "allow"
	PiToolsAsk   = "ask"
	PiToolsDeny  = "deny"
)

var piToolModes = []string{PiToolsAllow, PiToolsAsk, PiToolsDeny}

type piToolGovernance struct{}

func (piToolGovernance) DefaultPolicy() string        { return PiToolsAllow }
func (piToolGovernance) Modes() []string              { return slices.Clone(piToolModes) }
func (piToolGovernance) RunsTclaude(mode string) bool { return oneOf(mode, PiToolsAllow, PiToolsAsk) }

func (piToolGovernance) ValidatePolicy(policy string) (string, error) {
	mode := strings.TrimSpace(policy)
	if mode == "" || slices.Contains(piToolModes, mode) {
		return mode, nil
	}
	return "", fmt.Errorf("invalid pi tool policy %q (want %s)", policy, strings.Join(piToolModes, "|"))
}

func (piToolGovernance) ModeHelp(policy string) string {
	switch strings.TrimSpace(policy) {
	case PiToolsAllow:
		return "Keep pi's selected tools and existing approval requirements."
	case PiToolsAsk:
		return "Approve every tool call, including reads and extension tools. Without an interactive UI calls are blocked."
	case PiToolsDeny:
		return "Disable all model tools, including reads and extension tools. The agent cannot run tclaude commands."
	default:
		return ""
	}
}

// PiToolsNeedGate reports whether the selection needs a runtime veto in
// addition to pi's initial tool list. Extensions can change that list.
func PiToolsNeedGate(policy string) bool {
	switch strings.TrimSpace(policy) {
	case "", PiToolsAllow:
		return false
	default:
		return true
	}
}

func piToolArgs(spec SpawnSpec) []string {
	mode := strings.TrimSpace(spec.ToolGovernance)
	args := piApprovalArgs(spec.ApprovalPolicy)
	if mode == PiToolsDeny {
		args = []string{"--no-tools"}
	}
	gate := PiToolsNeedGate(mode)
	if !gate && strings.TrimSpace(spec.ApprovalPolicy) != PiApprovalAsk {
		return args
	}
	if spec.StatusExtensionPath == "" {
		// The normal launch rejects missing gates. Direct command builders must
		// never let a missing dialog silently grant the calls it was meant to check.
		if gate {
			return []string{"--no-tools"}
		}
		return []string{"--tools", strings.Join(piReadOnlyTools, ",")}
	}
	args = append(args, "--extension", PiPermissionExtensionPath(spec.StatusExtensionPath))
	if gate {
		args = append(args, "--tclaude-tools", mode)
	}
	return args
}
