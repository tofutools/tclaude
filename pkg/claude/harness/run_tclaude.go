package harness

import (
	"slices"
	"strings"
)

// Which agents can run `tclaude agent …`. One that cannot must be given what it needs directly:
// a pointer to its task, its mail or a file is of no use to it.

// Runs says whether an agent can run tclaude.
type Runs int

const (
	RunsNot Runs = iota
	// RunsIfAllowed: only if the operator's own settings allow it, which tclaude does not know.
	RunsIfAllowed
	RunsYes
)

// RunsTclaude reports whether an agent that is launched under these modes can run tclaude.
func (h *Harness) RunsTclaude(sandboxMode, approval, tools string) Runs {
	if h == nil ||
		h.Sandbox != nil && !h.Sandbox.RunsTclaude(sandboxMode) ||
		h.Approval != nil && !h.Approval.RunsTclaude(approval) ||
		h.ToolGovernance != nil && !h.ToolGovernance.RunsTclaude(tools) {
		return RunsNot
	}
	// dontAsk refuses what is not allowed beforehand, but in Claude Code's own sandbox commands
	// need no permission.
	if h.Name == DefaultName && strings.TrimSpace(approval) == claudePermDontAsk && strings.TrimSpace(sandboxMode) != ClaudeSandboxOn {
		return RunsIfAllowed
	}
	return RunsYes
}

// oneOf also takes a blank mode, which leaves it to the harness's own settings.
func oneOf(mode string, able ...string) bool {
	mode = strings.TrimSpace(mode)
	return mode == "" || slices.Contains(able, mode)
}

func (claudeSandbox) RunsTclaude(mode string) bool {
	return oneOf(mode, ClaudeSandboxInherit, ClaudeSandboxOn, ClaudeSandboxOff)
}

func (claudeApproval) RunsTclaude(policy string) bool {
	return oneOf(policy, claudePermInherit, claudePermDefault, claudePermPlan, claudePermAccept, claudePermAuto, claudePermDontAsk, claudePermBypass)
}

// Codex's own workspace-write and read-only cut the agent off from the daemon's socket.
func (codexSandbox) RunsTclaude(mode string) bool {
	return oneOf(mode, SandboxManagedProfile, SandboxDangerFull)
}

func (codexApproval) RunsTclaude(policy string) bool {
	return oneOf(policy, ApprovalUntrusted, ApprovalOnFailure, ApprovalOnRequest, ApprovalNever)
}

func (openCodeSandbox) RunsTclaude(mode string) bool {
	return oneOf(mode, OpenCodeSandboxAccessControl, OpenCodeSandboxTclaudeLayer, OpenCodeSandboxOff)
}

// The tool governance decides about commands, not this.
func (openCodeApproval) RunsTclaude(policy string) bool {
	return oneOf(policy, OpenCodeApprovalDeny, OpenCodeApprovalAsk, OpenCodeApprovalAllowTools)
}

func (openCodeToolGovernance) RunsTclaude(policy string) bool {
	parsed, err := ParseOpenCodeToolGovernance(policy)
	return strings.TrimSpace(policy) == "" || err == nil && oneOf(parsed.Base, OpenCodeToolsAll, OpenCodeToolsAllow, OpenCodeToolsAsk)
}

func (copilotSandbox) RunsTclaude(mode string) bool {
	return oneOf(mode, CopilotSandboxInherit, CopilotSandboxOff)
}

func (copilotApproval) RunsTclaude(policy string) bool {
	return oneOf(policy, CopilotApprovalInherit, CopilotApprovalAllowTools, CopilotApprovalYolo)
}

func (geminiSandbox) RunsTclaude(mode string) bool {
	return oneOf(mode, GeminiSandboxInherit, GeminiSandboxOff, GeminiSandboxSeatbelt)
}

// plan denies every command.
func (geminiApproval) RunsTclaude(policy string) bool {
	return oneOf(policy, GeminiApprovalInherit, GeminiApprovalDefault, GeminiApprovalAutoEdit, GeminiApprovalYolo)
}

func (piSandbox) RunsTclaude(mode string) bool { return oneOf(mode, PiSandboxOff) }

// read-only has no shell.
func (piApproval) RunsTclaude(policy string) bool {
	return oneOf(policy, PiApprovalAuto, PiApprovalAsk)
}

// A shell is no agent that reads.
func (shellSandbox) RunsTclaude(string) bool { return false }
