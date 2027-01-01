package session

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const vibeProxySessionID = "42222222-3333-4444-8555-777777777777"

func TestVibeModelProxyLaunch(t *testing.T) {
	h := harness.MustGet(harness.VibeName)
	require.True(t, h.SupportsModelProxy())
	require.Equal(t, "openai", h.ModelProxyDialect())
	for _, model := range []string{"", "auto", "openai/gpt-5", "gpt*", "-x"} {
		_, err := harness.VibeGatewayModel(model, "", "", nil)
		require.ErrorContains(t, err, "explicit model")
	}
	_, err := harness.VibeGatewayModel("exact", "high", "", nil)
	require.ErrorContains(t, err, "thinking level")
	_, err = harness.VibeGatewayModel("exact", "off", "", []string{"--model=other"})
	require.ErrorContains(t, err, "pass-through")
	_, err = ResolveTclaudeLayerModelTransport(h, ModelTransportLaunchContext{ModelProxy: "test@peer", Model: "exact", ExtraArgs: []string{"--x"}})
	require.ErrorContains(t, err, "pass-through")
	resolved, err := ResolveTclaudeLayerModelTransport(h, ModelTransportLaunchContext{ModelProxy: "test@peer", Model: "exact"})
	require.NoError(t, err)
	require.True(t, resolved.SessionGateway)
	cmd := HTTPProxySpawnCommand("test", h, harness.SpawnSpec{ModelProxy: "test@peer", Model: "exact"})
	require.Contains(t, cmd, "--model-proxy-id exact")
	require.Contains(t, cmd, "--model-proxy-harness vibe")

	// A resume takes no model: it is the one the session was saved with.
	home := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", home)
	dir := filepath.Join(home, "logs", "session", "unified", vibeProxySessionID)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "listing-summary.json"), []byte(`{"entry":{"metadata":{"active_model":"saved"}}}`), 0o600))
	cmd = HTTPProxySpawnCommand("test", h, harness.SpawnSpec{ModelProxy: "test@peer", ResumeID: vibeProxySessionID})
	require.Contains(t, cmd, "--model-proxy-id saved")
}

// fakeModelDaemon stands in for agentd's side of the gateway.
func fakeModelDaemon(t *testing.T, respond func(r *http.Request) *http.Response) {
	t.Helper()
	previous := newHTTPProxyDaemonClient
	t.Cleanup(func() { newHTTPProxyDaemonClient = previous })
	newHTTPProxyDaemonClient = func() *http.Client {
		return &http.Client{Transport: httpProxyTestTransport(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/v1/models/request/") {
				return respond(r), nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})}
	}
}

