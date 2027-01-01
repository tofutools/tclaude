package pifixture

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Exercise the wire format with a real pi client. A tool call must reach
// the second request as a result, and neither request may use a personal key.
func TestPiResponsesGateway(t *testing.T) {
	w := NewWorld(t)
	require.NoError(t, os.WriteFile(filepath.Join(w.Project, "proof.txt"), []byte("only-in-the-file"), 0600))
	var calls atomic.Int32
	var refuse atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		var body struct {
			Model  string
			Stream bool
		}
		if err != nil || json.Unmarshal(data, &body) != nil || r.URL.Path != "/v1/responses" || !body.Stream || body.Model != "exact-model" || r.Header.Get("Authorization") != "Bearer gateway-key" {
			t.Errorf("wrong gateway request: %s %s stream=%v", r.URL.Path, body.Model, body.Stream)
			http.Error(out, "wrong request", 400)
			return
		}
		if strings.Contains(string(data), `"max_output_tokens":`) {
			t.Error("gateway should set the output limit")
		}
		if refuse.Load() {
			calls.Add(1)
			http.Error(out, "gateway-denied", http.StatusForbidden)
			return
		}
		out.Header().Set("Content-Type", "text/event-stream")
		emit := func(kind string, field string, obj any) {
			fmt.Fprintf(out, "event: %s\ndata: %s\n\n", kind, mustJSON(map[string]any{"type": kind, field: obj}))
			out.(http.Flusher).Flush()
		}
		call := calls.Add(1)
		id := fmt.Sprintf("resp_%d", call)
		emit("response.created", "response", map[string]any{"id": id})
		var item map[string]any
		switch call {
		case 1:
			item = map[string]any{"type": "function_call", "id": "fc_test", "call_id": "call_test", "name": "read", "arguments": ""}
			emit("response.output_item.added", "item", item)
			args := `{"path":"proof.txt"}`
			emit("response.function_call_arguments.delta", "delta", args)
			item["arguments"] = args
		case 2:
			if !strings.Contains(string(data), "only-in-the-file") || !strings.Contains(string(data), "function_call_output") {
				t.Error("missing tool result")
			}
			item = map[string]any{"type": "message", "id": "msg_test", "role": "assistant", "content": []any{}}
			emit("response.output_item.added", "item", item)
			emit("response.content_part.added", "part", map[string]any{"type": "output_text", "text": "", "annotations": []any{}})
			emit("response.output_text.delta", "delta", "GATE")
			emit("response.output_text.delta", "delta", "WAY_OK")
			item["content"] = []any{map[string]any{"type": "output_text", "text": "GATEWAY_OK", "annotations": []any{}}}
		default:
			t.Error("unexpected retry")
			return
		}
		emit("response.output_item.done", "item", item)
		emit("response.completed", "response", map[string]any{"id": id, "model": "exact-model", "status": "completed", "output": []any{item}, "usage": map[string]int{"input_tokens": 11, "output_tokens": 4, "total_tokens": 15}})
	}))
	defer server.Close()
	t.Setenv(harness.PiAgentDirEnvVar, w.AgentDir)
	t.Setenv(harness.PiSessionDirEnvVar, "")
	t.Chdir(w.Project)
	const prior = `{"tclaude-gateway":{"type":"api_key","key":"wrong-key"}}`
	auth := filepath.Join(w.AgentDir, "auth.json")
	require.NoError(t, os.WriteFile(auth, []byte(prior), 0600))
	env, cleanup, err := harness.PreparePiGateway(server.URL+"/v1", "exact-model", "gateway-key")
	require.NoError(t, err)
	defer cleanup()
	w.ExtraEnv = append(env, "OPENAI_API_KEY=wrong-key")
	out, err := w.Run(w.Project, "--no-extensions", "--provider", harness.PiGatewayProvider, "--model", "exact-model", "--tools", "read", "--mode", "json", "-p", "read the proof")
	require.NoError(t, err, out)
	require.Equal(t, int32(2), calls.Load(), out)
	require.Contains(t, out, "GATEWAY_OK")
	require.Contains(t, out, `"input":11`)
	require.Contains(t, out, `"output":4`)
	require.NotContains(t, out, "gateway-key")
	stored, err := os.ReadFile(auth)
	require.NoError(t, err)
	require.Equal(t, prior, string(stored))
	sessions, err := filepath.Glob(filepath.Join(w.AgentDir, "sessions", "*", "*.jsonl"))
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	transcript, err := os.ReadFile(sessions[0])
	require.NoError(t, err)
	require.NotContains(t, string(transcript), "gateway-key")
	require.Contains(t, string(transcript), "GATEWAY_OK")
	refuse.Store(true)
	denied, _ := w.Run(w.Project, "--no-extensions", "--provider", harness.PiGatewayProvider, "--model", "exact-model", "--session", sessions[0], "--mode", "json", "-p", "continue")
	require.Contains(t, denied, "gateway-denied")
	require.Equal(t, int32(3), calls.Load())
	require.Zero(t, w.Mock.Calls())
	require.NotContains(t, denied, "gateway-key")
}
