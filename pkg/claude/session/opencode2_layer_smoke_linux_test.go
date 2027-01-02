//go:build linux

package session

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/harness/pifixture"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// Companion to the real tmux test in scripts/opencode2-smoke. Use the same
// private standalone server once in print mode inside the packet boundary.
func TestOpenCode2FilteredProvider(t *testing.T) {
	if os.Getenv("TCLAUDE_OPENCODE2_SMOKE") != "1" {
		t.Skip("requires OpenCode 2.7.0 and the Linux network smoke namespace")
	}
	binary := requireFilteredSmokeEnv(t, filteredGatewayTclaudeBinaryEnv)
	previous := tclaudeLayerRelayPrefix
	tclaudeLayerRelayPrefix = func() string { return clcommon.ShellQuoteArg(binary) + " session " + tclaudeLayerWinchRelayCommand }
	t.Cleanup(func() { tclaudeLayerRelayPrefix = previous })
	prepareSmokeControlPlane(t)
	exe, ok, err := ResolveTclaudeLayerExecutable(harness.OpenCode2Name, sandboxpolicy.RootConstructed)
	require.NoError(t, err)
	require.True(t, ok)
	const addr = copilotTclaudeLayerSmokeProviderAddress
	provider := pifixture.NewMockAt(t, addr+":0")
	other := pifixture.NewMockAt(t, addr+":0")
	port := func(m *pifixture.Mock) int {
		hp, err := netip.ParseAddrPort(strings.TrimPrefix(m.URL, "http://"))
		require.NoError(t, err)
		return int(hp.Port())
	}
	work := testutil.CanonicalTempDir(t)
	h := harness.MustGet(harness.OpenCode2Name)
	require.NoError(t, h.CheckVersion(exe.Path))
	config := fmt.Sprintf(`{"enabled_providers":["lab"],"model":"lab/mock","provider":{"lab":{"npm":"@ai-sdk/openai-compatible","name":"lab","options":{"baseURL":"%s/v1","apiKey":"test"},"models":{"mock":{"name":"Mock"}}}}}`, provider.URL)
	require.NoError(t, os.WriteFile(filepath.Join(work, "opencode.json"), []byte(config), 0600))
	snapshot := sandboxpolicy.EmptySnapshot()
	snapshot.Effective.Network = &sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeList, Allow: []sandboxpolicy.NetworkAllowEntry{{CIDR: addr + "/32", Ports: []int{port(provider)}}}}
	snapshot.Effective.UnixSockets = &sandboxpolicy.UnixSocketRules{Mode: sandboxpolicy.AccessModeClosed}
	layer, err := BuildTclaudeLayerLaunchSpec(TclaudeLayerLaunchInput{HarnessName: harness.OpenCode2Name, Cwd: work, Snapshot: &snapshot, HarnessReadPaths: exe.ReadPaths})
	require.NoError(t, err)
	require.NoError(t, PrepareTclaudeLayerHarnessState(layer))
	bwrap, _, err := ResolveTclaudeLayer(sandboxpolicy.NetworkFiltered, sandboxpolicy.RootConstructed)
	require.NoError(t, err)
	connect := func(m *pifixture.Mock) string {
		return fmt.Sprintf("timeout 3 bash -c 'echo > /dev/tcp/%s/%d'", addr, port(m))
	}
	probe := connect(provider) + " || exit 77; if " + connect(other) + "; then exit 78; fi; "
	command := probe + clcommon.ShellQuoteArg(exe.Path) + " run --standalone -- probe"
	wrapped, err := WrapTclaudeLayerSpec(bwrap, layer, command)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", wrapped)
	cmd.Dir = work
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	cmd.Env = []string{
		"HOME=" + home, "PATH=" + os.Getenv("PATH"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local/share/tclaude-opencode2"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local/state/tclaude-opencode2"),
		"OPENCODE_CONFIG_DIR=" + filepath.Join(home, ".config/tclaude-opencode2/opencode"),
		"OPENCODE_DISABLE_MODELS_FETCH=1", "OPENCODE_DISABLE_AUTOUPDATE=1",
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Positive(t, provider.Calls(), "%s", out)
	require.Contains(t, string(out), "mock reply")
}
