package harness

import (
	"fmt"
	"strings"
)

// OpenCode 2 has tool permissions but no native filesystem boundary.
const OpenCode2SandboxOff = "off"

type openCode2Sandbox struct{}

func (openCode2Sandbox) DefaultMode() string { return OpenCode2SandboxOff }
func (openCode2Sandbox) Modes() []string     { return []string{OpenCode2SandboxOff} }

func (openCode2Sandbox) ValidateMode(mode string) (string, error) {
	switch mode = strings.TrimSpace(mode); mode {
	case "", OpenCode2SandboxOff:
		return mode, nil
	}
	return "", fmt.Errorf("invalid OpenCode 2 sandbox mode %q (only off is supported, use --sandbox-impl tclaude-layer for confinement)", mode)
}

func (openCode2Sandbox) ModeHelp(mode string) string {
	if strings.TrimSpace(mode) == OpenCode2SandboxOff {
		return "On Linux, use --sandbox-impl tclaude-layer to confine OpenCode 2 and its standalone server"
	}
	return ""
}

func (openCode2Sandbox) RunsTclaude(mode string) bool { return oneOf(mode, OpenCode2SandboxOff) }
