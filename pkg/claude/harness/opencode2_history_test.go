package harness

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const oc2Source = "ses_eb20f3d2-3823-4142-a457-b73a486016b2"
const oc2Example = `{"info":{"id":"` + oc2Source + `","outcome":"succeeded","time":{"idle":2,"busy":1}},"messages":[
{"id":"msg_a","type":"user","text":"hello","files":[]},
{"id":"msg_b","type":"assistant","model":{"id":"mock","providerID":"lab"},"time":{"completed":1},"content":[{"type":"text","text":"world"}],"finish":"stop"},
{"id":"msg_c","type":"idle","outcome":"succeeded"}]}`

func TestOpenCode2Transfer(t *testing.T) {
	h := openCode2History{}
	require.NoError(t, h.Validate([]byte(oc2Example), oc2Source))
	require.Error(t, h.Validate([]byte(oc2Example), "ses_nativeV1"))
	for _, v := range [][2]string{
		{"msg_b", "msg_a"}, {"\"busy\":1", "\"busy\":3"}, {`"files":[]`, `"files":[{"url":"file:///home/test"}]`}, {`"info":{`, `"info":{"permission":"allow",`}, {`"type":"text"`, `"type":"tool"`}, {`"completed":1`, `"completed":0`}, {"msg_a", "../msg_a"},
	} {
		require.Error(t, h.Validate([]byte(strings.Replace(oc2Example, v[0], v[1], 1)), oc2Source), v[1])
	}
	require.Error(t, h.Validate([]byte(oc2Example+"{}"), oc2Source))
	require.Error(t, h.WithLimits(100, 0).Validate([]byte(oc2Example), oc2Source))
	require.Error(t, h.WithLimits(0, 40).Validate([]byte(oc2Example), oc2Source))
}

// Set TCLAUDE_TEST_OPENCODE2 to the 2.7.0 binary. No existing profile,
// credentials, project or server is used.
func TestOpenCode2NativeClone(t *testing.T) {
	binary := os.Getenv("TCLAUDE_TEST_OPENCODE2")
	if binary == "" {
		t.Skip("requires OpenCode 2")
	}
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
	bin, env, err := openCode2DirectCLI()
	require.NoError(t, err)
	send := func(dir, id, prompt string) {
		cmd := exec.CommandContext(t.Context(), bin, "run", "--standalone", "--session", id, "--", prompt)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		require.Contains(t, string(out), "LAB-PONG")
	}
	send(src, oc2Source, "hello")
	h := openCode2History{}
	raw, err := h.Export(oc2Source, src)
	require.NoError(t, err)
	clone, cleanup, err := h.Import(raw, oc2Source, dst)
	require.NoError(t, err)
	require.NotEqual(t, oc2Source, clone)
	send(dst, clone, "followup")
	copied, err := h.read(clone, dst)
	require.NoError(t, err)
	require.Equal(t, "hello", *copied.Messages[0].Text)
	require.Equal(t, "followup", *copied.Messages[3].Text)
	cleanup()
	exists, err := (openCode2ConvStore{}).Exists(clone, "")
	require.NoError(t, err)
	require.False(t, exists)
	original, err := h.read(oc2Source, src)
	require.NoError(t, err)
	require.Len(t, original.Messages, 3)
	require.NotEqual(t, original.Messages[0].ID, copied.Messages[0].ID)
	require.NoFileExists(t, filepath.Join(home, "legacy.db"))
}
