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
	if runtime.GOOS != "linux" {
		require.ErrorContains(t, err, "only on Linux")
		return
	}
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
	argv, err := layerSessionCommand("/usr/bin/bwrap", spec, "")([]string{"/opt/agy", "acp", "--disable-telemetry"})
	require.NoError(t, err)
	require.Equal(t, []string{"/bin/sh", "-c"}, argv[:2])
	for _, part := range []string{"/usr/bin/bwrap", settings, work, "/opt/agy", "--disable-telemetry"} {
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
