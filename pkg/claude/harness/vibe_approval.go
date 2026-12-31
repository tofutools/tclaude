package harness

import (
	"fmt"
	"slices"
	"strings"
)

// Mistral Vibe's approval policies, rendered as `--approval-policy <name>`
// and checked against VibePinnedVersion:
//
//   - ask           — every tool call that is not read-only asks the human.
//   - accept-edits  — file writes and edits run unattended; everything else
//     asks. Vibe's own default_approval_policy.
//   - smart-approve — a model classifies each tool call: safe calls run
//     unattended, a risky call the human did not ask for is denied back to
//     the agent, and the rest (protected paths, writes outside the working
//     roots, a call repeated after a denial) ask the human. Vibe hides it
//     from its picker behind a rollout, but naming it on the command line
//     opts in.
//   - auto-approve  — every tool call runs with no prompt, as `--yolo`.
//     Refused by Vibe when the operator's enable_auto_approve is false.
//   - inherit       — no flag: the operator's default_approval_policy (or a
//     legacy default_agent, or a resumed session's saved policy) decides.
//     That can be auto-approve; inherit is deliberately left out of
//     ConfinedApprovals because a plain `session new` records it.
//
// If an organization config disables the named policy, Vibe falls back to
// default_approval_policy, then accept-edits, then ask.
//
// A named policy also applies on a resume, where it replaces the policy the
// session was saved with, so a relaunch runs what tclaude recorded. A policy
// switched in the pane (Shift+Tab) lasts until the next launch.
const (
	VibeApprovalInherit      = "inherit"
	VibeApprovalAsk          = "ask"
	VibeApprovalAcceptEdits  = "accept-edits"
	VibeApprovalSmartApprove = "smart-approve"
	VibeApprovalAutoApprove  = "auto-approve"
)

// vibeApprovalModes is the ordered set shared by validation, profiles and the
// dashboard selector: the unattended default first, then the postures by how
// much they ask a human, inherit last as the "decided elsewhere" escape hatch.
var vibeApprovalModes = []string{
	VibeApprovalSmartApprove, VibeApprovalAutoApprove, VibeApprovalAcceptEdits,
	VibeApprovalAsk, VibeApprovalInherit,
}

var vibeApprovalModeHelp = map[string]string{
	VibeApprovalSmartApprove: "a model classifies each tool call: safe calls run with no prompt, risky ones are " +
		"denied back to the agent or put to a human. Vibe has no sandbox of its own, so what it runs is not confined",
	VibeApprovalAutoApprove: "every tool call, including shell commands, runs with no prompt. Vibe has no sandbox " +
		"of its own, so it launches only inside tclaude's sandbox unless the human allows an unenforced launch",
	VibeApprovalAcceptEdits: "file writes and edits run with no prompt; shell commands and other tools ask a human in the pane",
	VibeApprovalAsk:         "every tool call that is not read-only asks a human in the pane",
	VibeApprovalInherit: "no flag: default_approval_policy in ~/.vibe/config.toml (or a resumed session's saved " +
		"policy) decides, which may be auto-approve with no sandbox check",
}

// vibeApproval is Mistral Vibe's ApprovalCatalog. DefaultPolicy is
// smart-approve: an unattended pane does its job, and a model still stands
// between the agent and a risky call. ask and accept-edits park a detached
// pane on the first shell command until a human answers, and auto-approve
// has no gate at all. smart-approve is non-escalating only while Vibe's
// unanswered-prompt timeout (300 s by default) denies the call; an operator
// who sets that timeout to 0 can park a detached pane on a prompt.
type vibeApproval struct{}

func (vibeApproval) DefaultPolicy() string { return VibeApprovalSmartApprove }
func (vibeApproval) Modes() []string       { return slices.Clone(vibeApprovalModes) }

func (vibeApproval) ValidatePolicy(policy string) (string, error) {
	policy = strings.TrimSpace(policy)
	if policy == "" || slices.Contains(vibeApprovalModes, policy) {
		return policy, nil
	}
	return "", fmt.Errorf("invalid Vibe approval policy %q (want %s)", policy, strings.Join(vibeApprovalModes, "|"))
}

func (vibeApproval) ModeHelp(policy string) string {
	return vibeApprovalModeHelp[strings.TrimSpace(policy)]
}

// Every posture can run a shell, under ask or accept-edits after a human
// approves it.
func (vibeApproval) RunsTclaude(policy string) bool {
	return oneOf(policy, vibeApprovalModes...)
}

// vibeApprovalArgs renders a validated policy as Vibe flags. Blank and
// inherit emit nothing.
func vibeApprovalArgs(policy string) []string {
	switch policy = strings.TrimSpace(policy); policy {
	case "", VibeApprovalInherit:
		return nil
	}
	return []string{"--approval-policy", policy}
}
