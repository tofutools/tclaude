package agentd_test

import (
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// holdRetiringPane wedges a retiring agent's /exit and hands the moment of its
// death to the test, deterministically. The returned func ends the pane; call
// it once the scenario's drift is in place.
//
// Two things must hold for a scenario that watches what happens BETWEEN a soft
// exit and the work it unblocks: the pane must ignore its exit command, and it
// must survive the escalation ladder that exists to kill exactly such a pane.
// Wedging /exit in the simulator (TCL-760) is the first half. The second used
// to be freezing the ladder's probe loop on a channel — which worked only while
// that loop ran on a background goroutine.
//
// A stop that WAITS runs the ladder inline, inside the request, so freezing it
// parks the handler itself on a release the test cannot send until the handler
// returns. So the pane is made ladder-PROOF instead of the ladder being
// frozen: tmux kill-pane/kill-session keep reporting success while the session
// stays alive, and the process rungs report the pid still there. The ladder
// runs to exhaustion in milliseconds under the shrunk test timings
// (SetSoftExitEscalationTimingForTest above), the stop reports back that the
// pane is stuck, and the pane is still alive when the response is written —
// the same fixture state as before, now reached the way production reaches it
// rather than by stopping the clock.
//
// Pane death still has exactly one cause here: the returned func.
func holdRetiringPane(t *testing.T, f *testharness.Flow, cc *testharness.CCSim, tmuxSession string) func() {
	t.Helper()
	require.NotNil(t, cc, "no CCSim to hold")
	cc.SetSignalExitWedged(true)
	makePaneLadderProof(t, f, tmuxSession)
	return func() { cc.MarkDead() }
}

// makePaneLadderProof makes tmuxSession's pane survive every rung of the
// soft-exit escalation ladder: tmux kill-pane/kill-session report success and
// change nothing, and the process probe keeps saying the pid is alive so the
// signal rungs cannot resolve either.
//
// It is what lets a fixture own the moment of pane death even though a waiting
// stop drives the ladder synchronously.
func makePaneLadderProof(t *testing.T, f *testharness.Flow, tmuxSession string) {
	t.Helper()
	f.World.Tmux.SetKillResistantForTest(tmuxSession, true)
	cleanupAfterBackgroundDrain(t, agentd.SetSoftExitEscalationProcessForTest(
		func(int) bool { return true },
		func(int, syscall.Signal) error { return nil },
	))
}

// holdRetiringCodexPane is holdRetiringPane for a Codex pane, whose exit
// command is /quit.
func holdRetiringCodexPane(t *testing.T, f *testharness.Flow, cx *testharness.CodexSim, tmuxSession string) func() {
	t.Helper()
	require.NotNil(t, cx, "no CodexSim to hold")
	cx.OnInput("/quit", func(*testharness.CodexSim, string) bool {
		return true
	})
	makePaneLadderProof(t, f, tmuxSession)
	return func() { cx.MarkDead() }
}

// escalationWitness observes whether the soft-exit escalation watchdog has
// reached its first probe, and lets a scenario SAMPLE that at one chosen
// instant.
//
// The park hook fires at the top of waitForLifecycleTargetGone's loop, one
// statement before probeLifecyclePane, so "probed" is exactly "a second issuer
// of the pane-probe verbs now exists". A scenario whose fault is queued inside
// the SYNCHRONOUS injection depends on there being no such issuer yet —
// scheduleSoftExitEscalation is not called until injectSoftExitTarget returns
// — and that is a property of call ORDER, which is the kind of property
// TCL-1028 showed can hold by luck and stop holding silently. Sampling it
// where the fault is queued, and asserting it false, makes a future
// re-ordering fail the test instead of recreating the bug.
type escalationWitness struct {
	mu      sync.Mutex
	probed  bool
	sampled bool
}

func (w *escalationWitness) markProbed() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.probed = true
}

// sample is called from a production-goroutine hook; probedWhenSampled from
// the test goroutine. Hence the mutex — this package runs under -race.
func (w *escalationWitness) sample() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sampled = w.probed
}

func (w *escalationWitness) probedWhenSampled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sampled
}

