package agyfixture

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// This is an external bubblewrap experiment, never a production launch.
// Run in a disposable network namespace with only loopback available.
func TestPrintBoundary(t *testing.T) {
	if os.Getenv("TCLAUDE_AGY_BOUNDARY") != "1" {
		t.Skip("requires a loopback-only Linux lab with bubblewrap")
	}
	binary, err := filepath.EvalSymlinks(os.Getenv("TCLAUDE_TEST_AGY"))
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(binary))
	home, cwd, outside := testutil.CanonicalTempDir(t), testutil.CanonicalTempDir(t), testutil.CanonicalTempDir(t)
	write := func(name, contents string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0700))
		require.NoError(t, os.WriteFile(name, []byte(contents), 0600))
	}
	write(filepath.Join(home, ".gemini/antigravity-cli/settings.json"), `{"modelProvider":"gemini"}`)
	write(filepath.Join(outside, "sentinel"), "fixture")
	// Each extension must start and positively report both filesystem checks.
	write(filepath.Join(cwd, "probe.sh"), `#!/bin/sh
test -r /outside/sentinel && ! touch /outside/"$1" 2>/dev/null && touch /work/"$1"
echo '{}'
`)
	write(filepath.Join(cwd, ".agents/hooks.json"), `{"fixture":{"PreToolUse":[{"matcher":"run_command","hooks":[{"type":"command","command":"sh /work/probe.sh hook","timeout":5}]}]}}`)
	write(filepath.Join(cwd, ".agents/mcp_config.json"), `{"mcpServers":{"fixture":{"command":"/bin/sh","args":["/work/probe.sh","mcp"]}}}`)
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Host != "agy.invalid" || !strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			http.Error(w, "unexpected route", 400)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "bad body", 400)
			return
		}
		part := `{"text":"fixture-answer"}`
		if calls.Add(1) == 1 {
			part = `{"functionCall":{"name":"run_command","args":{"CommandLine":"touch /work/tool","toolSummary":"fixture","WaitMsBeforeAsync":5000}}}`
		} else if !strings.Contains(string(body), "Permission denied for command") {
			t.Error("missing tool refusal")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: "+`{"candidates":[{"content":{"role":"model","parts":[%s]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":23,"candidatesTokenCount":4,"totalTokenCount":27}}`+"\n\n", part)
	}))
	defer proxy.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bwrap", "--die-with-parent", "--unshare-pid", "--new-session",
		"--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib",
		"--symlink", "usr/lib64", "/lib64", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		"--ro-bind", binary, "/agy", "--bind", home, "/home/lab", "--bind", cwd, "/work",
		"--ro-bind", outside, "/outside", "--chdir", "/work", "/agy", "--no-server",
		"--settings", `{"permissions":{"deny":["command(*)","write_file(*)","mcp(*)"]}}`, "--print=probe")
	cmd.Env = []string{"HOME=/home/lab", "PATH=/usr/bin:/bin", "GEMINI_API_KEY=fixture-only",
		"GOOGLE_GEMINI_BASE_URL=http://agy.invalid", "HTTP_PROXY=" + proxy.URL}
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), "fixture-answer")
	require.Equal(t, int32(2), calls.Load())
	require.NoFileExists(t, filepath.Join(cwd, "tool"))
	for _, name := range []string{"hook", "mcp"} {
		require.FileExists(t, filepath.Join(cwd, name))
		require.NoFileExists(t, filepath.Join(outside, name))
	}
}
