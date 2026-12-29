//ci:reads docs/sandboxing.md

package doctor

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlockedBwrapSaysHowToSolveIt(t *testing.T) {
	blocked := func(change func(*Probes)) Check {
		p := fakeProbes(map[string]bool{"tmux": true, "bwrap": true}, "tclaude-layer", true)
		p.TclaudeLayerAvailability = func() error { return errors.New("no namespaces") }
		p.AppArmorRestrictsUserns = func() bool { return true }
		change(&p)
		check := byID(sandboxChecks(p))["tclaude-layer"]
		assert.Equal(t, SeverityBlocking, check.Severity)
		assert.Contains(t, check.Detail, "no namespaces")
		return check
	}

	assert.Equal(t, installBwrapProfile, blocked(func(*Probes) {}).Fix)
	assert.Equal(t, loadBwrapProfile, blocked(func(p *Probes) {
		p.BwrapProfileInstalled = func() bool { return true }
	}).Fix)

	other := blocked(func(p *Probes) {
		p.LookPath = func(name string) (string, error) { return "/opt/tools/bin/" + name, nil }
	})
	assert.Contains(t, other.Detail, "/opt/tools/bin/bwrap", "the profile would not cover this one")
	assert.NotContains(t, other.Fix, "apparmor")

	assert.Empty(t, blocked(func(p *Probes) {
		p.OSRelease = func() map[string]string { return map[string]string{"ID": "plan9"} }
	}).Fix)
	assert.Empty(t, blocked(func(p *Probes) {
		p.AppArmorRestrictsUserns = func() bool { return false }
	}).Fix, "AppArmor is not the reason")
}

func TestTheDocsShowDoctorsCommand(t *testing.T) {
	docs, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "sandboxing.md"))
	require.NoError(t, err)
	assert.Contains(t, string(docs), "\n"+installBwrapProfile+"\n")
}

// TestDoctorSolvesABlockedBwrap runs the command that Doctor shows, with sudo,
// so it only runs in CI (reusable-sandbox-v2-smoke.yml), on a machine that is
// thrown away. TCLAUDE_DOCTOR_BWRAP_SMOKE says how the release starts out:
// "blocked", or "allowed" when it brings the profile itself.
func TestDoctorSolvesABlockedBwrap(t *testing.T) {
	want := os.Getenv("TCLAUDE_DOCTOR_BWRAP_SMOKE")
	if want == "" {
		t.Skip("changes the machine's AppArmor profiles; CI only")
	}
	probes := HostProbes()
	probes.SandboxDefault = func() (string, bool, error) { return "tclaude-layer", true, nil }
	require.True(t, probes.AppArmorRestrictsUserns(), "the restriction must be on, as on a new Ubuntu")

	before := byID(sandboxChecks(probes))["tclaude-layer"]
	t.Logf("before: %s: %s\n%s\nfix: %s", before.Severity, before.Title, before.Detail, before.Fix)
	if want == "allowed" {
		require.Equal(t, SeverityOK, before.Severity)
		return
	}
	require.Equal(t, "blocked", want)
	require.Equal(t, SeverityBlocking, before.Severity)
	require.Equal(t, installBwrapProfile, before.Fix)

	out, err := exec.Command("sh", "-c", before.Fix).CombinedOutput()
	t.Logf("%s", out)
	require.NoError(t, err)

	after := byID(sandboxChecks(probes))["tclaude-layer"]
	require.Equal(t, SeverityOK, after.Severity, "%s\n%s", after.Title, after.Detail)
	require.True(t, probes.AppArmorRestrictsUserns(), "the protection stays on for other programs")
	assert.Error(t, exec.Command("unshare", "--user", "--map-root-user", "--mount", "true").Run(),
		"a program without a profile is still refused")
}
