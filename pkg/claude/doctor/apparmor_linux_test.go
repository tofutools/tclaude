//ci:reads docs/sandboxing.md

package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

func TestBlockedBwrapSaysHowToSolveIt(t *testing.T) {
	blocked := func(change func(*Probes)) Check {
		p := fakeProbes(map[string]bool{"tmux": true, "bwrap": true}, "tclaude-layer", true)
		p.TclaudeLayerAvailability = func() error { return fmt.Errorf("no sandbox: %w", session.ErrBwrapNamespaces) }
		p.AppArmorRestrictsUserns = func() bool { return true }
		change(&p)
		check := byID(sandboxChecks(p))["tclaude-layer"]
		assert.Equal(t, SeverityBlocking, check.Severity)
		return check
	}
	profile := func(state bwrapProfileState) func(*Probes) {
		return func(p *Probes) { p.BwrapProfile = func() bwrapProfileState { return state } }
	}

	assert.Equal(t, installBwrapProfile, blocked(profile(bwrapProfileMissing)).Fix)
	assert.Equal(t, loadBwrapProfile, blocked(profile(bwrapProfileInstalled)).Fix)
	assert.Contains(t, blocked(profile(bwrapProfileDisabled)).Fix, "rm "+disabledBwrapProfile,
		"loading alone skips a profile that is switched off")

	other := blocked(func(p *Probes) {
		p.LookPath = func(name string) (string, error) { return "/opt/tools/bin/" + name, nil }
	})
	assert.Contains(t, other.Detail, "/opt/tools/bin/bwrap", "the profile would not cover this one")
	assert.NotContains(t, other.Fix, "apparmor")

	assert.Empty(t, blocked(func(p *Probes) {
		p.OSRelease = func() map[string]string { return map[string]string{"ID": "plan9"} }
	}).Fix)

	for name, change := range map[string]func(*Probes){
		"no restriction": func(p *Probes) { p.AppArmorRestrictsUserns = func() bool { return false } },
		"untrusted bwrap": func(p *Probes) {
			p.TclaudeLayerAvailability = func() error { return errors.New("group/world writable") }
		},
		"timeout": func(p *Probes) {
			p.TclaudeLayerAvailability = func() error {
				return fmt.Errorf("%w: %w", session.ErrBwrapNamespaces, context.DeadlineExceeded)
			}
		},
	} {
		check := blocked(change)
		assert.Empty(t, check.Fix, name)
		assert.NotContains(t, check.Title, "AppArmor", name)
	}
}

func TestTheDocsShowDoctorsCommand(t *testing.T) {
	docs, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "sandboxing.md"))
	require.NoError(t, err)
	assert.Contains(t, string(docs), "\n"+installBwrapProfile+"\n")
	assert.Contains(t, string(docs), "\n"+removeBwrapProfile+"\n")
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
	run := func(command string) {
		out, err := exec.Command("sh", "-c", command).CombinedOutput()
		t.Logf("%s\n%s", command, out)
		require.NoError(t, err)
	}
	solve := func(fix string) {
		check := byID(sandboxChecks(probes))["tclaude-layer"]
		require.Equal(t, SeverityBlocking, check.Severity)
		require.Equal(t, fix, check.Fix)
		run(fix)
		after := byID(sandboxChecks(probes))["tclaude-layer"]
		require.Equal(t, SeverityOK, after.Severity, "%s\n%s", after.Title, after.Detail)
	}
	profiles := func() []string {
		names, err := filepath.Glob("/etc/apparmor.d/*")
		require.NoError(t, err)
		return names
	}
	others := profiles()
	solve(installBwrapProfile)
	require.ElementsMatch(t, append(others, bwrapProfile), profiles(), "no other program gets a profile")

	run("sudo apparmor_parser -R " + bwrapProfile)
	solve(loadBwrapProfile)

	run(removeBwrapProfile)
	solve(installBwrapProfile)

	require.True(t, probes.AppArmorRestrictsUserns(), "the protection stays on for other programs")
	assert.Error(t, exec.Command("unshare", "--user", "--map-root-user", "--mount", "true").Run(),
		"a program without a profile is still refused")
}
