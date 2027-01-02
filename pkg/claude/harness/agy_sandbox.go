package harness

import (
	"fmt"
	"strings"
)

// Antigravity has tool permissions but no native filesystem boundary.
const AgySandboxOff = "off"

type agySandbox struct{}

func (agySandbox) DefaultMode() string { return AgySandboxOff }
func (agySandbox) Modes() []string     { return []string{AgySandboxOff} }

func (agySandbox) ValidateMode(mode string) (string, error) {
	switch mode = strings.TrimSpace(mode); mode {
	case "", AgySandboxOff:
		return mode, nil
	}
	return "", fmt.Errorf("invalid Antigravity sandbox mode %q (only off is supported, use --sandbox-impl tclaude-layer for confinement)", mode)
}

func (agySandbox) ModeHelp(mode string) string {
	if strings.TrimSpace(mode) == AgySandboxOff {
		return "On Linux, use --sandbox-impl tclaude-layer to confine Antigravity setup and its terminal"
	}
	return ""
}

func (agySandbox) RunsTclaude(mode string) bool { return oneOf(mode, AgySandboxOff) }
