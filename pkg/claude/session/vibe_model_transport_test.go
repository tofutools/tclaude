package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// The profile's own variables decide where Vibe's settings are, as they do for
// the launch.
func TestVibeLaunchModelTransport(t *testing.T) {
	for _, name := range harness.ModelTransportProxyEnvVars() {
		t.Setenv(name, "")
	}
	home := testutil.CanonicalTempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"),
		[]byte("[[providers]]\nname = \"mistral\"\napi_base = \"https://lab.example.com/v1\"\n"), 0o600))
	h := harness.MustGet(harness.VibeName)
	launch := ModelTransportLaunchContext{
		Cwd: t.TempDir(), Environment: []sandboxpolicy.EnvironmentEntry{{Name: "VIBE_HOME", Value: home}},
	}
	resolved, err := ResolveTclaudeLayerModelTransport(h, launch)
	require.NoError(t, err)
	assert.Equal(t, "https://lab.example.com/v1", resolved.BaseURL)
	needed, err := h.ModelTransport.ResolveModelTransport(resolved)
	require.NoError(t, err)
	assert.Equal(t, []sandboxpolicy.NetworkAllowEntry{{Domain: "lab.example.com", Ports: []int{443}}}, needed.Destinations)

	launch.Environment = append(launch.Environment, sandboxpolicy.EnvironmentEntry{Name: "VIBE_PROVIDERS", Value: "[]"})
	_, err = ResolveTclaudeLayerModelTransport(h, launch)
	require.ErrorContains(t, err, "VIBE_PROVIDERS")
}
