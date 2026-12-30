package core

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// SandboxProfilesDisabled is the one rule for whether a launch omits every
// tclaude sandbox-profile tier. The implementation decides first:
//
//   - tclaude-layer enforces the profiles itself, whatever mode the harness's
//     own sandbox is in: that one is stood down there.
//   - resource-only carries the profiles' resource_limits. It resolves the
//     harness's no-confinement mode too, so the mode must not be asked. Its
//     access rules are not enforced; the access-enforcement table says so.
//   - off is the opt-out for every harness.
//
// Only a harness's own sandbox leaves it to the mode: Codex's
// danger-full-access is a raw --sandbox opt-out, which cannot be combined with
// the managed permission profile that renders filesystem rules.
func SandboxProfilesDisabled(harnessName, harnessBuiltinMode, sandboxImplementation string) bool {
	implementation, err := sandboxpolicy.NormalizeImplementation(sandboxImplementation)
	if err == nil {
		switch implementation {
		case sandboxpolicy.ImplementationTclaudeLayer, sandboxpolicy.ImplementationResourceOnly:
			return false
		case sandboxpolicy.ImplementationOff:
			return true
		}
	}
	return HarnessOrDefault(harnessName) == harness.CodexName &&
		strings.TrimSpace(harnessBuiltinMode) == harness.SandboxDangerFull
}