// holdSoftExitEscalation parks the escalation watchdog on its first probe
// until the returned func runs, so nothing but the caller can end a wedged
// pane. Only the watchdog's own wait is gated; the ladder's behaviour once it
// runs is untouched.
func holdSoftExitEscalation(t *testing.T) func() {
	t.Helper()
	return holdSoftExitEscalationInto(t, nil)
}

// holdSoftExitEscalationInto is holdSoftExitEscalation, additionally recording
// each probe against w.
//
// REGISTER ANY OTHER HOOK CLEANUP BEFORE CALLING THIS. Cleanup is LIFO, so
// this helper's cleanup — which releases the parked watchdog and only then
// drains — has to run FIRST. A cleanupAfterBackgroundDrain registered after it
// would try to drain while the watchdog is still parked, and block forever.
func holdSoftExitEscalationInto(t *testing.T, w *escalationWitness) func() {
	t.Helper()
	released := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(released) }) }
	restore := agentd.SetSoftExitEscalationPollForTest(func() {
		if w != nil {
			w.markProbed()
		}
		<-released
	})
	// One cleanup, in this order, because all three steps matter on the path
	// where a require fails before the test releases: unpark the watchdog so
	// nothing is left blocked on a finished test, JOIN it, and only then
	// restore the hook — restoring while the loop is still reading it is a
	// data race that would fail the package under -race and bury the real
	// assertion failure.
	t.Cleanup(func() {
		release()
		restoreAfterBackgroundDrain(restore)
	})
	return release
}

// restoreAfterBackgroundDrain joins the background before putting a test hook
// back, and is the whole of what a NON-PARKING hook needs at cleanup.
//
// The hooks in this package are plain package-level func vars: a background
// goroutine reads one while the test's cleanup writes it, with no
// synchronization on either side. On the happy path the test has already
// called WaitForBackgroundForTest, so there is no overlap and no race. The
// exposure is the failure path — a require failing before that join aborts the
// test, cleanup restores immediately, and the goroutine may still be reading.
// Under -race that reports as a data race for the whole package and BURIES the
// real assertion failure, so a genuine test failure arrives as noise in
// unrelated output.
//
// Two steps, not the three in holdSoftExitEscalation above. That one needs a
// release first because its hook PARKS on a channel, so joining before
// releasing would block until the go test timeout. A hook that returns on its
// own has nothing to release, and adding a release with no hold behind it
// would copy the shape of a sibling fix instead of fixing the site — and would
// teach the next reader that three steps is the pattern here. It is not; the
// release is a consequence of parking.
func restoreAfterBackgroundDrain(restore func()) {
	agentd.WaitForBackgroundForTest()
	restore()
}

// cleanupAfterBackgroundDrain registers restoreAfterBackgroundDrain, and is
// what a test installing a hook should reach for. It exists so the correct
// ordering is the SHAPE a new site copies: the broken version and the correct
// one differ only by which function the restore is handed to, and a plain
// t.Cleanup(restore) looks entirely reasonable right up until a require fails.
//
// Registration order matters and is why this takes t rather than being folded
// into the setter. Cleanups run LIFO, so a hook installed AFTER newFlow gets
// its restore run BEFORE newFlow's own drain — which is exactly the window
// this closes. A hook installed BEFORE newFlow is safe from that window for
// the opposite reason.
//
// "Before newFlow is safe" is about the RESTORE only, and it is not general
// advice: for any hook newFlow or TestMain also sets, installing before them
// means being silently overwritten. That is not hypothetical — it is what
// TestRetire_DeleteWorktreeUnkillableAgentPostsKeptNotice used to do with the
// escalation process pair, and why it now installs after newFlow through this
// helper (TCL-1035).
func cleanupAfterBackgroundDrain(t *testing.T, restore func()) {
	t.Helper()
	t.Cleanup(func() { restoreAfterBackgroundDrain(restore) })
}

// setStewardsDisabled sets the steward opt-out (steward.disabled), keeping the
// rest of the test's config.
func setStewardsDisabled(t *testing.T, off bool) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Steward == nil {
		cfg.Steward = &config.StewardConfig{}
	}
	cfg.Steward.Disabled = off
	require.NoError(t, config.Save(cfg))
}
