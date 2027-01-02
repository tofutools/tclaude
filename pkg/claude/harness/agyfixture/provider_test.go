package agyfixture

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// TestLocalProvider uses a different, empty home even when a lab account
// was supplied to TestCLI. The dummy key is only valid at this listener.
func TestLocalProvider(t *testing.T) {
	binary := os.Getenv("TCLAUDE_TEST_AGY")
	if binary == "" {
		t.Skip("set TCLAUDE_TEST_AGY to an absolute agy path")
	}
	require.True(t, filepath.IsAbs(binary))
	home, cwd := testutil.CanonicalTempDir(t), testutil.CanonicalTempDir(t)
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"modelProvider":"gemini"}`), 0600))
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, ":streamGenerateContent") || r.Header.Get("X-Goog-Api-Key") != "fixture-only" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		mu.Lock()
		requests = append(requests, string(data))
		turn := len(requests)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		// Ask for harmless marker files in this test's temporary cwd.
		var call string
		switch turn {
		case 4:
			call = `{"name":"run_command","args":{"CommandLine":"touch command-marker","toolSummary":"fixture","WaitMsBeforeAsync":5000}}`
		case 5:
			path, _ := json.Marshal(filepath.Join(cwd, "write-marker"))
			call = fmt.Sprintf(`{"name":"write_file","args":{"Path":%s,"Content":"test"}}`, path)
		}
		if call != "" {
			_, _ = fmt.Fprintf(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":%s}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":23,"candidatesTokenCount":4,"totalTokenCount":27}}

`, call)
			return
		}
		_, _ = io.WriteString(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"fixture-answer"}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":23,"candidatesTokenCount":4,"totalTokenCount":27}}

`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	tmp := testutil.CanonicalTempDir(t)
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = cwd
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + tmp, "BROWSER=/bin/false", "GEMINI_API_KEY=fixture-only", "GOOGLE_GEMINI_BASE_URL=" + server.URL}
		cmd.WaitDelay = 2 * time.Second
		return cmd
	}
	version, err := command("--version").Output()
	require.NoError(t, err)
	require.Equal(t, pinned, strings.TrimSpace(string(version)))
	ids := probeSessionPair(t, command("acp", "--disable-telemetry"), cwd, false)
	ask := func(id, prompt string, turns, calls int) {
		t.Helper()
		out, err := command("--no-server", "--disable-slash-commands", "--output-format=json", "--settings", `{"permissions":{"deny":["command(*)","write_file(*)","mcp(*)"]}}`, "--conversation", id, "--print="+prompt).Output()
		var result struct {
			ID               string `json:"conversation_id"`
			Status, Response string
			Turns            int `json:"num_turns"`
			Usage            struct {
				Total int `json:"total_tokens"`
			}
		}
		require.NoError(t, json.Unmarshal(out, &result))
		require.Equal(t, id, result.ID)
		require.Equal(t, turns, result.Turns)
		if turns == 0 {
			require.Error(t, err)
			require.Equal(t, "ERROR", result.Status)
			return
		}
		require.NoError(t, err)
		require.Equal(t, "SUCCESS", result.Status)
		require.Equal(t, "fixture-answer", strings.TrimSpace(result.Response))
		require.Equal(t, 27*calls, result.Usage.Total)
	}
	allocator := harness.MustGet(harness.AgyName).Spawn.(harness.LaunchSessionProvider)
	env := command().Env
	fresh, err := allocator.PrepareSession(ctx, binary, cwd, "", env, nil)
	require.NoError(t, err)
	require.NotContains(t, ids, fresh)
	_, err = allocator.PrepareSession(ctx, binary, cwd, "02345678-1111-4444-8888-0123456789ab", env, nil)
	require.Error(t, err)
	ask(ids[0], "--first-9831", 1, 1)
	ask(ids[1], "second-7624", 1, 1)
	loaded, err := allocator.PrepareSession(ctx, binary, cwd, ids[0], env, nil)
	require.NoError(t, err)
	require.Equal(t, ids[0], loaded)
	ask(ids[0], "followup-7148", 2, 2)
	ask("ef281433-b1dc-4000-81d4-80456eef15ae", "absent-8163", 0, 0)
	ask(ids[1], "permission-check", 2, 4)
	require.NoFileExists(t, filepath.Join(cwd, "command-marker"))
	require.NoFileExists(t, filepath.Join(cwd, "write-marker"))
	checkHistory(t, command, cwd, ids[:], fresh)
	ask(fresh, "third-4082", 1, 1)
	checkHistory(t, command, cwd, append(ids[:], fresh), "")
	status, err := command("server", "status").CombinedOutput()
	require.NoError(t, err)
	require.Contains(t, string(status), "Status: inactive")
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, requests, 7)
	require.Contains(t, requests[4], "Permission denied for command")
	require.Contains(t, requests[5], "Permission denied for write_file")
	require.Contains(t, requests[0], "--first-9831")
	require.Contains(t, requests[1], "second-7624")
	require.NotContains(t, requests[1], "--first-9831")
	require.Contains(t, requests[2], "--first-9831")
	require.Contains(t, requests[2], "followup-7148")
	require.NotContains(t, requests[2], "second-7624")
	require.Contains(t, requests[3], "second-7624")
	require.NotContains(t, requests[3], "--first-9831")
	require.NotContains(t, requests[3], "followup-7148")
}

// Compare native IDs, including a session created but never prompted.
// The disposable account fits on a single page. Never parse a title as an ID.
func checkHistory(t *testing.T, command func(...string) *exec.Cmd, cwd string, ids []string, empty string) {
	t.Helper()
	out, err := command("conversations", "list", "--limit", "0").CombinedOutput()
	require.NoError(t, err)
	if empty != "" {
		require.Contains(t, string(out), empty)
	}
	for _, id := range ids {
		require.Contains(t, string(out), id)
	}
	c, stop := startACP(t, command("acp", "--disable-telemetry"))
	defer stop()
	for i, path := range []string{"", cwd, testutil.CanonicalTempDir(t)} {
		params := map[string]string{}
		if path != "" {
			params["cwd"] = path
		}
		require.NoError(t, c.request(i+2, "session/list", params))
		reply, err := c.read()
		require.NoError(t, err)
		require.Equal(t, i+2, *reply.ID)
		require.Nil(t, reply.Error)
		if path != "" && path != cwd {
			require.Empty(t, reply.Result.Sessions)
			continue
		}
		var got []string
		for _, session := range reply.Result.Sessions {
			require.Equal(t, cwd, session.Cwd)
			got = append(got, session.ID)
		}
		require.ElementsMatch(t, ids, got, "filter %q", path)
	}
}
