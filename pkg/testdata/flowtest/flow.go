package flowtest

import (
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// NewFlow stands up a Flow with the default mocks installed. Every
// flow scenario in this package starts with `f := flowtest.NewFlow(t)`.
//
// Mock installation is direct package-var assignment or an existing test
// cleanup seam — pure Go, no toolchain dependency, runs under bare `go test`.
// clcommon.Default and agentd.Spawn stop at the subprocess boundaries;
// SandboxLayerSim stops at the paired host-capability probe seam. The daemon's
// code paths run unchanged but observe deterministic simulator state.
//
// Callers that want to override a mock further (e.g. count resume
// invocations) can shadow by another assignment right after this
// returns; the t.Cleanup we install here will still restore the
// original LiveSpawner / LiveTmux at end of test.
func NewFlow(t *testing.T) *testharness.Flow {
	t.Helper()
	if TmuxBase == "" {
		t.Fatal("this package's TestMain does not call flowtest.Main: its tests could reach the operator's HOME and tmux server")
	}
	// Real hub traffic still runs through production workers. Poll promptly in
	// fixtures instead of paying seconds per observed transition; lease/TTL and
	// acknowledgement deadlines retain their production values. Federation
	// fixtures stop their runtimes before this earlier cleanup restores cadence.
	t.Cleanup(agentd.SetFederationPollIntervalForTest(50 * time.Millisecond))
	// An OpenCode spawn answers inline when its background launch finishes
	// within a short grace, and goes Pending (no conv-id yet) otherwise. A
	// flow test's launch is simulated, so which way it goes is only scheduler
	// luck: on a loaded CI runner it missed the 750 ms grace and SpawnHarness
	// got no conv-id. Pin the inline path by default; a test of the Pending
	// path shrinks the grace itself (with a blocked runtime seam).
	t.Cleanup(agentd.SetOpenCodeAsyncSpawnResponseGraceForTest(time.Minute))
	agentd.ResetDeliveryDebounceForTest()

	// The pending approval registry is a package global; reset it so a prior
	// test's pending approvals don't leak into this one's access-requests
	// snapshot. Handled history lives in the per-test DB.
	agentd.ResetApprovalsForTest()

	// Same for the name-derived spawn-label reservations: a process-wide set
	// that outlives the per-scenario DB, so without this a second scenario
	// spawning the same agent name would see it already claimed.
	agentd.ResetSpawnLabelsForTest()

	// The shared LiveTmuxSessions cache (TCL-370) is a daemon-wide global.
	// Set its TTL to 0 for the scenario so every handler re-probes and sees
	// live sim state — a test that flips tmux liveness mid-scenario must not
	// read a stale cached snapshot. The coalescing test opts back into a
	// positive TTL. Cleanup restores the production TTL for the next binary.
	t.Cleanup(agentd.SetTmuxCacheTTLForTest(0))

	// Shrink the production waits to test-scale durations. Production
	// uses 60s alive-timeout + 1s ready-delay to absorb CC startup
	// jitter; under simulator-backed tests the new conv is alive
	// instantly, so the long timing only ever makes test cleanup wait.
	// Worst case (scenario never brings conv online) the post-init
	// goroutine now bails in 200ms instead of 60s.
	t.Cleanup(agentd.SetWaitTimingsForTest(300*time.Millisecond, 20*time.Millisecond))
	// Ordinary flow scenarios that inspect a spawn expect the simulator's
	// conversation id in the response. Production returns a Codex spawn as
	// pending after 750ms to keep the UI responsive, but that wall-clock budget
	// is not a stable synchronization boundary when the whole agentd package is
	// competing for a CI runner. Disable only that extra Codex response cap by
	// default; the shared six-second async grace remains in force, and the
	// pending-spawn scenarios install their own short cap explicitly.
	t.Cleanup(agentd.SetCodexAsyncSpawnResponseGraceForTest(0))
	// Mirror the shrink on the session-side /clear inject knobs — same
	// "wait for CC's TUI to settle" tax the simulator has no jitter
	// for. Without this, every /clear flow scenario sits on the 1s
	// production ready-delay.
	t.Cleanup(session.SetClearInjectTimingsForTest(300*time.Millisecond, 20*time.Millisecond))
	// And the agentd-side injectTextAndSubmit settle gap (500ms × 2 per
	// call). The simulator processes keystrokes synchronously, so this is
	// pure dead wait — every soft /exit, /rename, welcome and nudge paid
	// ~1s of it. 1ms keeps the two send-keys ordered without the sleep.
	t.Cleanup(agentd.SetInjectSettleDelayForTest(time.Millisecond))
	// Likewise the remote-control disable-confirm pause (700ms in prod).
	t.Cleanup(agentd.SetRemoteControlConfirmDelayForTest(time.Millisecond))
	t.Cleanup(agentd.SetOpenCodeRuntimeForTest(func(sessionID, _, _, _ string) (agentd.OpenCodeRuntimeFixture, error) {
		return agentd.OpenCodeRuntimeFixture{
			SessionID: sessionID,
			ConvID:    "ses_" + sessionID,
			ServerURL: "http://127.0.0.1:43210",
			Password:  "test-password",
			PID:       1234,
		}, nil
	}))
	// And the background soft-exit retry's per-attempt wait (a few seconds
	// in prod). The simulator honours /exit synchronously, so this is pure
	// dead wait that every stop/retire/reincarnate flow — and the
	// WaitForBackgroundForTest drain — would otherwise pay.
	t.Cleanup(agentd.SetSoftExitRetryDelayForTest(time.Millisecond))
	// Delivered-but-not-yet-observed exits retain their lifecycle intent for a
	// production-scale reaper window. Keep that policy testable without making
	// background drains wait for the production duration.
	t.Cleanup(agentd.SetUnknownIntentCleanupDelayForTest(5 * time.Millisecond))
	// And the escalation ladder's waits (10s deadline / 2s per signal step in
	// prod). A simulator pane honours its soft exit immediately, so the
	// watchdog's first probe already finds it gone; the shrink is what keeps
	// the scenarios that DO wedge a pane from paying production seconds.
	t.Cleanup(agentd.SetSoftExitEscalationTimingForTest(
		20*time.Millisecond, 10*time.Millisecond, time.Millisecond))
	// The escalation ladder's two OS-process rungs are neutralized BINARY-WIDE
	// in TestMain, not here, because a default in this file would protect only
	// the tests that call newFlow — and the internal `package agentd` tests
	// reach the same ladder without it. See the comment there (TCL-1035).
	// Neutralize the post-focus auto-tiling pass by default: a bulk focus
	// now runs a tiling gate, and no flow test should read the developer's
	// real config.json or move a real OS window as a side effect of one.
	// Off + no-op dispatch + no-op settle wait keeps every focus scenario
	// hermetic; a test that exercises tiling re-swaps these (its later
	// Cleanup restores to this neutral pair, then ours restores production).
	t.Cleanup(agentd.SetTileConfigForFocusForTest(func() (bool, session.TileOptions) {
		return false, session.TileOptions{}
	}))
	t.Cleanup(agentd.SetTileAgentWindowsForTest(func([]session.TileSpec, session.TileOptions) {}))
	t.Cleanup(agentd.SetTileSettleWaitForTest())

	w := testharness.New(t)
	m := w.DefaultMocks(t)

	// Swap the package-wide tmux + spawner with the simulator-backed
	// fakes. t.Cleanup restores the production singletons so the next
	// test starts clean.
	prevTmux := clcommon.Default
	clcommon.Default = m.Tmux
	t.Cleanup(func() { clcommon.Default = prevTmux })

	prevSpawn := agentd.Spawn
	agentd.Spawn = m.Spawner
	t.Cleanup(func() { agentd.Spawn = prevSpawn })

	// Host capability is independent for interactive panes (which need the
	// terminal relay) and relay-free servers. The default sim makes both
	// available without probing this test runner's bwrap/Seatbelt; scenarios
	// can name one unavailable boundary and assert production's exact refusal.
	t.Cleanup(agentd.SetTclaudeLayerHostAvailabilitiesForTest(
		m.SandboxLayer.InteractiveAvailability,
		m.SandboxLayer.ServerAvailability,
	))

	// Drain any post-init goroutines (spawn rename+welcome, clone
	// rename) before the package-var restores and TempDir teardown
	// run. Registered last → runs first (LIFO), so the goroutines
	// still see the simulator-backed mocks and finish writing into
	// $HOME/.tclaude before RemoveAll, and complete before the next
	// test's db.ResetForTest races them inside db.Open's sync.Once.
	t.Cleanup(agentd.WaitForBackgroundForTest)

	return testharness.NewFlow(t, w,
		agentd.BuildHandlerForTest(),
		agentd.AsHumanPeer,
		agentd.AsAgentPeer,
	)
}
