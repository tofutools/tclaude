package session

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestAgyLayer(t *testing.T) {
	h := harness.MustGet(harness.AgyName)
	err := ValidateTclaudeLayerHarness(h.Name)
	require.NoError(t, err)
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(root, 0700))
	settings := filepath.Join(root, "settings.json")
	require.NoError(t, os.WriteFile(settings, []byte("{}"), 0600))
	work := testutil.CanonicalTempDir(t)
	spec, err := BuildTclaudeLayerLaunchSpec(TclaudeLayerLaunchInput{HarnessName: h.Name, Cwd: work})
	require.NoError(t, err)
	require.Equal(t, root, spec.Contract.StateRoot)
	require.Contains(t, spec.Contract.HarnessConfigFloor, settings)
	require.NoError(t, PrepareTclaudeLayerHarnessState(spec))
	binary := "/usr/bin/bwrap"
	if runtime.GOOS == "darwin" {
		binary = "/usr/bin/sandbox-exec"
	}
	argv, err := layerSessionCommand(binary, spec, "")([]string{"/opt/agy", "acp", "--disable-telemetry"})
	require.NoError(t, err)
	require.Equal(t, []string{"/bin/sh", "-c"}, argv[:2])
	for _, part := range []string{binary, settings, work, "/opt/agy", "--disable-telemetry"} {
		require.Contains(t, argv[2], part)
	}
	t.Setenv("HOME", testutil.CanonicalTempDir(t))
	require.NoError(t, os.Symlink(home, filepath.Join(os.Getenv("HOME"), ".gemini")))
	_, err = TclaudeLayerHarnessStateRoot(h.Name)
	require.ErrorContains(t, err, "must not contain links")
}

func TestAgyPacketPlan(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux packet engine")
	}
	h := harness.MustGet(harness.AgyName)
	axes := sandboxpolicy.ResolvedAxes{Network: sandboxpolicy.NetworkRules{
		Mode: sandboxpolicy.AccessModeList, Engine: sandboxpolicy.NetworkEnginePacket,
		Allow: []sandboxpolicy.NetworkAllowEntry{{CIDR: "198.18.0.1/32", Ports: []int{443}}},
	}}
	caps, err := harness.ResolveAccessEnforcement(h, sandboxpolicy.ImplementationTclaudeLayer,
		axes, TclaudeLayerLaunchOSSandbox(sandboxpolicy.NetworkFiltered, sandboxpolicy.RootConstructed), "off")
	require.NoError(t, err)
	rendered, _, err := harness.PlanAccessEnforcement(axes, caps)
	require.NoError(t, err)
	require.Equal(t, sandboxpolicy.AccessModeList, rendered.Network.Mode)
	require.Equal(t, axes.Network.Allow, rendered.Network.Allow)
	snapshot := sandboxpolicy.EmptySnapshot()
	snapshot.Effective.Network = &axes.Network
	notices, err := ValidateTclaudeLayerNetwork(h, snapshot.Effective, harness.ResolvedModelTransport{})
	require.NoError(t, err)
	require.Len(t, notices, 1)
	require.Contains(t, notices[0].Detail, "Antigravity")
}

func TestAgyMacProxy(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt only")
	}
	h := harness.MustGet(harness.AgyName)
	entries := []sandboxpolicy.NetworkAllowEntry{{Host: "example.com", Ports: []int{443}}}
	for _, network := range []sandboxpolicy.NetworkRules{
		{Mode: sandboxpolicy.AccessModeList, Allow: entries},
		{Mode: sandboxpolicy.AccessModeOpen, Deny: entries, Engine: sandboxpolicy.NetworkEngineProxy},
	} {
		effective := sandboxpolicy.EmptySnapshot().Effective
		effective.Network = &network
		_, err := ValidateTclaudeLayerNetwork(h, effective, harness.ResolvedModelTransport{})
		require.ErrorContains(t, err, "random listener port")
	}
	_, err := ValidateTclaudeLayerNetwork(h, sandboxpolicy.EmptySnapshot().Effective, harness.ResolvedModelTransport{})
	require.NoError(t, err)
}
