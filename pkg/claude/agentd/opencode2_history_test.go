package agentd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// Set TCLAUDE_TEST_OPENCODE2 to the 2.7.0 binary. No existing profile,
// credentials, project or server is used.
func TestOpenCode2NativeClone(t *testing.T) {
	binary := os.Getenv("TCLAUDE_TEST_OPENCODE2")
	if binary == "" {
		t.Skip("requires OpenCode 2")
	}
	const oc2Source = "ses_eb20f3d2-3823-4142-a457-b73a486016b2"
	home := testutil.CanonicalTempDir(t)
	src, dst := filepath.Join(home, "src"), filepath.Join(home, "dst")
	config := filepath.Join(home, ".config/tclaude-opencode2/opencode")
	for _, dir := range []string{src, dst, config} {
		require.NoError(t, os.MkdirAll(dir, 0700))
	}
	require.NoError(t, os.Symlink(binary, filepath.Join(home, "opencode2")))
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/usr/bin:/bin")
	t.Setenv("OPENCODE_DISABLE_MODELS_FETCH", "1")
	t.Setenv("OPENCODE_DISABLE_AUTOUPDATE", "1")
	t.Setenv("OPENCODE_DB", filepath.Join(home, "legacy.db"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1,"model":"mock","choices":[{"index":0,"delta":{"role":"assistant","content":"LAB-PONG"},"finish_reason":null}]}`+"\n\ndata: "+`{"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1,"model":"mock","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	require.NoError(t, os.WriteFile(filepath.Join(config, "opencode.json"), fmt.Appendf(nil, `{"enabled_providers":["lab"],"model":"lab/mock","provider":{"lab":{"npm":"@ai-sdk/openai-compatible","name":"lab","options":{"baseURL":"%s/v1","apiKey":"test"},"models":{"mock":{"name":"Mock"}}}}}`, srv.URL), 0600))
	h := harness.MustGet(harness.OpenCode2Name)
	direct := h.Ask.(interface {
		DirectAskLaunch(harness.AskSpec) (string, []string, error)
	})
	bin, env, err := direct.DirectAskLaunch(harness.AskSpec{Print: true})
	require.NoError(t, err)
	send := func(dir, id, prompt string) {
		cmd := exec.CommandContext(t.Context(), bin, "run", "--standalone", "--session", id, "--", prompt)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		require.Contains(t, string(out), "LAB-PONG")
	}
	send(src, oc2Source, "hello")
	read := func(id, cwd string) []struct{ ID, Text string } {
		raw, err := h.History.Export(id, cwd)
		require.NoError(t, err)
		var data struct{ Messages []struct{ ID, Text string } }
		require.NoError(t, json.Unmarshal(raw, &data))
		return data.Messages
	}
	original := read(oc2Source, src)
	require.Len(t, original, 3)
	clone, _, cleanup, err := cloneHistory(oc2Source, dst, &durableRelaunchConfig{Harness: h.Name, Cwd: src}, nil, nil)
	require.NoError(t, err)
	require.NotEqual(t, oc2Source, clone)
	send(dst, clone, "followup")
	copied := read(clone, dst)
	require.Len(t, copied, 6)
	require.Equal(t, "hello", copied[0].Text)
	require.Equal(t, "followup", copied[3].Text)
	require.NotEqual(t, original[0].ID, copied[0].ID)
	cleanup()
	exists, err := h.Convs.Exists(clone, "")
	require.NoError(t, err)
	require.False(t, exists)

	var b agentbundle.Bundle
	defer func() { _ = b.Close() }()
	require.NoError(t, snapshotAgentHistory(&b, h, oc2Source, src))
	require.NoError(t, validateBundleHistory(h, &b))
	imported, undo, err := importBundleHistory(h, &bundleHistoryLaunch{SourceID: oc2Source, Path: b.TranscriptPath, Format: b.Manifest.History.Format}, dst)
	require.NoError(t, err)
	require.NotEqual(t, oc2Source, imported)
	require.NotEqual(t, clone, imported)
	require.Equal(t, "hello", read(imported, dst)[0].Text)
	undo()
	require.Equal(t, original, read(oc2Source, src))
	require.NoFileExists(t, filepath.Join(home, "legacy.db"))
}
