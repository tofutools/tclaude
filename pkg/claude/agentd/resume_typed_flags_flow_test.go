package agentd_test

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// ackLaunchGate plays the pane shell of a direct launch, which the simulated
// tmux does not run: it acknowledges the exit-audit gate once the launcher
// opens it (session's launchExitGuard). The returned func stops it.
func ackLaunchGate(t *testing.T) func() {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	gates := filepath.Join(home, ".tclaude", "data", "exit-launch", "barrier-*")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			paths, _ := filepath.Glob(gates)
			for _, path := range paths {
				if strings.HasSuffix(path, ".ack") {
					continue
				}
				if state, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(state)) == "go" {
					// Beside it, not by moving it: this may still be the
					// launcher's temporary file on its way to the gate.
					_ = os.WriteFile(path+".ack", nil, 0o600)
				}
			}
		}
	}()
	return func() { close(stop); <-done }
}

// standInTmux puts a tmux on PATH for the check that one is installed. It is
// never run: every tmux call goes to the simulator.
func standInTmux(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// resumeFromTerminal stops conv's pane and runs `tclaude session new -d -r
// conv` with flags as a person types them, up to the simulated tmux.
func resumeFromTerminal(t *testing.T, f *testharness.Flow, conv string, flags ...string) {
	t.Helper()
	standInTmux(t)
	for _, name := range f.World.Tmux.Sessions() {
		f.MarkOffline(name)
	}
	// The test itself may run under an agent; a person's terminal does not.
	previous := session.ClaudeAncestorCheck
	session.ClaudeAncestorCheck = func() bool { return false }
	t.Cleanup(func() { session.ClaudeAncestorCheck = previous })

	stored, err := db.ConversationResumeProfileForConv(conv)
	require.NoError(t, err)
	require.NotNil(t, stored)
	// The conversation has had its first message, so the CLI finds it.
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{
		ConvID: conv, ProjectDir: convops.GetClaudeProjectPath(stored.Cwd), ProjectPath: stored.Cwd,
		Created: "2026-01-01T00:00:00Z",
	}))
	var runErr error
	cmd := boa.CmdT[session.NewParams]{
		Use:         "new",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(params *session.NewParams, cmd *cobra.Command, _ []string) {
			runErr = session.RunNewFromCommand(params, cmd)
		},
	}.ToCobra()
	cmd.SetArgs(append([]string{"--dir", stored.Cwd, "--detached", "--global", "--resume", conv}, flags...))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	stopPane := ackLaunchGate(t)
	err = cmd.Execute()
	stopPane()
	require.NoError(t, err)
	require.NoError(t, runErr)
}

// A flag typed at a resume is the agent's explicit value from then on, as one
// given at its spawn is: a group's remote-control policy does not change it.
func TestResumeTypedFlag_StaysOverTheGroupPolicy(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	conv, agentID := spawnPinned(t, f, "rc-typed", "")
	off := false
	setGroupRemoteControl(t, &off)

	resumeFromTerminal(t, f, conv, "--remote-control")
	got, r := resumedRemoteControl(t, f, conv)
	assert.True(t, got, "the value typed at the last resume stays")
	assert.Empty(t, r.Changes)

	layers, err := db.AgentLaunchLayersFor(agentID)
	require.NoError(t, err)
	assert.Contains(t, layers.Explicit["remote_control"].Provenance, "explicit (resume, ")

	// Typing nothing says nothing: what was typed before stays.
	resumeFromTerminal(t, f, conv)
	got, _ = resumedRemoteControl(t, f, conv)
	assert.True(t, got)

	// And the newest typed value counts.
	on := true
	setGroupRemoteControl(t, &on)
	resumeFromTerminal(t, f, conv, "--remote-control=false")
	got, _ = resumedRemoteControl(t, f, conv)
	assert.False(t, got)
}

// Re-applying an edited spawn profile keeps a value typed at a resume, and
// changes the fields nobody typed.
func TestResumeTypedFlag_StaysOverAReappliedProfile(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("crew")
	created := createProfile(t, f, map[string]any{
		"name": "worker", "harness": "claude", "ask_user_question_timeout": "5m", "auto_compact_window": "300000",
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	spawn := spawnStopped(t, f, "crew", map[string]any{"name": "typed", "cwd": t.TempDir(), "profile": "worker"})

	resumeFromTerminal(t, f, spawn.ConvID, "--ask-user-question-timeout", "never")
	for _, name := range f.World.Tmux.Sessions() {
		f.MarkOffline(name)
	}
	rec := humanReq(t, f, http.MethodPatch, "/v1/spawn-profiles/worker", map[string]any{
		"name": "worker", "harness": "claude", "ask_user_question_timeout": "10m", "auto_compact_window": "400000",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	code, res, raw := postReapply(t, f, "worker", spawn.AgentID)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "applied", res.Outcome, raw)

	f.AssertResumeSpawned(f.AsHuman().Resume(spawn.ConvID))
	timeout, ok := f.World.SpawnAskTimeout(spawn.ConvID)
	require.True(t, ok)
	assert.Equal(t, "never", timeout, "typed at a resume")
	stored, err := db.AgentRelaunchProfileForConv(spawn.ConvID)
	require.NoError(t, err)
	require.NotNil(t, stored.AutoCompactWindow)
	assert.Equal(t, "400000", *stored.AutoCompactWindow, "typed by nobody, so the profile decides")
}