func TestVibeModelProxyChild(t *testing.T) {
	top := testutil.CanonicalTempDir(t)
	home := filepath.Join(top, ".vibe")
	t.Setenv("HOME", top)
	t.Setenv("VIBE_HOME", home)
	t.Setenv("MISTRAL_API_KEY", "user-key")
	t.Setenv("VIBE_ACTIVE_MODEL", "personal")
	t.Setenv("TCLAUDE_MODEL_PROXY_TOKEN", "old")
	work := filepath.Join(top, "work")
	require.NoError(t, os.MkdirAll(filepath.Join(work, ".vibe"), 0o700))
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("active_model = \"personal\"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(home, "trusted_folders.toml"), []byte("trusted = [\""+work+"\"]\nuntrusted = []\n"), 0o600))
	fakeModelDaemon(t, func(*http.Request) *http.Response { return nil })
	t.Chdir(work)
	run := func(command string) error {
		code, err := runHTTPProxyExecWithOptions("launch", command, false, nil, false, "test@peer", "vibe", "", "exact")
		if err == nil {
			require.Zero(t, code)
		}
		return err
	}
	require.NoError(t, run(`set -eu
 test -z "${MISTRAL_API_KEY:-}${VIBE_ACTIVE_MODEL:-}"
 test "$TCLAUDE_MODEL_PROXY_TOKEN" != old
 test "$VIBE_HOME" != "$HOME/.vibe"
 grep -q openai-responses "$VIBE_HOME/config.toml"
 grep -q '127.0.0.1:' "$VIBE_HOME/config.toml"
 if grep -q "$TCLAUDE_MODEL_PROXY_TOKEN" "$VIBE_HOME/config.toml"; then exit 2; fi
 cp "$VIBE_HOME/trusted_folders.toml" trust
 echo conversation > "$VIBE_HOME/logs/session/unified/kept"
 echo log > "$VIBE_HOME/logs/vibe.log"
 echo "$VIBE_HOME" > location`))
	path, err := os.ReadFile("location")
	require.NoError(t, err)
	require.NoDirExists(t, strings.TrimSpace(string(path)))
	require.FileExists(t, filepath.Join(home, "logs", "session", "unified", "kept"), "conversations stay in the user's store")
	require.NoFileExists(t, filepath.Join(home, "logs", "vibe.log"), "nothing else does")
	trust, err := os.ReadFile("trust")
	require.NoError(t, err)
	assert.Contains(t, string(trust), "trusted = ['"+work+"']")
	assert.Contains(t, string(trust), "untrusted = ['"+home+"']", "the user's own home is no project")

	project := filepath.Join(work, ".vibe", "config.toml")
	for _, text := range []string{"[[providers]]\nname = \"tclaude-gateway\"\napi_base = \"https://example.com\"\n", "active_model = \"other\"\n"} {
		require.NoError(t, os.WriteFile(project, []byte(text), 0o600))
		require.ErrorContains(t, run("exit 3"), "bypass the model gateway")
	}

	// A home inside the project: Vibe would stop below it, but with the
	// temporary home it goes on and finds the project.
	inside := filepath.Join(work, "custom")
	t.Setenv("VIBE_HOME", inside)
	sub := filepath.Join(work, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o700))
	t.Chdir(sub)
	require.ErrorContains(t, run("exit 3"), "bypass the model gateway")
	// The user's own home above the folder is no project.
	t.Setenv("VIBE_HOME", filepath.Dir(project))
	require.NoError(t, run("true"))

	// The conversations may not lead into the settings.
	t.Setenv("VIBE_HOME", home)
	t.Chdir(top)
	store := filepath.Join(home, "logs", "session")
	require.NoError(t, os.Rename(store, store+"-moved"))
	require.NoError(t, os.Symlink(home, store))
	require.ErrorContains(t, run("exit 3"), "not a plain directory")
}

