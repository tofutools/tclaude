package harness

import (
	"fmt"
	"strings"
)

// Vibe has no sandbox of its own: a tool runs with the rights of the Vibe
// process, and its approval policies decide only what runs unasked. As pi's,
// the catalog has a single mode, which asserts that Vibe confines nothing;
// tclaude's own layer (--sandbox-impl tclaude-layer) is the boundary.
const VibeSandboxOff = "off"

// vibeSandbox is Vibe's SandboxCatalog.
type vibeSandbox struct{}

func (vibeSandbox) DefaultMode() string { return VibeSandboxOff }
func (vibeSandbox) Modes() []string     { return []string{VibeSandboxOff} }

func (vibeSandbox) ValidateMode(mode string) (string, error) {
	switch mode = strings.TrimSpace(mode); mode {
	case "", VibeSandboxOff:
		return mode, nil
	}
	return "", fmt.Errorf("invalid Vibe sandbox mode %q (want %s: Vibe has no sandbox of its own; "+
		"use --sandbox-impl tclaude-layer)", mode, VibeSandboxOff)
}

func (vibeSandbox) ModeHelp(mode string) string {
	if strings.TrimSpace(mode) == VibeSandboxOff {
		return "Vibe has no sandbox of its own; tclaude's sandbox (--sandbox-impl tclaude-layer) is the only boundary"
	}
	return ""
}

func (vibeSandbox) RunsTclaude(mode string) bool { return oneOf(mode, VibeSandboxOff) }
