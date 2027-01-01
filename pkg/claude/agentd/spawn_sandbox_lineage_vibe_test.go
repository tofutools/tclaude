package agentd

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Vibe has no sandbox either, so what holds for pi holds for Vibe: only a
// launch inside tclaude's wall is proof of confinement.
func TestSandboxLineageVibeOnlyTheWalledLaunchIsProven(t *testing.T) {
	walled := spawnLineageSandbox{
		Harness: harness.VibeName, HarnessBuiltinMode: harness.VibeSandboxOff,
		Implementation: sandboxpolicy.ImplementationTclaudeLayer,
	}
	walledPi := spawnLineageSandbox{
		Harness: harness.PiName, HarnessBuiltinMode: harness.PiSandboxOff,
		Implementation: sandboxpolicy.ImplementationTclaudeLayer,
	}
	require.True(t, spawnSandboxLineageAllowed(walled, walled), "a walled Vibe may spawn its own kind")
	require.True(t, spawnSandboxLineageAllowed(walled, walledPi), "the walled-off class delegates as one")
	require.True(t, spawnSandboxLineageAllowed(walledPi, walled))

	for _, unproven := range []spawnLineageSandbox{
		{Harness: harness.VibeName, HarnessBuiltinMode: harness.VibeSandboxOff,
			Implementation: sandboxpolicy.ImplementationHarnessBuiltin},
		{Harness: harness.VibeName, HarnessBuiltinMode: harness.VibeSandboxOff,
			Implementation: sandboxpolicy.ImplementationOff},
		{Harness: harness.VibeName, HarnessBuiltinMode: ""},
	} {
		require.Falsef(t, spawnSandboxLineageAllowed(walled, unproven),
			"a walled Vibe may not mint an unconfined one: %s", lineageKey(unproven))
		require.Falsef(t, spawnSandboxLineageAllowed(unproven, walled),
			"an unconfined Vibe proves nothing: %s", lineageKey(unproven))
	}
}
