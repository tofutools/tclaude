package harness

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestAgyHandshake(t *testing.T) {
	const initReply = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}`
	const id = "a1234567-0000-4000-8000-0123456789ab"
	const created = `{"jsonrpc":"2.0","id":2,"result":{"sessionId":"` + id + `"}}`
	const loaded = `{"jsonrpc":"2.0","id":2,"result":{}}`
	const notification = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"other"}}`
	cwd := testutil.CanonicalTempDir(t)
	for _, tc := range []struct {
		name, resume, reply string
		ok                  bool
	}{
		{"fresh", "", initReply + notification + created, true},
		{"load", id, initReply + notification + loaded, true},
		{"missing", id, initReply + `{"jsonrpc":"2.0","id":2,"error":{"code":-32002}}`, false},
		{"empty", "", initReply + loaded, false},
		{"other", id, initReply + strings.Replace(created, "a123", "b123", 1), false},
		{"duplicate", "", initReply + initReply + created, false},
		{"protocol", "", strings.Replace(initReply, "Version\":1", "Version\":2", 1) + created, false},
		{"request", "", initReply + `{"jsonrpc":"2.0","id":2,"method":"session/request_permission"}`, false},
		{"malformed", "", initReply + strings.Replace(created, id, "--latest", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			got, err := agyHandshake(&buf, strings.NewReader(tc.reply), cwd, tc.resume)
			if !tc.ok {
				require.Error(t, err)
				require.Empty(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, id, got)
			dec := json.NewDecoder(&buf)
			var req struct {
				Method string
				Params struct{ Cwd, SessionID string }
			}
			require.NoError(t, dec.Decode(&req))
			require.Equal(t, "initialize", req.Method)
			require.NoError(t, dec.Decode(&req))
			require.Equal(t, cwd, req.Params.Cwd)
			require.Equal(t, tc.resume, req.Params.SessionID)
			if tc.resume == "" {
				require.Equal(t, "session/new", req.Method)
			} else {
				require.Equal(t, "session/load", req.Method)
			}
		})
	}
}

func TestAgyPaneCommand(t *testing.T) {
	h := MustGet(AgyName)
	require.Error(t, ValidateLaunchExtraArgs(h, []string{"--continue"}))
	s := SpawnSpec{ExecutablePath: "/opt/agy", Model: "gemini-4-neon", InitialPrompt: "--quoted $(date)"}
	require.Equal(t, "exit 1", h.Spawn.BuildCommand(s))
	s.SessionID = "a1234567-0000-4000-8000-0123456789ab"
	cmd := h.Spawn.BuildCommand(s)
	require.Contains(t, cmd, "--no-server --conversation")
	require.Contains(t, cmd, "'--prompt-interactive=--quoted $(date)'")
	require.Contains(t, cmd, "gemini-4-neon")
	s.ResumeID, s.SessionID = s.SessionID, ""
	require.Equal(t, cmd, h.Spawn.BuildCommand(s))
}
