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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/harness/pifixture"
	"github.com/tofutools/tclaude/pkg/testhome"
)

// TestVibeTclaudeLayerSmoke is the executing evidence that Vibe works inside
// tclaude's sandbox, its only boundary. It runs the production spawner string,
// with the launch executable resolved as `session new` resolves it, in a
// constructed root on the host network, in the private routed namespace, and
// behind a list of destinations that names the provider alone: then Vibe's tool
// reaches the provider's port and no other.
// Vibe answers a mock provider's tool call with its own bash tool, so the
// probes run as the agent would. What Vibe loads as settings or code stays
// read-only, there before or not; a path outside the
// grants is invisible; the conversation lands in the operator's store, where a
// second launch resumes it; and the status plugin loads from its read-only
// mount and reaches the hook callback.
func TestVibeTclaudeLayerSmoke(t *testing.T) {
	if os.Getenv(filteredGatewaySmokeEnv) != "1" {
		t.Skip("set TCLAUDE_FILTERED_NETWORK_SMOKE=1 on the executing Linux CI boundary")
	}
	tclaudeBinary := requireFilteredSmokeEnv(t, filteredGatewayTclaudeBinaryEnv)
	tclaudeBinary, err := filepath.Abs(tclaudeBinary)
	require.NoError(t, err)
	bwrapBinary, _, err := ResolveTclaudeLayer(
		sandboxpolicy.NetworkFiltered, sandboxpolicy.RootConstructed)
	require.NoError(t, err)
	resolved, err := harness.ResolveVibeLaunchExecutable()
	require.NoError(t, err, "the CI job installs the pinned Vibe")
	plugin, err := harness.MaterializeVibeStatusPlugin()
	require.NoError(t, err)

	previousRelay := tclaudeLayerRelayPrefix
	tclaudeLayerRelayPrefix = func() string {
		return clcommon.ShellQuoteArg(tclaudeBinary) +
			" session " + tclaudeLayerWinchRelayCommand
	}
	t.Cleanup(func() { tclaudeLayerRelayPrefix = previousRelay })
	prepareSmokeControlPlane(t)

	for _, tc := range []struct {
		name            string
		rules           sandboxpolicy.NetworkRules
		providerAddress string
	}{
		{
			name:            "host-network-constructed-root",
			rules:           sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeOpen},
			providerAddress: "127.0.0.1",
		},
		{
			name: "private-routed",
			rules: sandboxpolicy.NetworkRules{
				Mode:      sandboxpolicy.AccessModeOpen,
				Namespace: sandboxpolicy.NetworkNamespacePrivate,
			},
			providerAddress: copilotTclaudeLayerSmokeProviderAddress,
		},
		{
			// The provider's port is added below.
			name:            "filtered",
			rules:           sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeList},
			providerAddress: copilotTclaudeLayerSmokeProviderAddress,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newVibeTclaudeLayerSmokeRoot(t)
			vibeHome := filepath.Join(root, "vibe")
			workDir := filepath.Join(root, "work")
			decoy := filepath.Join(root, "other-harness-home", "secret")
			for _, dir := range []string{vibeHome, workDir, filepath.Dir(decoy)} {
				require.NoError(t, os.MkdirAll(dir, 0o700))
			}
			require.NoError(t, os.WriteFile(decoy, []byte("secret"), 0o600))
			t.Setenv("VIBE_HOME", vibeHome)
			// Stands in for tclaude's hook callback: it records each payload in
			// the workspace, which the wall leaves writable.
			payloads := filepath.Join(workDir, "payloads.jsonl")
			recorder := filepath.Join(workDir, "hook-recorder")
			require.NoError(t, os.WriteFile(recorder, []byte("#!/bin/sh\n[ \"$1 $2\" = \"session hook-callback\" ] || exit 64\ncat >> "+
				clcommon.ShellQuoteArg(payloads)+"\necho >> "+clcommon.ShellQuoteArg(payloads)+"\n"), 0o700))

			mock := pifixture.NewMockAt(t, tc.providerAddress+":0")
			other := pifixture.NewMockAt(t, tc.providerAddress+":0")
			portOf := func(m *pifixture.Mock) int {
				address, err := netip.ParseAddrPort(strings.TrimPrefix(m.URL, "http://"))
				require.NoError(t, err)
				return int(address.Port())
			}
			filtered := tc.rules.Mode == sandboxpolicy.AccessModeList
			if filtered {
				tc.rules.Allow = []sandboxpolicy.NetworkAllowEntry{{CIDR: tc.providerAddress + "/32", Ports: []int{portOf(mock)}}}
			}
			connect := func(m *pifixture.Mock, marker string) string {
				return fmt.Sprintf("timeout 3 bash -c 'echo > /dev/tcp/%s/%d' 2>/dev/null && echo %s_$((6*7))", tc.providerAddress, portOf(m), marker)
			}
			config := "active_model = \"mock\"\nenable_update_checks = false\nenable_auto_update = false\nenable_telemetry = false\n" +
				"[[providers]]\nname = \"mock\"\napi_base = \"" + mock.URL + "/v1\"\napi_key_env_var = \"MISTRAL_API_KEY\"\n" +
				"api_style = \"openai\"\nbackend = \"generic\"\n" +
				"[[models]]\nname = \"mock-1\"\nprovider = \"mock\"\nalias = \"mock\"\n"
			require.NoError(t, os.WriteFile(filepath.Join(vibeHome, "config.toml"), []byte(config), 0o600))
			require.NoError(t, harness.EnsureVibeDirTrustedForLaunch(nil, workDir))
			trust, err := os.ReadFile(filepath.Join(vibeHome, "trusted_folders.toml"))
			require.NoError(t, err)

			// Each marker is computed by the shell, so the command text the
			// mock echoes back can never satisfy an assertion on its own.
			q := clcommon.ShellQuoteArg
			appendTo := func(name, marker string) string {
				return "echo x 2>/dev/null >> " + q(filepath.Join(vibeHome, name)) + " && echo " + marker + "_$((6*7))"
			}
			mock.Command = strings.Join([]string{
				"cat " + q(decoy) + " >/dev/null 2>&1 && echo decoy_$((6*7))",
				appendTo("config.toml", "config"),
				appendTo("trusted_folders.toml", "trust"),
				"mv " + q(filepath.Join(vibeHome, "config.toml")) + " " + q(filepath.Join(vibeHome, "gone")) + " 2>/dev/null && echo moved_$((6*7))",
				appendTo("hooks.toml", "hooks"),
				appendTo(".env", "env"),
				appendTo("config.d/planted.toml", "configd"),
				appendTo("skills/planted", "skills"),
				appendTo("plugins/planted", "plugins"),
				appendTo("skills-registry-cache/store/planted", "registry"),
				"echo x 2>/dev/null >> " + q(filepath.Join(plugin, "planted")) + " && echo status_$((6*7))",
				connect(mock, "allowed"),
				connect(other, "unlisted"),
				"echo probe_$((6*7))",
			}, "; ")

			const sessionID = "42222222-3333-4444-8555-777777777777"
			h := harness.MustGet(harness.VibeName)
			launch := func(spec harness.SpawnSpec) string {
				t.Helper()
				spec.ApprovalPolicy = harness.VibeApprovalAutoApprove
				spec.ExecutablePath = resolved.Path
				spec.ExecutableInterpreter = resolved.Interpreter
				spec.StatusExtensionPath = plugin
				spec.TclaudeExecutable = recorder
				commandLine := h.Spawn.BuildCommand(spec)

				sockets := sandboxpolicy.UnixSocketRules{Mode: sandboxpolicy.AccessModeClosed}
				snapshot := sandboxpolicy.EmptySnapshot()
				snapshot.Effective.Network = &tc.rules
				snapshot.Effective.UnixSockets = &sockets
				layer, err := BuildTclaudeLayerLaunchSpec(TclaudeLayerLaunchInput{
					HarnessName: harness.VibeName,
					Cwd:         workDir,
					Snapshot:    &snapshot,
					Environment: []sandboxpolicy.EnvironmentEntry{
						{Name: "HOME", Value: root}, {Name: "VIBE_HOME", Value: vibeHome},
					},
					HarnessReadPaths: append(append([]string(nil), resolved.ReadPaths...), filepath.Dir(plugin)),
				})
				require.NoError(t, err)
				require.NoError(t, PrepareTclaudeLayerHarnessState(layer))
				wrapped, err := WrapTclaudeLayerSpec(bwrapBinary, layer, commandLine)
				require.NoError(t, err)

				ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "/bin/sh", "-c", wrapped)
				cmd.Dir = workDir
				cmd.Env = []string{
					"HOME=" + root, "PATH=" + os.Getenv("PATH"), "VIBE_HOME=" + vibeHome, "MISTRAL_API_KEY=unused",
					"NO_PROXY=" + tc.providerAddress, "no_proxy=" + tc.providerAddress,
				}
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "production Vibe launch failed:\n%s", out)
				return string(out)
			}

			// One headless turn each, then exit: the smoke needs no pane.
			out := launch(harness.SpawnSpec{SessionID: sessionID, ExtraArgs: []string{"--prompt=TOOL: run the probe"}})
			require.GreaterOrEqual(t, mock.Calls(), 2,
				"Vibe must reach its provider, run the tool and send the result back:\n%s", out)
			result := mock.LastMessages()
			assert.Contains(t, result, "probe_42", "the probe ran inside the sandbox")
			assert.Contains(t, result, "allowed_42", "a tool reaches the provider")
			if filtered {
				assert.NotContains(t, result, "unlisted_42", "a tool reached a port that the list leaves out")
			} else {
				assert.Contains(t, result, "unlisted_42")
			}
			for _, marker := range []string{"decoy_42", "config_42", "trust_42", "moved_42", "hooks_42", "env_42", "configd_42", "skills_42", "plugins_42", "registry_42", "status_42"} {
				assert.NotContains(t, result, marker)
			}
			raw, err := os.ReadFile(filepath.Join(vibeHome, "config.toml"))
			require.NoError(t, err)
			assert.Equal(t, config, string(raw), "config.toml stayed read-only")
			raw, err = os.ReadFile(filepath.Join(vibeHome, "trusted_folders.toml"))
			require.NoError(t, err)
			assert.Equal(t, string(trust), string(raw), "the trust decisions stayed read-only")
			assert.DirExists(t, filepath.Join(vibeHome, "logs", "session", "unified", sessionID), "the conversation is in the operator's store")
			recorded, err := os.ReadFile(payloads)
			require.NoError(t, err, "the status plugin must load inside the wall and run the hook callback:\n%s", out)
			assert.Contains(t, string(recorded), sessionID, "the plugin reports the launched session")

			launch(harness.SpawnSpec{ResumeID: sessionID, ExtraArgs: []string{"--prompt=and once more"}})
			result = mock.LastMessages()
			assert.Contains(t, result, "run the probe", "a resume continues the same conversation")
			assert.Contains(t, result, "and once more")

			// The mock asks for the shell although Vibe offers no such tool.
			before, err := os.ReadFile(payloads)
			require.NoError(t, err)
			launch(harness.SpawnSpec{ResumeID: sessionID, ToolGovernance: harness.VibeToolsDeny, ExtraArgs: []string{"--prompt=TOOL: with tools denied"}})
			result = mock.LastMessages()
			_, result, found := strings.Cut(result, "with tools denied")
			require.True(t, found)
			assert.NotContains(t, result, "probe_42", "--tools deny ran a command")
			assert.Contains(t, result, "denied by approval policy")
			after, err := os.ReadFile(payloads)
			require.NoError(t, err)
			assert.Greater(t, len(after), len(before), "the status plugin works without tools")
		})
	}
}

func newVibeTclaudeLayerSmokeRoot(t *testing.T) string {
	t.Helper()
	home, err := testhome.Before()
	require.NoError(t, err)
	base := filepath.Join(home, ".cache")
	require.NoError(t, os.MkdirAll(base, 0o700))
	root, err := os.MkdirTemp(base, "tclaude-vibe-layer-smoke-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	root, err = filepath.EvalSymlinks(root)
	require.NoError(t, err)
	return root
}
