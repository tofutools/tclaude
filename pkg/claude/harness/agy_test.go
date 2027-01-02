package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestAgyCancellationWithInheritedStdout(t *testing.T) {
	dir := testutil.CanonicalTempDir(t)
	bin := filepath.Join(dir, "agy")
	// The child inherits stdout. Killing just the CLI would leave Decode
	// waiting on the child after cancellation.
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nread -r request\n/bin/sleep 30 &\necho ready > started\nwait\n"), 0700))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := (agySpawner{}).PrepareSession(ctx, bin, dir, "", nil, nil)
		done <- err
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "started")); return err == nil }, 5*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("ACP child still holds the launch open")
	}
}

func TestAgyLayerOnly(t *testing.T) {
	h := MustGet(AgyName)
	require.Error(t, ValidateHarnessBuiltinOSSandbox(h))
	mode, err := TclaudeLayerHarnessBuiltinMode(h)
	require.NoError(t, err)
	require.Equal(t, "off", mode)
}

func TestAgySetupNeverFallsBackOutsideLayer(t *testing.T) {
	dir := testutil.CanonicalTempDir(t)
	binary := filepath.Join(dir, "agy")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\ntouch outside\n"), 0700))
	for _, resume := range []string{"", "a1234567-0000-4000-8000-0123456789ab"} {
		called := false
		_, err := (agySpawner{}).PrepareSession(t.Context(), binary, dir, resume, nil, func(argv []string) ([]string, error) {
			called = true
			require.Equal(t, []string{binary, "acp", "--disable-telemetry"}, argv)
			return nil, os.ErrPermission
		})
		require.ErrorIs(t, err, os.ErrPermission)
		require.True(t, called)
		require.NoFileExists(t, filepath.Join(dir, "outside"))
	}
}
