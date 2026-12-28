package testharness_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// JOH-191: the TmuxSim answers has-session with an exit-0 / exit-1
// process, and that truthiness must be hermetic — independent of $PATH.
// A bare exec.Command("true") PATH-resolves at Run() time, so under
// `env -i` (empty PATH) LookPath fails, every live session reads dead,
// and the whole sim suite collapses. These tests pin that the sim execs
// ABSOLUTE-path true/false and that its has-session verdict survives an
// emptied environment.

// On any normal Unix box the coreutils resolve to absolute paths; the
// bare-name fallback only fires on a system without /usr/bin|/bin
// true/false, which is exactly where PATH-resolution would already be
// the lesser evil. Guard the property we actually rely on in CI.
func TestTmuxSim_CoreutilsResolveAbsolute(t *testing.T) {
	require.True(t, filepath.IsAbs(testharness.TrueBin),
		"true must resolve to an absolute path (got %q) so has-session needs no PATH lookup", testharness.TrueBin)
	require.True(t, filepath.IsAbs(testharness.FalseBin),
		"false must resolve to an absolute path (got %q) so has-session needs no PATH lookup", testharness.FalseBin)
}

// The has-session cmd must carry an absolute Path and no LookPath error,
// so Run() execs directly without consulting $PATH — the regression
// guard for "TmuxSim no longer execs a PATH-resolved true/false".
func TestTmuxSim_HasSessionCmdIsPathIndependent(t *testing.T) {
	tm := testharness.NewTmuxSim()
	tm.MarkAlive("live")

	alive := tm.Command("has-session", "-t", "live")
	require.NoError(t, alive.Err, "has-session cmd must not carry a LookPath error")
	require.True(t, filepath.IsAbs(alive.Path),
		"alive has-session must exec an absolute path, got %q", alive.Path)

	dead := tm.Command("has-session", "-t", "missing")
	require.NoError(t, dead.Err, "has-session cmd must not carry a LookPath error")
	require.True(t, filepath.IsAbs(dead.Path),
		"dead has-session must exec an absolute path, got %q", dead.Path)
}

// End-to-end hermeticity: run the has-session cmd with an emptied
// environment (no PATH at all) and assert the alive/dead verdict still
// matches IsAlive. With a bare-name true/false this Run() would fail
// LookPath and read every session as dead — the bug JOH-191 fixes.
func TestTmuxSim_HasSessionSurvivesEmptyEnv(t *testing.T) {
	if !filepath.IsAbs(testharness.TrueBin) || !filepath.IsAbs(testharness.FalseBin) {
		t.Skip("coreutils not at absolute paths on this host; PATH-independence not assertable")
	}
	tm := testharness.NewTmuxSim()
	tm.MarkAlive("live")

	alive := tm.Command("has-session", "-t", "live")
	alive.Env = []string{} // env -i: no PATH
	assert.NoError(t, alive.Run(),
		"a live session's has-session must exit 0 even with an empty environment")

	dead := tm.Command("has-session", "-t", "missing")
	dead.Env = []string{} // env -i: no PATH
	assert.Error(t, dead.Run(),
		"a dead session's has-session must exit non-zero even with an empty environment")
}

func TestTmuxSim_ParsesClientOptionsBeforeCommand(t *testing.T) {
	tm := testharness.NewTmuxSim()

	// -N is the currently-used external-runtime client option. Keep a
	// documented value-taking option and an unknown valueless option in front
	// of it too: the simulator should dispatch the real command positionally.
	cmd := tm.Command("-L", "future-socket", "-x", "-N", "new-session", "-d", "-s", "bridge", "sh", "-c", "sleep 1")
	require.NoError(t, cmd.Run())
	assert.True(t, tm.IsAlive("bridge"))
	assert.Equal(t, 1, tm.CommandCount("new-session"))
}

func TestTmuxSim_RejectsAmbiguousUnknownClientOption(t *testing.T) {
	tm := testharness.NewTmuxSim()

	// An unknown option followed by a value may be a future value-taking
	// client option. Failing closed is safer than treating that value as the
	// command and accidentally interpreting a later payload as new-session.
	cmd := tm.Command("-future", "option-value", "new-session", "-d", "-s", "payload")
	err := cmd.Run()
	assert.EqualError(t, err, "tmux simulator: cannot determine whether unknown client option \"-future\" takes a value; add it to tmuxClientOptions or tmuxClientOptionsWithValue")
	assert.False(t, tm.IsAlive("payload"))
	assert.Equal(t, 0, tm.CommandCount("new-session"))
}

func TestTmuxSim_DoesNotParsePayloadAsCommand(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "run-shell", args: []string{"run-shell", "new-session", "-d", "-s", "payload"}},
		{name: "send-keys", args: []string{"send-keys", "-t", "payload", "new-session"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tm := testharness.NewTmuxSim()
			cmd := tm.Command(tc.args...)
			require.NoError(t, cmd.Run())
			assert.False(t, tm.IsAlive("payload"))
			assert.Equal(t, 0, tm.CommandCount("new-session"))
		})
	}
}
