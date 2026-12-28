package core

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// SandboxProfilesDisabled reports launch modes whose explicit contract omits
// every tclaude sandbox-profile tier. Codex danger-full-access uses the raw
// --sandbox opt-out, which cannot be combined with the managed permission
// profile that renders filesystem rules. An explicit implementation=off is a
// harness-neutral opt-out and therefore omits every sandbox-profile tier,
// including for OpenCode.
func SandboxProfilesDisabled(
	harnessName, harnessBuiltinMode string,
	sandboxImplementation ...string,
) bool {
	if len(sandboxImplementation) > 0 {
		implementation, err := sandboxpolicy.NormalizeImplementation(sandboxImplementation[0])
		if err == nil && implementation == sandboxpolicy.ImplementationResourceOnly {
			// resource-only resolves the harness's no-confinement mode, which
			// for Codex is danger-full-access — the very mode the switch below
			// treats as a profile opt-out. Omitting the tiers here would
			// discard the resolved resource_limits along with them and leave
			// the implementation enforcing nothing at all, so it must answer
			// before the mode is consulted. Its access rules are still not
			// enforced; the access-enforcement table discloses that as None.
			return false
		}
		if err == nil && implementation == sandboxpolicy.ImplementationOff {
			return true
		}
	}
	switch HarnessOrDefault(harnessName) {
	case harness.CodexName:
		return strings.TrimSpace(harnessBuiltinMode) == harness.SandboxDangerFull
	default:
		return false
	}
}
