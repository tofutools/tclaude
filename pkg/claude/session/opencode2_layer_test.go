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

func TestOpenCode2SandboxContract(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	work := filepath.Join(home, "work")
	require.NoError(t, os.Mkdir(work, 0700))
	for _, key := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "OPENCODE_DB", "OPENCODE_CONFIG_DIR"} {
		t.Setenv(key, filepath.Join(home, "legacy"))
	}
	h := harness.MustGet(harness.OpenCode2Name)
	require.Error(t, harness.ValidateHarnessBuiltinOSSandbox(h))
	err := ValidateTclaudeLayerHarness(h.Name)
	if runtime.GOOS != "linux" {
		require.ErrorContains(t, err, "only on Linux")
		return
	}
	require.NoError(t, err)
	mode, err := harness.TclaudeLayerHarnessBuiltinMode(h)
	require.NoError(t, err)
	require.Equal(t, "off", mode)
	_, err = h.Sandbox.ValidateMode("access-control")
	require.Error(t, err)
	snapshot := sandboxpolicy.EmptySnapshot()
	input := TclaudeLayerLaunchInput{HarnessName: h.Name, Cwd: work, Snapshot: &snapshot}
	config := filepath.Join(home, ".config/tclaude-opencode2/opencode")
	for range 2 {
		spec, err := BuildTclaudeLayerLaunchSpec(input)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(home, ".local/share/tclaude-opencode2/opencode"), spec.Contract.StateRoot)
		require.Contains(t, spec.Contract.StateDirs, filepath.Join(home, ".local/state/tclaude-opencode2/opencode"))
		require.Contains(t, spec.Contract.HarnessConfigFloor, config)
		require.NoError(t, PrepareTclaudeLayerHarnessState(spec))
		require.DirExists(t, config)
		require.NoDirExists(t, filepath.Join(home, "legacy"))
	}
}

func TestOpenCode2SandboxLinkedRoots(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux filesystem layout")
	}
	for _, base := range []string{".local/share", ".local/state", ".config"} {
		t.Run(base, func(t *testing.T) {
			home := testutil.CanonicalTempDir(t)
			t.Setenv("HOME", home)
			parent := filepath.Join(home, base)
			require.NoError(t, os.MkdirAll(parent, 0700))
			require.NoError(t, os.Symlink(home, filepath.Join(parent, "tclaude-opencode2")))
			_, err := openCode2LayerDir(home, base)
			require.ErrorContains(t, err, "must not contain links")
		})
	}
}

func TestOpenCode2SandboxExecutable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux constructed root")
	}
	dir := testutil.CanonicalTempDir(t)
	bin := filepath.Join(dir, "opencode")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0700))
	require.NoError(t, os.Symlink(bin, filepath.Join(dir, "opencode2")))
	t.Setenv("PATH", dir)
	exe, ok, err := ResolveTclaudeLayerExecutable(harness.OpenCode2Name, sandboxpolicy.RootConstructed)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, bin, exe.Path)
	require.Equal(t, []string{bin}, exe.ReadPaths)
}

func TestOpenCode2PacketPlan(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux packet engine")
	}
	h := harness.MustGet(harness.OpenCode2Name)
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
	require.Contains(t, notices[0].Detail, "OpenCode 2")
}