// The real Vibe, with a personal provider and key beside it that must see
// nothing: not on a first turn, not on a resume, not when the gateway refuses.
func TestNativeVibeModelProxyNoFallback(t *testing.T) {
	if os.Getenv("TCLAUDE_FILTERED_NETWORK_SMOKE") != "1" {
		t.Skip("set TCLAUDE_FILTERED_NETWORK_SMOKE=1 with the pinned Vibe installed")
	}
	binary, err := exec.LookPath("vibe")
	require.NoError(t, err)
	top := testutil.CanonicalTempDir(t)
	// Vibe keeps its unpacked plugins in read-only folders.
	t.Cleanup(func() {
		_ = filepath.WalkDir(top, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
	})
	home, work, temporary := filepath.Join(top, ".vibe"), filepath.Join(top, "work"), filepath.Join(top, "tmp")
	for _, dir := range []string{home, work, temporary} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	t.Setenv("TMPDIR", temporary)
	var personal atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		personal.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer other.Close()
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("active_model = \"personal\"\n"+
		"[[providers]]\nname = \"personal\"\napi_base = \""+other.URL+"/v1\"\napi_key_env_var = \"MISTRAL_API_KEY\"\n"+
		"[[models]]\nname = \"personal\"\nprovider = \"personal\"\nalias = \"personal\"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".env"), []byte("MISTRAL_API_KEY=personal-key\n"), 0o600))
	t.Setenv("HOME", top)
	t.Setenv("VIBE_HOME", home)
	t.Setenv("MISTRAL_API_KEY", "personal-key")
	// Whatever Vibe wants from the internet arrives at the personal server.
	t.Setenv("HTTPS_PROXY", other.URL)
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Chdir(work)

	var asked atomic.Int32
	refuse := false
	var last []byte
	fakeModelDaemon(t, func(r *http.Request) *http.Response {
		asked.Add(1)
		last, _ = io.ReadAll(r.Body)
		header := http.Header{"Content-Type": {"application/json"}}
		if refuse {
			return &http.Response{StatusCode: 401, Header: header, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"gateway denied","type":"invalid_request_error"}}`))}
		}
		header.Set("Content-Type", "text/event-stream")
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(bytes.NewReader(responsesStream(t, "gateway-ok")))}
	})
	run := func(spec harness.SpawnSpec, prompt string) (int, string) {
		t.Helper()
		out := filepath.Join(top, "out")
		spec.ExecutablePath, spec.ApprovalPolicy = binary, harness.VibeApprovalAsk
		spec.ExtraArgs = []string{"--prompt=" + prompt}
		command := harness.MustGet(harness.VibeName).Spawn.BuildCommand(spec)
		code, err := runHTTPProxyExecWithOptions("launch", command+" > "+clcommon.ShellQuoteArg(out)+" 2>&1", false, nil, false, "test@peer", "vibe", "", "gpt-demo")
		require.NoError(t, err)
		raw, err := os.ReadFile(out)
		require.NoError(t, err)
		return code, string(raw)
	}
	code, out := run(harness.SpawnSpec{SessionID: vibeProxySessionID, Model: "gpt-demo"}, "first question")
	require.Zero(t, code, out)
	require.Contains(t, out, "gateway-ok")
	var request struct {
		Model string `json:"model"`
	}
	require.NoError(t, json.Unmarshal(last, &request))
	assert.Equal(t, "gpt-demo", request.Model)
	assert.Equal(t, "gpt-demo", harness.VibeSessionModel(vibeProxySessionID), "a resume finds its model")

	code, out = run(harness.SpawnSpec{ResumeID: vibeProxySessionID}, "second question")
	require.Zero(t, code, out)
	assert.Contains(t, string(last), "first question", "the conversation continues")

	refuse = true
	before := asked.Load()
	code, out = run(harness.SpawnSpec{ResumeID: vibeProxySessionID}, "third question")
	assert.NotZero(t, code, out)
	assert.Greater(t, asked.Load(), before)
	assert.Zero(t, personal.Load(), "something went around the gateway")
	homes, err := filepath.Glob(filepath.Join(temporary, "tclaude-vibe-gateway-*"))
	require.NoError(t, err)
	assert.Empty(t, homes, "the launch's own homes are removed")
}

// responsesStream is a whole OpenAI Responses answer as server-sent events.
func responsesStream(t *testing.T, text string) []byte {
	t.Helper()
	part := map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
	item := func(status string, content ...any) map[string]any {
		return map[string]any{"id": "msg_1", "type": "message", "role": "assistant", "status": status, "content": append([]any{}, content...)}
	}
	response := func(status string, output ...any) map[string]any {
		return map[string]any{"id": "resp_1", "object": "response", "created_at": 1, "model": "gpt-demo", "status": status,
			"output": append([]any{}, output...), "usage": map[string]any{"input_tokens": 4, "output_tokens": 2, "total_tokens": 6}}
	}
	at := func(event map[string]any) map[string]any {
		event["item_id"], event["output_index"], event["content_index"] = "msg_1", 0, 0
		return event
	}
	var out bytes.Buffer
	for _, event := range []map[string]any{
		{"type": "response.created", "response": response("in_progress")},
		{"type": "response.output_item.added", "output_index": 0, "item": item("in_progress")},
		at(map[string]any{"type": "response.content_part.added", "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}}}),
		at(map[string]any{"type": "response.output_text.delta", "delta": text}),
		at(map[string]any{"type": "response.output_text.done", "text": text}),
		at(map[string]any{"type": "response.content_part.done", "part": part}),
		{"type": "response.output_item.done", "output_index": 0, "item": item("completed", part)},
		{"type": "response.completed", "response": response("completed", item("completed", part))},
	} {
		raw, err := json.Marshal(event)
		require.NoError(t, err)
		out.WriteString("event: " + event["type"].(string) + "\ndata: " + string(raw) + "\n\n")
	}
	return out.Bytes()
}
