package session

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestPiModelProxyLaunch(t *testing.T) {
	h, err := harness.Resolve("pi")
	require.NoError(t, err)
	require.True(t, h.SupportsModelProxy())
	require.ErrorContains(t, harness.ValidatePiGateway("exact", "high", nil), "effort")
	require.NoError(t, harness.ValidatePiGateway("exact", "off", nil))
	require.Equal(t, "openai", h.ModelProxyDialect())
	for _, model := range []string{"", "auto", "openai/gpt-5", "model:high", "gpt*", "!command"} {
		_, err = ResolveTclaudeLayerModelTransport(h, ModelTransportLaunchContext{ModelProxy: "test@peer", Model: model})
		require.ErrorContains(t, err, "explicit model")
	}
	for _, args := range [][]string{{"--api-key", "other"}, {"--provider=personal"}, {"--extension", "x"}} {
		_, err = ResolveTclaudeLayerModelTransport(h, ModelTransportLaunchContext{ModelProxy: "test@peer", Model: "exact", ExtraArgs: args})
		require.ErrorContains(t, err, "pass-through")
	}
	resolved, err := ResolveTclaudeLayerModelTransport(h, ModelTransportLaunchContext{ModelProxy: "test@peer", Model: "exact"})
	require.NoError(t, err)
	require.True(t, resolved.SessionGateway)
	cmd := HTTPProxySpawnCommand("test", h, harness.SpawnSpec{ModelProxy: "test@peer", Model: "exact", HarnessStateDir: "/private/pi", StatusExtensionPath: "/trusted/status.ts"})
	require.Contains(t, cmd, "--model-proxy-id exact")
	require.Contains(t, cmd, "--no-extensions --provider tclaude-gateway")
	require.Contains(t, cmd, "--extension /trusted/status.ts")
	require.Contains(t, cmd, "--model exact")
	require.Equal(t, 1, strings.Count(cmd, harness.PiAgentDirEnvVar+"="))
	require.Less(t, strings.Index(cmd, "/private/pi"), strings.Index(cmd, " session http-proxy-exec"))
}

func TestPiModelProxyChild(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv(harness.PiAgentDirEnvVar, filepath.Join(home, "personal"))
	t.Setenv(harness.PiSessionDirEnvVar, filepath.Join(home, "saved"))
	t.Setenv("OPENAI_API_KEY", "user-key")
	t.Setenv("TCLAUDE_MODEL_PROXY_TOKEN", "old")
	previous := newHTTPProxyDaemonClient
	t.Cleanup(func() { newHTTPProxyDaemonClient = previous })
	newHTTPProxyDaemonClient = func() *http.Client {
		return &http.Client{Transport: httpProxyTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				var body map[string]string
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				require.Equal(t, "pi", body["harness"])
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})}
	}
	t.Chdir(home)
	code, err := runHTTPProxyExecWithOptions("launch", `set -eu
 test -z "${OPENAI_API_KEY:-}"
 test "$TCLAUDE_MODEL_PROXY_TOKEN" != old
 test "$PI_CODING_AGENT_SESSION_DIR" = "$HOME/saved"
 test "$PI_CODING_AGENT_DIR" != "$HOME/personal"
 test "$PI_OFFLINE" = 1
 grep -q 'openai-responses' "$PI_CODING_AGENT_DIR/models.json"
 grep -q '127.0.0.1:' "$PI_CODING_AGENT_DIR/models.json"
 if grep -q "$TCLAUDE_MODEL_PROXY_TOKEN" "$PI_CODING_AGENT_DIR/models.json"; then exit 2; fi
 echo "$PI_CODING_AGENT_DIR" > location`, false, nil, false, "test@peer", "pi", "", "exact")
	require.NoError(t, err)
	require.Zero(t, code)
	path, err := os.ReadFile("location")
	require.NoError(t, err)
	require.NoDirExists(t, strings.TrimSpace(string(path)))
}
