// Package agyfixture probes Antigravity's session identity contract before
// exposing it as a launchable harness. It never submits a model prompt via ACP.
package agyfixture

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const pinned = "1.6.7"

type response struct {
	ID     *int   `json:"id"`
	Method string `json:"method"`
	Result struct {
		Sessions []struct {
			ID  string `json:"sessionId"`
			Cwd string `json:"cwd"`
		} `json:"sessions"`
		SessionID    string `json:"sessionId"`
		Protocol     int    `json:"protocolVersion"`
		Capabilities struct {
			Load bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type client struct {
	send *json.Encoder
	recv *json.Decoder
}

func (c client) request(id int, method string, params any) error {
	return c.send.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

// Match responses by request, never directory, timestamp or arrival order.
// Ignore notifications. A server request is not a reply, even for the same id.
func (c client) read() (response, error) {
	for {
		var r response
		if err := c.recv.Decode(&r); err != nil {
			return r, err
		}
		if r.Method != "" && r.ID == nil {
			continue
		}
		if r.Method != "" || r.ID == nil {
			return r, fmt.Errorf("unexpected ACP envelope")
		}
		return r, nil
	}
}

func (c client) pair(cwd string, signedOut bool) ([2]string, error) {
	var ids [2]string
	for i := range ids {
		if err := c.request(i+2, "session/new", map[string]any{"cwd": cwd, "mcpServers": []string{}}); err != nil {
			return ids, err
		}
	}
	seen := [2]bool{}
	for range ids {
		r, err := c.read()
		if err != nil {
			return ids, err
		}
		i := *r.ID - 2
		if i < 0 || i >= len(ids) || seen[i] {
			return ids, fmt.Errorf("unexpected or repeated reply id %d", *r.ID)
		}
		seen[i] = true
		if signedOut {
			if r.Error == nil || r.Error.Code != -32000 || r.Error.Message != "Authentication required" || r.Result.SessionID != "" {
				return ids, fmt.Errorf("expected a signed-out refusal")
			}
			continue
		}
		if r.Error != nil || r.Result.SessionID == "" {
			return ids, fmt.Errorf("no session id for request %d", *r.ID)
		}
		ids[i] = r.Result.SessionID
	}
	if !signedOut && ids[0] == ids[1] {
		return ids, fmt.Errorf("two requests shared a session")
	}
	return ids, nil
}

func TestAttribution(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		ok          bool
	}{
		{"reverse", `{"method":"session/update","params":{"sessionId":"unrelated"}}
 {"id":3,"result":{"sessionId":"b"}}
 {"id":2,"result":{"sessionId":"a"}}`, true},
		{"collision", `{"id":2,"result":{"sessionId":"a"}}{"id":3,"result":{"sessionId":"a"}}`, false},
		{"duplicate", `{"id":3,"result":{"sessionId":"b"}}{"id":3,"result":{"sessionId":"a"}}`, false},
		{"missing", `{"id":2,"result":{}}`, false},
		{"unsolicited", `{"id":2,"method":"session/request_permission"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := client{json.NewEncoder(io.Discard), json.NewDecoder(strings.NewReader(tc.reply))}
			got, err := c.pair(testutil.CanonicalTempDir(t), false)
			if !tc.ok {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, [2]string{"a", "b"}, got)
		})
	}
}

// TestCLI defaults to an empty HOME. An explicit disposable signed-in lab
// home enables the positive test, which creates two empty sessions there.
func TestCLI(t *testing.T) {
	binary := os.Getenv("TCLAUDE_TEST_AGY")
	if binary == "" {
		t.Skip("set TCLAUDE_TEST_AGY to an absolute agy path")
	}
	require.True(t, filepath.IsAbs(binary))
	cwd := testutil.CanonicalTempDir(t)
	home := os.Getenv("TCLAUDE_TEST_AGY_LAB_HOME")
	signedOut := home == ""
	if signedOut {
		home = testutil.CanonicalTempDir(t)
	}
	require.True(t, filepath.IsAbs(home))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = cwd
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "BROWSER=/bin/false", "TMPDIR=" + testutil.CanonicalTempDir(t)}
		cmd.WaitDelay = 2 * time.Second
		return cmd
	}
	version, err := command("--version").Output()
	require.NoError(t, err)
	require.Equal(t, pinned, strings.TrimSpace(string(version)))
	if signedOut {
		out, err := command("--no-server", "-p", "hello", "--output-format", "json").Output()
		require.Error(t, err)
		var result struct {
			ID     string `json:"conversation_id"`
			Status string `json:"status"`
			Turns  int    `json:"num_turns"`
		}
		require.NoError(t, json.Unmarshal(out, &result))
		require.Equal(t, "ERROR", result.Status)
		require.Empty(t, result.ID)
		require.Zero(t, result.Turns)
	}
	probeSessionPair(t, command("acp", "--disable-telemetry"), cwd, signedOut)
	t.Logf("agy %s, signed out = %t", pinned, signedOut)
}

func probeSessionPair(t *testing.T, cmd *exec.Cmd, cwd string, signedOut bool) [2]string {
	t.Helper()
	c, stop := startACP(t, cmd)
	defer stop()
	ids, err := c.pair(cwd, signedOut)
	require.NoError(t, err)
	return ids
}

func startACP(t *testing.T, cmd *exec.Cmd) (client, func()) {
	t.Helper()
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	stop := sync.OnceFunc(func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(stop)
	c := client{json.NewEncoder(in), json.NewDecoder(out)}
	require.NoError(t, c.request(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": struct{}{}}))
	init, err := c.read()
	require.NoError(t, err)
	require.Equal(t, 1, *init.ID)
	require.Equal(t, 1, init.Result.Protocol)
	require.True(t, init.Result.Capabilities.Load)
	return c, stop
}
