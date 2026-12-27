package harness

import (
	"fmt"
	"slices"
	"strings"
)

// ToolGovernanceCatalog is the optional launch-time policy for a harness's
// built-in tool baseline. It is independent from ApprovalCatalog: approval
// controls representable edit/web/environment actions, while tool governance
// controls only the harness-defined homogeneous tool group.
type ToolGovernanceCatalog interface {
	DefaultPolicy() string
	ValidatePolicy(policy string) (string, error)
	// Modes lists the policies from the widest to the narrowest.
	Modes() []string
	ModeHelp(policy string) string
	// RunsTclaude reports whether an agent under it can run `tclaude agent …`: it may run
	// commands, if need be once a human has said yes, and they reach the daemon. False for one
	// that is not known (run_tclaude.go).
	RunsTclaude(policy string) bool
}

// ResolveToolGovernance applies the harness default at daemon-owned spawn
// boundaries. A blank OpenCode value therefore remains backward-compatible
// with the pre-axis behaviour, while unsupported harnesses still omit it.
func ResolveToolGovernance(h *Harness, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" && h.SupportsToolGovernance() {
		requested = h.ToolGovernance.DefaultPolicy()
	}
	return ValidateToolGovernance(h, requested)
}

// ToolGovernanceNotWider reports whether policy allows no more than limit. A
// policy the harness does not know is not judged to be narrower.
func ToolGovernanceNotWider(h *Harness, limit, policy string) bool {
	if !h.SupportsToolGovernance() {
		return false
	}
	// A harness whose policies carry more than a mode (OpenCode's per-tool
	// entries) compares them itself.
	if comparer, ok := h.ToolGovernance.(interface {
		PolicyNotWider(limit, policy string) bool
	}); ok {
		return comparer.PolicyNotWider(limit, policy)
	}
	modes := h.ToolGovernance.Modes()
	at, bound := slices.Index(modes, strings.TrimSpace(policy)), slices.Index(modes, strings.TrimSpace(limit))
	return at >= 0 && bound >= 0 && at >= bound
}

// ValidateToolGovernance validates without applying a default. Direct
// `session new` and profile-authoring paths use this so blank remains blank;
// an explicit value for a harness without the axis is rejected.
func ValidateToolGovernance(h *Harness, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return "", nil
	}
	if !h.SupportsToolGovernance() {
		return "", fmt.Errorf("harness %q has no launch-time tool-governance policy", h.Name)
	}
	return h.ToolGovernance.ValidatePolicy(requested)
}
