package agentd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

// TestGeminiPaneDelivery exercises the same bracketed input as sendNudgeBracket.
// Only the CLI is real. AfterAgent is Gemini's idle signal, captured before
// daemon processing. The fake generator never needs a real account.
func TestGeminiPaneDelivery(t *testing.T) {
	cli := os.Getenv("TCLAUDE_TEST_GEMINI_JS")
	if cli == "" {
		t.Skip("set TCLAUDE_TEST_GEMINI_JS to the absolute path of bundle/gemini.js")
	}
	require.True(t, filepath.IsAbs(cli))
	root, err := os.MkdirTemp("/tmp", "gem-pane-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("TMUX_TMPDIR", root)
	t.Setenv("HOME", root)
	workspace := filepath.Join(root, "project")
	require.NoError(t, os.Mkdir(workspace, 0700))
	require.NoError(t, os.Mkdir(filepath.Join(root, ".gemini"), 0700))
	settings := `{
  "hooks":{"AfterAgent":[{"hooks":[{"type":"command","command":"cat >> idle.jsonl; echo >> idle.jsonl; echo {}"}]}]},
  "security":{"auth":{"selectedType":"gemini-api-key"},"folderTrust":{"enabled":false}},
  "general":{"enableAutoUpdate":false},
  "privacy":{"usageStatisticsEnabled":false}
}`
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gemini", "settings.json"), []byte(settings), 0600))
	const reply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"PONG"}]},"finishReason":"STOP"}]}`
	fixture := filepath.Join(root, "responses")
	require.NoError(t, os.WriteFile(fixture, []byte(strings.Repeat(`{"method":"generateContentStream","response":[`+reply+`]}
{"method":"generateContent","response":`+reply+`}
{"method":"countTokens","response":{"totalTokens":5}}
`, 12)), 0600))
	guard, err := filepath.Abs("testdata/gemini-offline.py")
	require.NoError(t, err)
	tmux := func(args ...string) string {
		cmd := exec.Command("tmux", clcommon.TmuxArgs(args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "TMUX_TMPDIR=" + root, "LANG=C.UTF-8", "GEMINI_API_KEY=synthetic", "GEMINI_CLI_NO_RELAUNCH=true", "NO_BROWSER=true"}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	const id = "a1234567-1234-4123-8123-123456789abc"
	const target = "worker:0.0"
	launch := func(flag string) {
		tmux("new-session", "-d", "-s", "worker", "-x", "120", "-y", "35", "-c", workspace, "python3", "-I", guard, cli, "--fake-responses-non-strict", fixture, "-m", "gemini-2.5-flash", flag, id)
		t.Cleanup(func() { _ = clcommon.TmuxCommand("kill-server").Run() })
		require.Eventually(t, func() bool {
			screen := tmux("capture-pane", "-pt", target)
			return strings.Contains(screen, "Type your message")
		}, 45*time.Second, 200*time.Millisecond)
	}
	launch("--session-id")
	messages := []string{"first line\nsecond line", "--leading-dash", "after resume"}
	var transcript string
	for i, msg := range messages {
		if i == 2 {
			tmux("kill-session", "-t", "worker")
			launch("--resume")
		}
		require.NoError(t, injectBracketedTextAndSubmit(target, msg))
		require.Eventually(t, func() bool {
			b, _ := os.ReadFile(filepath.Join(workspace, "idle.jsonl"))
			return strings.Count(string(b), "AfterAgent") > i
		}, 45*time.Second, 200*time.Millisecond)
		b, err := os.ReadFile(filepath.Join(workspace, "idle.jsonl"))
		require.NoError(t, err)
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		require.Len(t, lines, i+1)
		var event struct {
			Event      string `json:"hook_event_name"`
			ID         string `json:"session_id"`
			Prompt     string
			Response   string `json:"prompt_response"`
			Transcript string `json:"transcript_path"`
		}
		require.NoError(t, json.Unmarshal([]byte(lines[i]), &event))
		require.Equal(t, "AfterAgent", event.Event)
		if i == 0 {
			transcript = event.Transcript
		}
		require.Equal(t, transcript, event.Transcript)
		require.Equal(t, id, event.ID)
		require.Equal(t, msg, event.Prompt)
		require.Equal(t, "PONG", event.Response)
		t.Logf("turn %d %q %s %s", i, msg, event.ID, event.Transcript)
	}

	// Hooks alone would also pass if a restart overwrote the old turns.
	data, err := os.ReadFile(transcript)
	require.NoError(t, err)
	var users []string
	for line := range strings.Lines(string(data)) {
		var record struct {
			Type    string
			Content json.RawMessage
		}
		require.NoError(t, json.Unmarshal([]byte(line), &record))
		if record.Type != "user" {
			continue
		}
		var parts []struct{ Text string }
		require.NoError(t, json.Unmarshal(record.Content, &parts))
		var prompt strings.Builder
		for _, part := range parts {
			prompt.WriteString(part.Text)
		}
		// 0.74.1 records its initial workspace briefing as a user row.
		if strings.HasPrefix(prompt.String(), "<session_context>\n") && strings.HasSuffix(prompt.String(), "</session_context>") {
			continue
		}
		users = append(users, prompt.String())
	}
	require.Equal(t, messages, users)
}
