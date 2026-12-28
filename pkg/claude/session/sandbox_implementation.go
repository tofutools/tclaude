package session

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// ValidateSandboxImplementation normalizes a sandbox-implementation value and gates
// it on the harness through the capability path (ValidateTclaudeLayerHarness),
// never a harness-name switch here.
//
// Blank in, blank out. "" must stay unset rather than normalizing to
// harness-builtin: unset falls through to the next precedence tier, whereas an
// explicit harness-builtin PINS the legacy implementation so a lower tier
// cannot flip it. Collapsing the two would turn every profile that never
// mentioned the field into one that pins it.
//
// Host availability is deliberately NOT checked here. This function runs at
// profile-save time and in the CLI as well as at launch, and authoring a profile
// that pins tclaude-layer before bwrap is installed is legitimate; the host gate
// belongs on the launch, in the daemon.
func ValidateSandboxImplementation(h *harness.Harness, raw string) (string, error) {
	implementation, err := sandboxpolicy.NormalizeImplementation(raw)
	if err != nil {
		return "", err
	}
	// Only a SET harness-builtin value is a claim that the harness owns a real
	// OS sandbox. Blank stays unset and continues through the profile tiers
	// exactly as before; OpenCode then uses its command filter + warning.
	if strings.TrimSpace(raw) != "" &&
		implementation == sandboxpolicy.ImplementationHarnessBuiltin {
		if err := harness.ValidateHarnessBuiltinOSSandbox(h); err != nil {
			return "", err
		}
	}
	if implementation.UsesTclaudeLayer() {
		if err := ValidateTclaudeLayerHarness(h.Name); err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	return string(implementation), nil
}
