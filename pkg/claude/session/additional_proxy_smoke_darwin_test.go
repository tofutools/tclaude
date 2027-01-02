//go:build darwin

package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// TestAdditionalDarwinProxyHarnesses checks the actual CLI's model CONNECT
// against the Seatbelt launcher. A reserved .invalid endpoint isolates the
// model request from telemetry. The proxy decides before DNS; no login,
// reachable provider or successful inference is required.
func TestAdditionalDarwinProxyHarnesses(t *testing.T) {
	if os.Getenv("TCLAUDE_SANDBOX_V2_SMOKE") != "1" {
		t.Skip("requires pinned macOS proxy harnesses")
	}
	tc := os.Getenv("TCLAUDE_SANDBOX_V2_TCLAUDE_BINARY")
	require.True(t, filepath.IsAbs(tc))
	const prompt = "Reply with exactly ok."
	for _, s := range []darwinProxyCooperationScenario{
		{name: "vibe", version: harness.VibePinnedVersion, origin: "vibe-model.invalid",
			args: []string{"--prompt=" + prompt}, env: []string{"MISTRAL_API_KEY=fixture-only"},
			prepare: func(t *testing.T, w string) []string {
				dir := filepath.Join(w, ".vibe")
				// Vibe makes its plugin cache read-only. Restore directory modes
				// before TempDir removes this disposable home.
				t.Cleanup(func() {
					require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, e error) error {
						if e == nil && d.IsDir() {
							return os.Chmod(path, 0700)
						}
						return e
					}))
				})
				require.NoError(t, os.MkdirAll(dir, 0700))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`active_model = "smoke"
[[providers]]
name = "smoke"
api_base = "https://vibe-model.invalid/v1"
api_key_env_var = "MISTRAL_API_KEY"
[[models]]
name = "smoke"
provider = "smoke"
alias = "smoke"
`), 0600))
				return []string{"VIBE_HOME=" + dir}
			}},
		{name: "opencode2", version: "2.7.0", origin: "oc2-model.invalid",
			args: []string{"run", "--session", "ses_75ac7f98-382a-4706-9355-06baaee58daa", "--agent", "plan", "--model", "lab/mock", prompt},
			env:  []string{"OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1"},
			prepare: func(t *testing.T, w string) []string {
				dir := filepath.Join(w, "config")
				require.NoError(t, os.MkdirAll(dir, 0700))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(`{"enabled_providers":["lab"],"model":"lab/mock","provider":{"lab":{"npm":"@ai-sdk/openai-compatible","name":"lab","options":{"baseURL":"https://oc2-model.invalid/v1","apiKey":"fixture-only"},"models":{"mock":{"name":"Mock"}}}}}`), 0600))
				return []string{"OPENCODE_CONFIG_DIR=" + dir, "XDG_DATA_HOME=" + w + "/data", "XDG_STATE_HOME=" + w + "/state", "XDG_CACHE_HOME=" + w + "/cache"}
			}},
	} {
		t.Run(s.name, func(t *testing.T) {
			s.binary = requirePinnedDarwinProxyHarness(t, s.name, s.version)
			d, out := runDarwinProxyCooperationScenario(t, tc, s)
			require.Contains(t, out, darwinProxyCooperationMarker)
			require.True(t, darwinProxyDecisionsIncludeHTTP(d, s.origin, 443, "allowed"), formatDarwinProxyDecisions(d))
			require.True(t, darwinProxyDecisionsIncludeRefusal(d, darwinProxyCooperationDenied), formatDarwinProxyDecisions(d))
		})
	}
}
