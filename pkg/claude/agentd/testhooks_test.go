package agentd

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	clconfig "github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/federation/client"
	"github.com/tofutools/tclaude/pkg/hostmetrics"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/process/executor"
	"github.com/tofutools/tclaude/pkg/claude/remoteaccess"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// cleanupAgentdTestDB encodes the package-level teardown rule for tests whose
// TempDir owns the singleton database: quiesce background writers, then close
// the database, then let TempDir remove the directory. Cleanup is LIFO, so the
// reset is registered first. This is the shared form of the established
// reaper-test contract at reaper_test.go:90-96; any package that adds its own
// background database writer must quiesce that writer before resetting too.
func cleanupAgentdTestDB(t testing.TB) {
	t.Helper()
	t.Cleanup(db.ResetForTest)
	t.Cleanup(WaitForBackgroundForTest)
}

// awaitForTest waits for an event. The limit only ends a test in which it never comes; nothing is
// measured by it.
func awaitForTest(t testing.TB, event <-chan struct{}, why string) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(30 * time.Second):
		t.Fatal(why)
	}
}

// BuildHandlerForTest exposes the production /v1 mux to flow tests in
// `package agentd_test`. The mux is identical to what serve() installs
// — minus the socket plumbing. The _test.go suffix keeps it out of
// production builds; only test binaries see it.
func BuildHandlerForTest() http.Handler {
	return buildMux()
}

// OpenCodeRuntimeFixture is the subprocess-free result flow tests return from
// the managed OpenCode server boundary.
type OpenCodeRuntimeFixture struct {
	SessionID string
	ConvID    string
	ServerURL string
	Password  string
	PID       int
}

// SetOpenCodeRuntimeForTest swaps the managed-server subprocess and prompt
// boundaries so flow tests can exercise OpenCode's production spawn path
// without requiring a locally installed OpenCode binary.
func SetOpenCodeRuntimeForTest(start func(sessionID, cwd, title, resumeID string) (OpenCodeRuntimeFixture, error)) func() {
	previousStart := startOpenCodeRuntimeForSpawn
	previousSend := sendOpenCodePromptForSpawn
	startOpenCodeRuntimeForSpawn = func(
		sessionID, cwd, title, resumeID, _ string,
		_ string,
		_ *session.TclaudeLayerLaunchSpec,
		_ string,
	) (*openCodeLaunch, error) {
		fixture, err := start(sessionID, cwd, title, resumeID)
		if err != nil {
			return nil, err
		}
		return &openCodeLaunch{
			SessionID: fixture.SessionID,
			ConvID:    fixture.ConvID,
			ServerURL: fixture.ServerURL,
			Password:  fixture.Password,
			PID:       fixture.PID,
		}, nil
	}
	sendOpenCodePromptForSpawn = func(*openCodeLaunch, string, string, string, string) error { return nil }
	return func() {
		startOpenCodeRuntimeForSpawn = previousStart
		sendOpenCodePromptForSpawn = previousSend
	}
}

// OpenCodePromptRecorder collects the prompts the daemon sends through a
// managed OpenCode server's prompt API, keyed by the conversation they target.
type OpenCodePromptRecorder struct {
	mu      sync.Mutex
	prompts map[string][]string
}

// RecordOpenCodePromptsForTest records every prompt sent to a managed OpenCode
// server after a launch. Call it after SetOpenCodeRuntimeForTest (newFlow does).
func RecordOpenCodePromptsForTest(t *testing.T) *OpenCodePromptRecorder {
	t.Helper()
	rec := &OpenCodePromptRecorder{prompts: map[string][]string{}}
	previous := sendOpenCodePromptForSpawn
	sendOpenCodePromptForSpawn = func(launch *openCodeLaunch, _, prompt, _, _ string) error {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.prompts[launch.ConvID] = append(rec.prompts[launch.ConvID], prompt)
		return nil
	}
	t.Cleanup(func() { sendOpenCodePromptForSpawn = previous })
	return rec
}

// WaitFor returns the first prompt sent to convID, failing after timeout.
func (r *OpenCodePromptRecorder) WaitFor(t *testing.T, convID string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		got := r.prompts[convID]
		r.mu.Unlock()
		if len(got) > 0 {
			return got[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("no OpenCode prompt was sent to %s within %s", convID, timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// SetOpenCodePromptErrorForTest fails the first prompt, which a spawn sends after
// its pane forked. Call it after SetOpenCodeRuntimeForTest.
func SetOpenCodePromptErrorForTest(err error) func() {
	previous := sendOpenCodePromptForSpawn
	sendOpenCodePromptForSpawn = func(*openCodeLaunch, string, string, string, string) error { return err }
	return func() { sendOpenCodePromptForSpawn = previous }
}

// ResetProcessRunRuntimeForTest replaces the daemon-lifetime run manager with
// a fresh instance. Tests use it to model a daemon restart without replacing
// the production HTTP mux or SQLite store.
func ResetProcessRunRuntimeForTest() func() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	_ = processRuns.shutdown(ctx)
	cancel()
	processRuns = newProcessRunManager()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = processRuns.shutdown(ctx)
		cancel()
		processRuns = newProcessRunManager()
		// A run's end may have retired a spawned performer: its pane's soft
		// exit finishes before the test's fakes are restored.
		executor.WaitTerminalHooks()
		processSpawnedTeardowns.Wait()
	}
}

// ShutdownProcessRunRuntimeForTest runs the production manager shutdown and
// reports the old manager's retained claims before installing a fresh host.
// Unlike ResetProcessRunRuntimeForTest, callers can assert that shutdown
// actually drained rather than merely observing the replacement manager.
func ShutdownProcessRunRuntimeForTest() (remaining int, restore func(), err error) {
	old := processRuns
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	err = old.shutdown(ctx)
	cancel()
	old.mu.Lock()
	remaining = len(old.claims)
	old.mu.Unlock()
	processRuns = newProcessRunManager()
	return remaining, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = processRuns.shutdown(ctx)
		cancel()
		processRuns = newProcessRunManager()
	}, err
}

// SetProcessProgramPerformForTest swaps the daemon/worker call boundary — the
// one place an external program is executed — so flow tests can place
// deterministic channels around real program execution. It is the worker side:
// the replacement runs on a worker goroutine and, like production, must not
// touch run or checkpoint state.
func SetProcessProgramPerformForTest(fn func(context.Context, *executor.Dispatch) (executor.Result, error)) func() {
	previous := processProgramPerform
	processProgramPerform = fn
	return func() { processProgramPerform = previous }
}

// ProcessRunConcurrencyForTest exposes the fixed per-run program concurrency so
// a flow test asserts against the production constant rather than a copy.
func ProcessRunConcurrencyForTest() int { return processRunConcurrency }

// ProcessRunAccountedNodesForTest reports which of a run's commands the live
// claim has taken responsibility for.
func ProcessRunAccountedNodesForTest(runID string) []string {
	accounted, _ := processRuns.accountedCommands(runID)
	nodes := make([]string, 0, len(accounted))
	for nodeID := range accounted {
		nodes = append(nodes, nodeID)
	}
	slices.Sort(nodes)
	return nodes
}

// RunProcessRunSweepForTest executes the same bounded startup/fallback page
// used in production.
func RunProcessRunSweepForTest() { sweepProcessRuns() }

func ProcessRunClaimCountForTest() int {
	processRuns.mu.Lock()
	defer processRuns.mu.Unlock()
	return len(processRuns.claims)
}

// ProcessRunSweepCursorForTest exposes the bounded fallback scan position.
// Flow tests use it to prove pages containing only reconciliation-blocked
// rows still advance without reconstructing those runs.
func ProcessRunSweepCursorForTest() string {
	processRuns.mu.Lock()
	defer processRuns.mu.Unlock()
	return processRuns.sweepCursor
}

// WaitForProcessRunRuntimeForTest drains active run claims. Flow tests arrange
// deterministic executor hooks, so no production timeout is involved.
func WaitForProcessRunRuntimeForTest() { processRuns.wg.Wait() }

// ServeRemoteListenerForTest serves the REAL remote listener (its TLS with
// HTTP/2, its serve path, its handler) for m on a loopback port, and returns
// its address. The dashboard sandbox uses it (TCLAUDE_SANDBOX_REMOTE).
// optionalClientCert only asks for the client certificate instead of
// requiring it, for a browser measurement that cannot present one.
func ServeRemoteListenerForTest(t testing.TB, m *remoteaccess.Material, optionalClientCert bool) string {
	t.Helper()
	cfg := remoteListenerTLSConfig(m)
	if optionalClientCert {
		cfg.ClientAuth = tls.VerifyClientCertIfGiven
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatalf("remote listener: %v", err)
	}
	srv := serveRemoteListener(ln, buildRemoteDashboardHandler(m))
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// BuildRemoteDashboardHandlerForTest exposes the REAL remote-listener handler
// (the production remoteAuthMiddleware wrapping the full dashboard route set)
// to flow tests in `package agentd_test`, so they can prove the regular
// dashboard renders over the remote (mTLS + passphrase) path with live data —
// not a stub. The TLS/mTLS layer is the listener's job (proven separately); a
// direct handler call exercises the cookie gate + the shared dashboard routes.
func BuildRemoteDashboardHandlerForTest(m *remoteaccess.Material) http.Handler {
	initDashboardToken()
	return buildRemoteDashboardHandler(m)
}

// RunAuditLogCleanupForTest runs one audit-log retention sweep
// synchronously (the same work startAuditLogCleanup does on its timer),
// so a flow test can drive the prune without starting the goroutine or
// waiting its interval. It reads the retention from the test HOME's
// config.json, defaulting to DefaultAuditRetentionDays.
func RunAuditLogCleanupForTest(now time.Time) { runAuditLogCleanup(now) }

// RunRetiredAgentCleanupForTest runs one long-horizon retired-agent
// cleanup sweep synchronously (the same work startRetiredAgentCleanup
// does on its timer), so a flow test can drive the delete without
// starting the goroutine or waiting its 30-minute interval. It reads the
// opt-in toggle + retention window from the test HOME's config.json.
// Passing an explicit `now` lets a test backdate the cutoff so a
// just-retired agent is treated as long-retired without sleeping.
func RunRetiredAgentCleanupForTest(now time.Time) { runRetiredAgentCleanup(now) }

// RunUnreadReminderTickForTest runs one unread-message reminder sweep
// synchronously (the same work startUnreadReminderSweep does on its timer)
// against a fresh, isolated cadence clock, so a flow test can drive the
// re-nudge without starting the goroutine or waiting its interval. Passing an
// explicit `now` lets a test fast-forward past unreadReminderInterval without
// sleeping; the same `st` threaded across calls models successive ticks.
func RunUnreadReminderTickForTest(now time.Time, st *unreadReminderState) {
	runUnreadReminderTickWith(now, st)
}

// NewUnreadReminderStateForTest mints a fresh cadence clock for a test so
// state never leaks between scenarios in the shared package test binary.
func NewUnreadReminderStateForTest() *unreadReminderState { return newUnreadReminderState() }

// SeedUnreadReminderEpochForTest sets the cadence-clock epoch (the floor a
// never-yet-reminded conv's first reminder is clamped to), so a test can model
// a daemon that started AFTER a message was delivered and prove the restart
// floor defers that message's first reminder to epoch+interval.
func SeedUnreadReminderEpochForTest(st *unreadReminderState, t time.Time) { st.setEpoch(t) }

// SetUnreadReminderIntervalForTest overrides the per-message reminder cadence
// for the duration of a test. Returns a restore closure for t.Cleanup.
func SetUnreadReminderIntervalForTest(d time.Duration) func() {
	prev := unreadReminderInterval
	unreadReminderInterval = d
	return func() { unreadReminderInterval = prev }
}

// SetBranchHistoryPREnrichmentForTest flips the conv_branch_history PR
// enrichment gate, which production leaves off by default. A test that
// wants refreshBranchLink to stamp resolved PRs onto the history table
// calls this with true. Returns a restore closure for t.Cleanup.
func SetBranchHistoryPREnrichmentForTest(enabled bool) func() {
	prev := branchHistoryPREnrichment
	branchHistoryPREnrichment = enabled
	return func() { branchHistoryPREnrichment = prev }
}

// WaitForBackgroundForTest blocks until every goBackground goroutine
// (spawn / clone post-init, etc.) has returned. Flow setup registers
// this in t.Cleanup so the next test's db.ResetForTest doesn't race a
// previous test's post-init goroutine inside db.Open's sync.Once, and
// so t.TempDir's RemoveAll doesn't trip on writes that arrive after
// teardown started (post-init writes to $HOME/.tclaude/db.sqlite via
// db.FindSessionsByConvID).
//
// Drain time is bounded by reincarnateAliveTimeout — flow_setup_test.go
// shrinks both timing knobs via SetWaitTimingsForTest so the bound is
// milliseconds, not minutes.
func WaitForBackgroundForTest() { waitBackground() }

// ResetDeliveryDebounceForTest clears the process-local delivery throttle.
// Flow scenarios reuse stable fixture conv IDs across -count iterations, while
// production naturally retains this state for the daemon lifetime.
func ResetDeliveryDebounceForTest() {
	flushDebounceMu.Lock()
	flushDebounce = map[string]time.Time{}
	flushDebounceMu.Unlock()
}

// ResetCodexRefreshThrottleForTest makes the next dashboard snapshot poll the
// incremental Codex telemetry follower immediately. Flow tests use stable
// session IDs across -count iterations, unlike production daemon sessions.
func ResetCodexRefreshThrottleForTest(sessionID string) {
	db.NotifyStatusChanged() // Expire dependent snapshots together with the reader.

	resetCodexRefreshThrottleForTest(sessionID)
}

// SetPrepareResourceCgroupForTest swaps the cgroup boundary a flow test cannot
// create for real: the sandbox-implementation assignment probes it before
// recording a posture that needs one, and a host with no delegated cgroup v2
// subtree would otherwise refuse every such assignment. Pass an error to drive
// the refusal branch deliberately.
//
// This does not add a swap point. prepareResourceCgroup is already an
// indirection in production code (resource_limits.go), already swapped by the
// in-package resource_delegation_test.go; this only exposes it to the
// agentd_test flow package. It is an external boundary in the same sense tmux
// and `session new` are: creating a cgroup writes to the host's cgroup v2
// hierarchy, which a test process cannot do unless the machine happens to
// delegate one. Running it for real would make these scenarios pass or skip by
// accident of the runner, which is the opposite of what they are for — the
// boundary itself is covered at the launch seam in pkg/claude/session.
func SetPrepareResourceCgroupForTest(
	fn func(sessionID string, limits sandboxpolicy.ResourceLimits) (string, func(), error),
) func() {
	previous := prepareResourceCgroup
	prepareResourceCgroup = fn
	return func() { prepareResourceCgroup = previous }
}

// SetTmuxCacheTTLForTest overrides the shared LiveTmuxSessions cache TTL and
// clears any warm entry, returning a restore closure. newFlow sets it to 0 so
// the cache is transparent (every call re-probes) — preserving each existing
// scenario's tmux-liveness freshness across back-to-back fetches. The TCL-370
// coalescing test re-sets a positive TTL to observe the tick's parallel
// handlers share one probe.
func SetTmuxCacheTTLForTest(ttl time.Duration) func() {
	liveTmuxCache.mu.Lock()
	prev := liveTmuxCache.ttl
	liveTmuxCache.ttl = ttl
	liveTmuxCache.valid = false
	liveTmuxCache.sessions = nil
	liveTmuxCache.err = nil
	liveTmuxCache.expires = time.Time{}
	liveTmuxCache.mu.Unlock()
	return func() {
		liveTmuxCache.mu.Lock()
		liveTmuxCache.ttl = prev
		liveTmuxCache.valid = false
		liveTmuxCache.sessions = nil
		liveTmuxCache.err = nil
		liveTmuxCache.expires = time.Time{}
		liveTmuxCache.mu.Unlock()
	}
}

// SweepWaveChoreographiesForTest runs one pass of the staged-spawn wave runner
// (JOH-244) synchronously — the flow-test entry point that drives a
// choreography forward one gate check without waiting on the production ticker.
// Not a subprocess mock: it just ticks the sweeper the daemon otherwise runs on
// a timer, so a test can assert wave-by-wave advancement deterministically.
func SweepWaveChoreographiesForTest() { sweepWaveChoreographies() }

// SetWaitTimingsForTest overrides reincarnateAliveTimeout +
// reincarnateReadyDelay for the duration of a test. Returns a restore
// closure intended for t.Cleanup. Flow tests call this at setup so the
// post-init drain in WaitForBackgroundForTest can't sit for 60s when a
// scenario doesn't bring the new conv online.
func SetWaitTimingsForTest(aliveTimeout, readyDelay time.Duration) func() {
	prevAlive := reincarnateAliveTimeout
	prevDelay := reincarnateReadyDelay
	reincarnateAliveTimeout = aliveTimeout
	reincarnateReadyDelay = readyDelay
	return func() {
		reincarnateAliveTimeout = prevAlive
		reincarnateReadyDelay = prevDelay
	}
}

func SetReincarnateSpawnTimeoutForTest(timeout time.Duration) func() {
	previous := reincarnateSpawnTimeout
	reincarnateSpawnTimeout = timeout
	return func() { reincarnateSpawnTimeout = previous }
}

// SetInjectSettleDelayForTest shrinks injectTextAndSubmit's per-send-keys
// settle gap for the duration of a test. The simulator processes
// keystrokes synchronously, so the production 500 ms window is pure dead
// wait in flow tests — every soft /exit, /rename, welcome and nudge pays
// ~1 s of it. Flow setup calls this so the whole suite stops sleeping.
// Returns a restore closure for t.Cleanup.
func SetInjectSettleDelayForTest(d time.Duration) func() {
	prevSettle := injectSettleDelay
	prevGap := signalExitKeyGap
	injectSettleDelay = d
	signalExitKeyGap = d
	return func() {
		injectSettleDelay = prevSettle
		signalExitKeyGap = prevGap
	}
}

// SetTmuxCommandTimeoutForTest shrinks the nudge-path subprocess deadline so
// a flow can model a hung tmux client without paying the production five
// seconds. Returns a restore closure intended for t.Cleanup.
func SetTmuxCommandTimeoutForTest(d time.Duration) func() {
	prev := tmuxCommandTimeout
	tmuxCommandTimeout = d
	return func() { tmuxCommandTimeout = prev }
}

// ControlNextTmuxCommandTimeoutForTest replaces only the next tmux command's
// real timer with a caller-fired timeout. The timer is armed after the child
// process starts, so receiving from armed is a causal subprocess-start barrier;
// firing it then exercises production kill, reap, and timeout handling without
// sleeping until the deadline. Later commands retain the production timer.
func ControlNextTmuxCommandTimeoutForTest() (armed <-chan time.Duration, fire func(), restore func()) {
	armedCh := make(chan time.Duration, 1)
	firedCh := make(chan time.Time, 1)
	previous := startTmuxCommandTimer
	var claimed atomic.Bool
	startTmuxCommandTimer = func(timeout time.Duration) (<-chan time.Time, func()) {
		if claimed.CompareAndSwap(false, true) {
			armedCh <- timeout
			return firedCh, func() {}
		}
		return previous(timeout)
	}
	fireTimeout := func() {
		select {
		case firedCh <- time.Time{}:
		default:
		}
	}
	return armedCh, fireTimeout, func() {
		fireTimeout()
		startTmuxCommandTimer = previous
	}
}

// SetNudgeRetryTimingForTest overrides durable retry backoff timings for a
// flow that drives failure → reaper retry without real 30-second sleeps.
func SetNudgeRetryTimingForTest(base, max time.Duration) func() {
	prevBase, prevMax := nudgeRetryBase, nudgeRetryMax
	nudgeRetryBase, nudgeRetryMax = base, max
	return func() { nudgeRetryBase, nudgeRetryMax = prevBase, prevMax }
}

// RunStaleNudgeWatchdogForTest runs only the reaper tick's stale-queue
// watchdog at now, so a test can count its own liveness probes without the
// rest of the sweep's tmux traffic.
func RunStaleNudgeWatchdogForTest(now time.Time) { warnStaleNudgeQueues(now) }

// SetStaleNudgeTimingForTest shrinks the queue-health threshold/throttle and
// resets its process-local cadence map for deterministic log assertions.
func SetStaleNudgeTimingForTest(threshold, every time.Duration) func() {
	prevThreshold, prevEvery := staleNudgeThreshold, staleNudgeLogEvery
	staleNudgeThreshold, staleNudgeLogEvery = threshold, every
	staleNudgeLogMu.Lock()
	staleNudgeLoggedAt = map[string]time.Time{}
	staleNudgeOfflineAt = map[string]time.Time{}
	staleNudgeLogMu.Unlock()
	return func() {
		staleNudgeThreshold, staleNudgeLogEvery = prevThreshold, prevEvery
		staleNudgeLogMu.Lock()
		staleNudgeLoggedAt = map[string]time.Time{}
		staleNudgeOfflineAt = map[string]time.Time{}
		staleNudgeLogMu.Unlock()
	}
}

// SetSoftExitRetryDelayForTest shrinks the background soft-exit retry's
// per-attempt wait for the duration of a test. Production waits a few
// seconds between re-injecting /exit into a still-alive pane; under the
// synchronous simulator that is pure dead wait that every stop/retire/
// reincarnate flow would pay (and WaitForBackgroundForTest would block
// on). Returns a restore closure for t.Cleanup.
func SetSoftExitRetryDelayForTest(d time.Duration) func() {
	prev := softExitRetryDelay
	softExitRetryDelay = d
	return func() { softExitRetryDelay = prev }
}

// SetSoftExitEscalationTimingForTest shrinks the escalation ladder's waits.
// Production gives a pane 10s to honour its soft exit and 2s per signal step;
// under the synchronous simulator both are pure dead wait that every
// stop/retire flow (and the WaitForBackgroundForTest drain) would pay.
func SetSoftExitEscalationTimingForTest(deadline, signalGrace, poll time.Duration) func() {
	prevDeadline := softExitEscalationDeadline
	prevGrace := softExitEscalationSignalGrace
	prevPoll := softExitEscalationPollInterval
	softExitEscalationDeadline = deadline
	softExitEscalationSignalGrace = signalGrace
	softExitEscalationPollInterval = poll
	return func() {
		softExitEscalationDeadline = prevDeadline
		softExitEscalationSignalGrace = prevGrace
		softExitEscalationPollInterval = prevPoll
	}
}

// SetSoftExitEscalationProcessForTest swaps the ladder's two OS-process
// boundaries: whether the pane process still exists, and how it is signalled.
// A flow test drives a pane that survives tmux kill through them without the
// suite ever signalling a real process.
func SetSoftExitEscalationProcessForTest(
	alive func(pid int) bool,
	signal func(pid int, sig syscall.Signal) error,
) func() {
	prevAlive := lifecycleProcessAlive
	prevSignal := signalLifecycleProcessGroup
	if alive != nil {
		lifecycleProcessAlive = alive
	}
	if signal != nil {
		signalLifecycleProcessGroup = signal
	}
	return func() {
		lifecycleProcessAlive = prevAlive
		signalLifecycleProcessGroup = prevSignal
	}
}

// LifecycleProcessAliveForTest calls whichever alive predicate is currently
// installed. It exists so a flow test can PROVE the fixture neutralized the
// escalation ladder's process rungs, rather than trusting that newFlow still
// does it.
//
// Only the alive predicate is exposed, and the asymmetry is deliberate rather
// than an oversight: calling the signaller to check it would deliver a real
// signal on exactly the runs where the default went missing — the failure the
// check exists to catch. alive=false stands the ladder down before any signal
// is attempted, so it is the safe end to observe.
//
// That "before" is a property of escalateStuckSoftExit's current ordering
// (waitForPaneProcessGone, then signal), not a law: a future reorder that
// signalled first would leave this check green while a production signaller
// fired. Worth knowing, and still the right trade — the alternative is a check
// that delivers a real signal on exactly the runs where the default is gone.
func LifecycleProcessAliveForTest(pid int) bool { return lifecycleProcessAlive(pid) }

// SetSoftExitEscalationPollForTest observes each watchdog probe.
func SetSoftExitEscalationPollForTest(fn func()) func() {
	prev := softExitEscalationPollForTest
	softExitEscalationPollForTest = fn
	return func() { softExitEscalationPollForTest = prev }
}

// SetBeforeSoftExitEscalationRevalidateForTest installs a seam in the narrow
// window after the watchdog deadline and before escalation revalidates the
// frozen pane under the conversation launch lock.
func SetBeforeSoftExitEscalationRevalidateForTest(fn func()) func() {
	prev := beforeSoftExitEscalationRevalidateForTest
	beforeSoftExitEscalationRevalidateForTest = fn
	return func() { beforeSoftExitEscalationRevalidateForTest = prev }
}

func SetBeforeOpenCodeTUICommandStatusCheckForTest(fn func()) func() {
	previous := beforeOpenCodeTUICommandStatusCheckForTest
	beforeOpenCodeTUICommandStatusCheckForTest = fn
	return func() { beforeOpenCodeTUICommandStatusCheckForTest = previous }
}

func InjectSoftExitForTest(convID, exitCmd, reason string) bool {
	return injectSoftExit(convID, exitCmd, reason, nil)
}

// SetUnknownIntentCleanupDelayForTest shrinks the observer window retained
// after a delivered soft-exit whose outcome cannot yet be observed. Production
// leaves enough time for the reaper; flow tests use a short, explicit window.
func SetUnknownIntentCleanupDelayForTest(d time.Duration) func() {
	prev := unknownIntentCleanupDelay
	unknownIntentCleanupDelay = d
	return func() { unknownIntentCleanupDelay = prev }
}

// SetAwaitUnknownIntentCleanupForTest replaces the wait of that window, so that a test ends it
// itself once it has read what must still be there.
func SetAwaitUnknownIntentCleanupForTest(wait func()) func() {
	prev := awaitUnknownIntentCleanup
	awaitUnknownIntentCleanup = wait
	return func() { awaitUnknownIntentCleanup = prev }
}

// SetRemoteControlLinkGraceForTest sets how long after a launch or a switch
// the "open" intent waits for a link before it cycles Remote Access, so a
// test can make a fresh launch count as old. Returns a restore closure.
func SetRemoteControlLinkGraceForTest(d time.Duration) func() {
	prev := remoteControlLinkGrace
	remoteControlLinkGrace = d
	return func() { remoteControlLinkGrace = prev }
}

// SetRemoteControlConfirmDelayForTest shrinks the remote-control disable
// timing for the duration of a test — the pause before CC's confirm menu
// renders, the gap between the menu keystrokes (Up/Up/Enter) and the pause
// between the two halves of an "open" cycle — the same reason as
// SetInjectSettleDelayForTest (the sim is synchronous). Returns a restore
// closure for t.Cleanup.
func SetRemoteControlConfirmDelayForTest(d time.Duration) func() {
	prevConfirm := remoteControlConfirmDelay
	prevStep := remoteControlMenuStepDelay
	prevCycle, prevPoll := remoteControlCycleDelay, remoteControlCyclePoll
	remoteControlConfirmDelay = d
	remoteControlMenuStepDelay = d
	// The cycle's wait for the pane to read off is a bound, not a pause: the
	// sim reads off at once, and a test that needs the bound to pass (a
	// disconnect that never takes) still gets a short one.
	remoteControlCycleDelay = 100 * d
	remoteControlCyclePoll = d
	return func() {
		remoteControlConfirmDelay = prevConfirm
		remoteControlMenuStepDelay = prevStep
		remoteControlCycleDelay, remoteControlCyclePoll = prevCycle, prevPoll
	}
}

// ResetCodexContextRefreshForTest clears the process-local Codex context
// refresh throttle. Flow tests reset the DB between scenarios; clearing this
// cache keeps repeated runs of the same session label deterministic.
func ResetCodexContextRefreshForTest() {
	db.NotifyStatusChanged() // Expire dependent snapshots together with the reader.

	codexContextRefreshMu.Lock()
	defer codexContextRefreshMu.Unlock()
	codexContextRefreshMu.last = nil
	codexContextRefreshMu.stopping = false
}

// AsHumanPeer attaches a synthetic peer context that classify() resolves
// to the human operator (classHuman) — modelling a CLI caller holding a
// valid operator token. All permission gates pass.
func AsHumanPeer(r *http.Request) *http.Request {
	p := &peer{PID: 99999, HumanTokenValid: true}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// AsLinkedMachine marks a request as forwarded from a linked machine: by its operator with
// unrestricted trust ("trusted"), or under grants by its operator ("operator") or an agent of it
// ("agent").
func AsLinkedMachine(r *http.Request, who string) *http.Request {
	ctx := context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)
	const machine = "machine-elsewhere"
	switch who {
	case "operator":
		ctx = context.WithValue(ctx, peerGrantKey{}, &peerGrantAuthority{peer: machine, principal: peerPrincipal(nil, machine)})
	case "agent":
		ctx = context.WithValue(ctx, peerGrantKey{}, &peerGrantAuthority{peer: machine,
			principal: peerPrincipal(&peerView{agent: &proto.PeerViewAgent{ID: "agt_elsewhere"}}, machine)})
	}
	return r.WithContext(ctx)
}

// AsRemoteLogin marks a request as the operator's from a phone or another computer, logged in
// until expires.
func AsRemoteLogin(r *http.Request, expires time.Time) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), remoteAuthedCtxKey{}, remoteAuthSession{ExpiresAt: expires}))
}

// SpendChatPeerReactionsForTest counts as many reactions of the machine.
func SpendChatPeerReactionsForTest(machine string, count int) {
	for range count {
		chatPeerReacts.allow(chatCaller{ID: db.ChatElsewhere{Machine: machine}.String()})
	}
}

// HoldChatPeerSearchForTest is a search of the machine that has not ended.
func HoldChatPeerSearchForTest(machine string) (end func()) {
	end, ok := admitChatPeerSearch(httptest.NewRecorder(), chatCaller{ID: db.ChatElsewhere{Machine: machine}.String()})
	if !ok {
		panic("too many searches")
	}
	return end
}

// SetChatPeerSearchTimeForTest is how long a search over a link may take.
func SetChatPeerSearchTimeForTest(d time.Duration) (restore func()) {
	was := chatPeerSearchTime
	chatPeerSearchTime = d
	return func() { chatPeerSearchTime = was }
}

// PeerChatRoutePatterns are the patterns of the chat's routes for linked machines.
func PeerChatRoutePatterns() []string {
	var out []string
	for pattern := range peerChatRoutes {
		out = append(out, pattern)
	}
	return out
}

// PeerAgentViewHandlerForTest answers an agent of a linked machine, for the groups that its
// machine checked.
func PeerAgentViewHandlerForTest(instanceID, agentID, name string, groups ...string) http.Handler {
	return peerViewHandlerFor(instanceID, &proto.PeerViewAgent{ID: agentID, Name: name, Groups: groups})
}

// SetChatMachineForTest puts answer behind every linked machine. as is nil for the operator.
func SetChatMachineForTest(answer func(peer string, as *proto.PeerViewAgent, r *http.Request) *httptest.ResponseRecorder) (restore func()) {
	was := askChatMachine
	askChatMachine = func(ctx context.Context, peer *db.FederationPeer, req fedPeerViewRequest) (fedPeerViewReply, error) {
		r := httptest.NewRequest(req.Method, "http://peer"+req.URI, bytes.NewReader(req.Body))
		r.Header = req.Header
		served, over := context.WithCancel(r.Context()) // as acceptPeerViewOpen, once the answer is sent
		defer over()
		r = r.WithContext(served)
		rec := answer(peer.InstanceID, peerViewPrincipalFrom(ctx), r)
		if rec == nil {
			return fedPeerViewReply{}, errPeerViewOffline
		}
		return fedPeerViewReply{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}, nil
	}
	return func() { askChatMachine = was }
}

// ChatReadsAtOnceForTest has what is read on another machine for a notice read by who asks for it.
func ChatReadsAtOnceForTest() (restore func()) {
	was := chatReadLater
	chatReadLater = func(f func()) { f() }
	return func() { chatReadLater = was }
}

// ChatNoticesThereReadyForTest hands an agent's waiting messages through what a delivery does with
// them first, and returns how many can be given to it now.
func ChatNoticesThereReadyForTest(agentID string) int {
	msgs, err := db.ListUndeliveredForAgent(agentID)
	if err != nil {
		panic(err)
	}
	return len(withoutChatUnread(agentID, msgs, func() bool { return true }))
}

// SetChatSharedForTest sets how long what the operator read on another machine is given again.
func SetChatSharedForTest(d time.Duration) func() {
	prev := chatSharedFor
	chatSharedFor = d
	return func() { chatSharedFor = prev }
}

// ChatSharedUncountedForTest starts the operator's readings on another machine so that
// WaitForBackgroundForTest doesn't wait for them: for a test whose other machine waits itself.
func ChatSharedUncountedForTest() func() {
	prev := chatSharedRun
	chatSharedRun = func(f func()) { go f() }
	return func() { chatSharedRun = prev }
}

// ResetChatTheresForTest forgets the posts that were read on other machines.
func ResetChatTheresForTest() {
	chatTheresRead.Lock()
	defer chatTheresRead.Unlock()
	clear(chatTheresRead.texts)
	clear(chatTheresRead.reading)
	chatOperatorTexts.Lock()
	defer chatOperatorTexts.Unlock()
	clear(chatOperatorTexts.texts)
}

// FederationCatalogForTest is what this machine says of itself to a linked one.
func FederationCatalogForTest(peer string) (string, error) {
	cat, err := buildFederationCatalog(peer)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(cat)
	return string(raw), err
}

// FederationPublicKeyForTest is the key behind FederationInstanceIDForTest.
func FederationPublicKeyForTest() []byte {
	id, err := federationIdentity()
	if err != nil {
		panic(err)
	}
	return id.Pub
}

// SpendInboundMailForTest uses up n of what a linked machine can send agents here in a minute.
func SpendInboundMailForTest(instanceID string, n int) bool {
	return currentFederation().allowInboundN(instanceID, n)
}

// PeerViewBodyLimitForTest is how large a request of a linked machine to path may be.
func PeerViewBodyLimitForTest(path string) int { return peerViewBodyLimit(path) }

// ResetChatPeerLimitsForTest forgets what linked machines asked for.
func ResetChatPeerLimitsForTest() {
	chatPeerReacts.mu.Lock()
	clear(chatPeerReacts.days)
	chatPeerReacts.mu.Unlock()
	for _, l := range []*chatPeerLimiter{chatPeerReads, chatPeerPosts, chatPeerPieces, chatPeerSentPieces} {
		l.mu.Lock()
		clear(l.at)
		l.mu.Unlock()
	}
	for _, g := range []*chatGiven{chatGivenFiles, chatTakenFiles} {
		g.mu.Lock()
		clear(g.hours)
		g.mu.Unlock()
	}
}

// SetChatFilesTakenForTest sets how much of a machine's files is kept here, and taken in a day.
func SetChatFilesTakenForTest(kept, perDay int64) func() {
	chatTakenFiles.mu.Lock()
	defer chatTakenFiles.mu.Unlock()
	wasKept, wasDay := chatPeerKeptMost, chatTakenFiles.perDay
	chatPeerKeptMost, chatTakenFiles.perDay = kept, perDay
	return func() { chatPeerKeptMost, chatTakenFiles.perDay = wasKept, wasDay }
}

// SetChatSendingRunForTest has run start what sends a post with files to another machine.
func SetChatSendingRunForTest(run func(func())) func() {
	was := chatSendingRun
	chatSendingRun = run
	return func() { chatSendingRun = was }
}

func TidyChatFilesOnTheWayForTest() { tidyChatFilesOnTheWay() }

// HoldPeerViewTimeForTest takes the time limit off what peers ask here: a slow machine then only
// makes a test slow. Hold it before the federation starts.
func HoldPeerViewTimeForTest() func() {
	before := fedPeerViewServing
	fedPeerViewServing = context.WithCancel
	return func() { fedPeerViewServing = before }
}

// SetChatPieceFreedForTest hears of each piece of a file that has gone out and freed its place.
func SetChatPieceFreedForTest(freed func()) func() {
	chatGivenFiles.mu.Lock()
	defer chatGivenFiles.mu.Unlock()
	before := chatGivenFiles.freed
	chatGivenFiles.freed = freed
	return func() { SetChatPieceFreedForTest(before) }
}

// SetChatGivenPerDayForTest sets how much of the files here a machine gets in a day.
func SetChatGivenPerDayForTest(bytes int64) func() {
	chatGivenFiles.mu.Lock()
	defer chatGivenFiles.mu.Unlock()
	before := chatGivenFiles.perDay
	chatGivenFiles.perDay = bytes
	return func() { SetChatGivenPerDayForTest(before) }
}

// ChatLineNowForTest is the time by that clock.
func ChatLineNowForTest() time.Time { return chatLineNow() }

// SetChatLineClockForTest is the clock by which pieces of files between machines are fast or slow.
func SetChatLineClockForTest(now func() time.Time) func() {
	before := chatLineNow
	chatLineNow = now
	return func() { chatLineNow = before }
}

// SetChatFilesThereForTest sets how much is kept of other machines' files, and has no pause before
// a piece is asked for again.
func SetChatFilesThereForTest(bytes int64) func() {
	most, pause := chatFilesThereMostBytes, chatFetchPause
	chatFilesThereMostBytes, chatFetchPause = bytes, 0
	return func() { chatFilesThereMostBytes, chatFetchPause = most, pause }
}

func TidyChatFilesThereForTest() { tidyChatFilesThere() }

// HoldPerMinuteForTest stops the clock of what a machine may do in a minute: on a slow computer a
// test needs longer than that to use it up.
func HoldPerMinuteForTest() func() {
	prev, now := perMinuteNow, time.Now()
	perMinuteNow = func() time.Time { return now }
	return func() { perMinuteNow = prev }
}

// ChatRoutePatterns are the patterns of all chat routes.
func ChatRoutePatterns() []string {
	var out []string
	for _, route := range chatRoutes {
		out = append(out, route.pattern)
	}
	return out
}

// AsUnconfirmedPeer attaches a synthetic peer that classify() resolves
// to classUnconfirmed — a caller with no Claude Code ancestor and no
// operator token. Fail-closed: every human-vs-agent gate refuses it.
func AsUnconfirmedPeer(r *http.Request) *http.Request {
	p := &peer{PID: 99999}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// AsAgentPeer attaches a synthetic peer context that requirePermission
// resolves to convID. Default-permission lookups (config + DB) still
// run, so grants must be in place for the endpoint to succeed.
func AsAgentPeer(r *http.Request, convID string) *http.Request {
	p := &peer{PID: 99999, HasClaudeAncestor: true, ConvID: convID}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// AsAgentPeerWithPID is AsAgentPeer with a caller pid the test chooses.
// The hook broker resolves its target session by walking that pid's
// ancestry (never by anything the request says), so a broker test has to
// be able to place its caller in a process tree — see
// SetProcTreeForTest.
func AsAgentPeerWithPID(r *http.Request, convID string, pid int) *http.Request {
	p := &peer{PID: pid, HasClaudeAncestor: true, ConvID: convID}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// AsResolvedPeer attaches the peer the production identity middleware would
// have attached for a caller whose socket peer credential is pid: both the
// conv-id and the has-a-harness-ancestor verdict come from convIDForPID's
// real walk over the installed process tree (see SetProcTreeWithExeForTest).
//
// Use it instead of AsAgentPeer when the identity RESOLUTION is what a test
// is about. AsAgentPeer asserts the answer — it hands the handler a conv-id
// — so a test built on it cannot see a caller the daemon would have refused
// as unidentifiable, which is exactly what happened to every Copilot pane
// (TCL-1049).
func AsResolvedPeer(r *http.Request, pid int) *http.Request {
	p := &peer{PID: pid}
	p.ConvID, p.HasClaudeAncestor = convIDForPID(pid)
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// SetProcTreeForTest installs a synthetic process tree over the /proc
// readers the identity walks use, so a flow test can model the
// harness → wrapper → pane ancestry an identity resolution depends on
// without spawning real processes. Unlisted pids resolve to init, ending
// the walk. Returns a restore function.
//
// Every pid's executable reads back as "" — a tree that models processes by
// name only. That also keeps the walks deterministic: the real exe reader
// would otherwise resolve a synthetic pid against whatever host process
// happens to hold that number. Use SetProcTreeWithExeForTest to model a
// harness whose name and executable differ.
func SetProcTreeForTest(name map[int]string, parent map[int]int) func() {
	return SetProcTreeWithExeForTest(name, nil, parent)
}

// SetProcTreeWithExeForTest is SetProcTreeForTest with per-pid executable
// basenames, so a test can model the case the name-only tree cannot: a
// harness process whose /proc/<pid>/comm is NOT its binary's name because it
// renamed its main thread. Copilot's Node SEA does this (comm "MainThread",
// exe "copilot"), which is what made its panes unidentifiable — TCL-1049.
func SetProcTreeWithExeForTest(name, exe map[int]string, parent map[int]int) func() {
	prevName, prevParent, prevExe, prevAlive := procName, procParent, procExePath, procAlive
	procName = func(pid int) string { return name[pid] }
	procExePath = func(pid int) string { return exe[pid] }
	procParent = func(pid int) int {
		if p, ok := parent[pid]; ok {
			return p
		}
		return 1
	}
	// A synthetic pid exists when the tree says anything about it. Unlisted
	// pids are gone, which is what a test modelling a vanished caller wants.
	procAlive = func(pid int) bool {
		_, hasParent := parent[pid]
		return hasParent || name[pid] != "" || exe[pid] != ""
	}
	return func() { procName, procParent, procExePath, procAlive = prevName, prevParent, prevExe, prevAlive }
}

// InstallBrokerProcTableTestDefaults turns off the whole-table process
// snapshot for the test binary and makes liveness follow the per-pid parent
// reader. Every identity test installs a synthetic tree over the per-pid
// readers; a real `ps` snapshot would resolve those synthetic pids against
// whatever host processes happen to hold the numbers. Called from TestMain.
func InstallBrokerProcTableTestDefaults() {
	brokerProcSnapshot = func() map[int]procTableEntry { return nil }
	// Synthetic pids have no real process to read a start identity from;
	// every one reads as the same, unchanging process.
	brokerProcessStartIdentity = func(int) (string, time.Time, error) { return "test-start", time.Time{}, nil }
	readProcEntry = func(pid int) procTableEntry {
		return procTableEntry{ppid: procParent(pid), name: procName(pid)}
	}
	procAlive = func(pid int) bool { return pid > 0 && procParent(pid) != 0 }
}

// SetBrokerProcSnapshotForTest serves the brokered walks from a fixed
// snapshot, modelling the macOS whole-table read. Returns a restore
// function.
func SetBrokerProcSnapshotForTest(snap map[int]struct {
	PPID int
	Name string
}) func() {
	prev := brokerProcSnapshot
	table := map[int]procTableEntry{}
	for pid, e := range snap {
		table[pid] = procTableEntry{ppid: e.PPID, name: e.Name, exeName: true}
	}
	brokerProcSnapshot = func() map[int]procTableEntry { return table }
	return func() { brokerProcSnapshot = prev }
}

// SetOperatorTokenForTest installs a known operator token so flow tests
// can exercise the dashboard browser-login path (handleDashboardLogin)
// without scraping the random startup banner. Returns a restore
// function tests schedule via t.Cleanup.
func SetOperatorTokenForTest(tok string) func() {
	operatorTokenMu.Lock()
	prev := operatorToken
	operatorToken = tok
	operatorTokenMu.Unlock()
	return func() {
		operatorTokenMu.Lock()
		operatorToken = prev
		operatorTokenMu.Unlock()
	}
}

// SetPopupBaseURLForTest overrides the popup base URL so flow tests
// can reach the X-Tclaude-Ask-Human escalation branch without binding
// a real loopback HTTP server. Returns a restore function tests can
// schedule via t.Cleanup.
func SetPopupBaseURLForTest(url string) func() {
	prev := popupBaseURL
	popupBaseURL = url
	return func() { popupBaseURL = prev }
}

// ResetBgShellReconcileCacheForTest drops every cached background-shell
// liveness verdict. The reconcile is throttled per session
// (bgShellReconcileMinInterval) so a dashboard poll does not re-walk the
// host's process table on every tick; a flow test drives several distinct
// ledger states through one session id far faster than that, and would
// otherwise read a stale count.
func ResetBgShellReconcileCacheForTest() {
	db.NotifyStatusChanged() // Expire dependent snapshots together with the reader.

	bgShellReconcileMu.Lock()
	defer bgShellReconcileMu.Unlock()
	bgShellReconcileMu.last = nil
}

// SetBgShellDescendantCommandLinesForTest replaces process-table enumeration
// so flow tests that exercise hook and lifecycle behavior do not depend on the
// process tree of the harness running `go test`.
func SetBgShellDescendantCommandLinesForTest(fn func(int) ([]string, bool)) func() {
	previous := bgShellDescendants
	bgShellDescendants = func(pid int, _ time.Time) ([]session.DescendantProcess, bool) {
		cmdlines, ok := fn(pid)
		var procs []session.DescendantProcess
		for i, c := range cmdlines {
			// A PID that no host has: when the process started is asked of the
			// host, and 0 is macOS's kernel, as old as the last restart.
			procs = append(procs, session.DescendantProcess{PID: -1 - i, Cmdline: c})
		}
		return procs, ok
	}
	return func() { bgShellDescendants = previous }
}

// SetAccessRequestNotifyForTest captures the production access-request
// notification arguments without invoking a host desktop notifier.
func SetAccessRequestNotifyForTest(notify func(string, string, string, string, string)) func() {
	previous := accessRequestNotify
	accessRequestNotify = notify
	return func() { accessRequestNotify = previous }
}

// RefreshCodexUsageForTest runs one Codex usage scan synchronously — the
// same work startCodexUsagePoller does on its timer — so a flow test can
// populate the in-memory snapshot from rollouts it just wrote under the
// test $HOME, then assert the result on /api/snapshot without standing up
// the poller goroutine.
func RefreshCodexUsageForTest() {
	refreshCodexUsage(true)
}

// StubApprovalForTest swaps the human-approval popup with a stub that
// returns `decision` immediately. Returns a restore function. The
// approvalRequest type stays unexported; the stub closes over `decision`
// and discards the request body since flow tests only care about the
// outcome, not the popup payload.
func StubApprovalForTest(decision bool) func() {
	prev := RequestHumanApprovalImpl
	RequestHumanApprovalImpl = func(*approvalRequest, string) bool {
		return decision
	}
	return func() { RequestHumanApprovalImpl = prev }
}

// StubApprovalWithSideEffectForTest swaps the human-approval popup with a stub
// that runs fn BEFORE deciding. A real popup blocks for as long as the human
// takes to look at it — up to the 300s ceiling — and the world can change in
// that window; fn is how a flow test drives exactly that, by rewriting config
// or revoking a grant while the request sits waiting for an answer.
func StubApprovalWithSideEffectForTest(decision bool, fn func()) func() {
	prev := RequestHumanApprovalImpl
	RequestHumanApprovalImpl = func(*approvalRequest, string) bool {
		fn()
		return decision
	}
	return func() { RequestHumanApprovalImpl = prev }
}

// StubCountingApprovalForTest swaps the human-approval popup with an immediate
// decision and returns a counter accessor plus restore function. It lets flow
// tests distinguish one logical approval from duplicate popup invocations
// without exporting approvalRequest.
func StubCountingApprovalForTest(decision bool) (func() int32, func()) {
	prev := RequestHumanApprovalImpl
	var calls atomic.Int32
	RequestHumanApprovalImpl = func(*approvalRequest, string) bool {
		calls.Add(1)
		return decision
	}
	return calls.Load, func() { RequestHumanApprovalImpl = prev }
}

// StubAlwaysAllowApprovalForTest swaps the popup with a stub that drives
// the "Always allow for this agent" outcome (JOH-367): it routes through
// the REAL applyApprovalOutcome, so it audits AND persists the allow
// override exactly as the production waiter would when the human clicks
// that button. Lets a flow test assert that an always-allow decision both
// lets the pending request through and grants the agent going forward.
// Returns a restore function for t.Cleanup.
func StubAlwaysAllowApprovalForTest() func() {
	prev := RequestHumanApprovalImpl
	RequestHumanApprovalImpl = func(req *approvalRequest, _ string) bool {
		return applyApprovalOutcome(req, outcomeApproveAlways)
	}
	return func() { RequestHumanApprovalImpl = prev }
}

// StubScopedAlwaysAllowApprovalForTest is the narrow twin of
// StubAlwaysAllowApprovalForTest: it drives the "Always allow — <scope>"
// outcome through the REAL applyApprovalOutcome, so the persisted override
// carries exactly the scope the gate derived for the pending request.
// Returns a restore function for t.Cleanup.
func StubScopedAlwaysAllowApprovalForTest() func() {
	prev := RequestHumanApprovalImpl
	RequestHumanApprovalImpl = func(req *approvalRequest, _ string) bool {
		return applyApprovalOutcome(req, outcomeApproveAlwaysScoped)
	}
	return func() { RequestHumanApprovalImpl = prev }
}

// SetAutoGrantableForTest temporarily flags a registry slug as eligible for
// the popup's always-allow buttons.
//
// It exists because the two policy sets do not yet overlap: every slug that
// is auto-grantable today (human.clipboard, human.notify) declares no scope
// dimensions, and every slug that declares dimensions is not auto-grantable.
// The scoped-persist MACHINERY is nonetheless live and must be pinned now, so
// a test borrows a dimensioned slug rather than the production policy being
// widened to suit a test. Returns a restore function for t.Cleanup.
func SetAutoGrantableForTest(slug string) func() {
	for i := range permissionRegistry {
		if permissionRegistry[i].Slug != slug {
			continue
		}
		prev := permissionRegistry[i].AutoGrantable
		permissionRegistry[i].AutoGrantable = true
		return func() { permissionRegistry[i].AutoGrantable = prev }
	}
	panic("SetAutoGrantableForTest: unknown slug " + slug)
}

// BuildDashboardHandlerForTest exposes the dashboard mux (the
// dashboard-listener mux that hosts `/`, `/api/snapshot`,
// `/api/groups/...` mutation endpoints, and the access-request decision
// endpoint in production). Flow tests use this when asserting the
// dashboard's snapshot or edit endpoints — `BuildHandlerForTest` only
// covers the /v1 Unix-socket mux.
//
// Initialises the dashboard session token if it isn't already, then
// returns a `dashTestHandler` that injects a valid cookie + Origin on
// every request — the dashboard's auth checks would otherwise refuse
// the synthetic httptest peer.
// ServePeerDashboardSnapshotForTest serves /api/snapshot as an unrestricted
// trusted peer receives it (servePeerSnapshot), without a federation setup.
func ServePeerDashboardSnapshotForTest(w http.ResponseWriter, r *http.Request) {
	initDashboardToken()
	ctx := context.WithValue(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true), peerSnapshotCtxKey{}, true)
	handleDashboardSnapshot(w, r.Clone(ctx))
}

// ServePeerDashboardForTest serves a dashboard request as a fully trusted
// linked machine's operator makes it.
func ServePeerDashboardForTest(w http.ResponseWriter, r *http.Request) {
	peerDashboardMux().ServeHTTP(w, r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)))
}

func BuildDashboardHandlerForTest() http.Handler {
	initDashboardToken()
	mux := http.NewServeMux()
	registerDashboardRoutes(mux)
	// Wrap with auditRequests exactly as the production popup server does,
	// so flow tests exercise the dashboard audit-capture path too.
	return &dashTestHandler{inner: auditRequests(mux)}
}

// RegisterDashboardRoutesForTest exposes registerDashboardRoutes
// directly without the dashTestHandler cookie-injection wrapper. Lets
// flow tests prove that the dashboard's auth check actually refuses
// uncookied requests (rather than the test harness silently passing
// because it always injects a cookie).
func RegisterDashboardRoutesForTest(mux *http.ServeMux) {
	initDashboardToken()
	registerDashboardRoutes(mux)
}

// TermWSHook is the terminal-WebSocket PTY seam (see termWSHook in
// dashboard_term.go): the env-gated real-browser terminal smoke swaps the
// tmux/attach command runPTYOverWS would spawn for a deterministic PTY
// program, and observes PTY starts, applied resizes, and per-connection
// teardowns from outside the browser.
type TermWSHook = termWSHook

// SetTermWSHookForTest installs the terminal-WebSocket PTY hook. Returns a
// restore function for t.Cleanup. Install it BEFORE serving the dashboard
// handler — runPTYOverWS reads the hook once per connection.
func SetTermWSHookForTest(hook *TermWSHook) func() {
	prev := termWSTestHook
	termWSTestHook = hook
	return func() { termWSTestHook = prev }
}

// SetTerminalNowForTest pins the clock the agent terminal's starting checks
// read (terminalStartWindow). Returns a restore function for t.Cleanup.
func SetTerminalNowForTest(now func() time.Time) func() {
	prev := terminalNow
	terminalNow = now
	return func() { terminalNow = prev }
}

// TerminalStartWindowForTest is how long after a launch an agent terminal
// still reports a missing pane as starting.
const TerminalStartWindowForTest = terminalStartWindow

// SetOpenTerminalForTest swaps the terminal-spawning seam so flow
// tests can assert the `dir` endpoints' open path without popping a
// real window (and without failing on CI hosts that have no terminal
// emulator). Returns a restore function for t.Cleanup.
func SetOpenTerminalForTest(fn func(string) error) func() {
	prev := openTerminal
	openTerminal = fn
	return func() { openTerminal = prev }
}

// SetFocusAgentWindowForTest swaps the per-agent focus seam behind
// the bulk /api/agent-windows endpoint so flow tests can assert which
// agents the focus path was dispatched for without popping a real OS
// window. Returns a restore function for t.Cleanup. Mirrors the
// openTerminal seam.
func SetFocusAgentWindowForTest(fn func(*db.SessionRow)) func() {
	prev := focusAgentWindow
	focusAgentWindow = fn
	return func() { focusAgentWindow = prev }
}

// SetHumanMessageNotifierForTest swaps the notify-human OS-notification
// seam so a flow test can assert that handleNotifyHuman dispatched a
// desktop notification — with the right sender/group/subject/body — without
// the production notify.SendHumanMessage (which self-gates on config and
// would no-op under the test's default config anyway). The handler fires
// through goBackground, so drain with WaitForBackgroundForTest before
// asserting. Returns a restore function for t.Cleanup. Mirrors the
// reaperNotify recorder pattern.
//
// A message that waits on the operator's answer (a decision card) goes
// through the question seam beside it; fn takes both.
func SetHumanMessageNotifierForTest(fn func(senderSessionID, fromTitle, group, subject, body string)) func() {
	prev, prevQ := humanMsgNotify, humanQuestionNotify
	humanMsgNotify = fn
	humanQuestionNotify = func(_, sender, title, group, subject, body string) { fn(sender, title, group, subject, body) }
	return func() { humanMsgNotify, humanQuestionNotify = prev, prevQ }
}

// RunHumanMessageAttachmentCleanupForTest runs the filesystem/DB reconciler
// synchronously for flow coverage.
func RunHumanMessageAttachmentCleanupForTest() {
	runHumanMessageAttachmentCleanup()
}

// SetHumanMessageAttachmentQuotasForTest shrinks storage limits for flow tests.
func SetHumanMessageAttachmentQuotasForTest(perSenderBytes, totalBytes int64, perSenderCount, totalCount int) func() {
	old := humanMessageAttachmentLimits
	humanMessageAttachmentLimits = attachmentLimits{
		attachmentBytesPerAgent: perSenderBytes, attachmentBytesTotal: totalBytes,
		attachmentFilesPerAgent: int64(perSenderCount), attachmentFilesTotal: int64(totalCount),
	}
	return func() { humanMessageAttachmentLimits = old }
}

// SetHumanMessageAttachmentUploadTimerForTest controls when a stalled upload
// times out without waiting for a real timer. start receives the production
// timeout and callback and returns the callback used to stop the timer.
func SetHumanMessageAttachmentUploadTimerForTest(start func(time.Duration, func()) func()) func() {
	old := humanMessageAttachmentStartUploadTimer
	humanMessageAttachmentStartUploadTimer = start
	return func() { humanMessageAttachmentStartUploadTimer = old }
}

// SetTclaudeLayerHostAvailabilityForTest swaps the host-capability predicate
// behind the sandbox-implementation gate, so a flow test can drive BOTH
// branches deterministically. Neither is otherwise reachable on demand: a CI
// runner has no unprivileged user namespaces and would only ever produce the
// refusal, while a developer host with bwrap would only ever produce the
// success — so without this seam half the contract is untestable wherever the
// test happens to run.
//
// It also resets the dashboard's disclosure cache, since a test that changes
// the answer must be able to observe the new one. Returns a restore function
// for t.Cleanup (which resets the cache again, so tests cannot leak an answer
// into each other).
func SetTclaudeLayerHostAvailabilityForTest(fn func() error) func() {
	return SetTclaudeLayerHostAvailabilitiesForTest(fn, fn)
}

func SetTclaudeLayerAccessVerdictForTest(
	fn func(string, sandboxpolicy.NetworkPosture, sandboxpolicy.RootPosture,
		sandboxpolicy.NetworkEngine) (harness.LaunchOSSandbox, error),
) func() {
	previous := resolveTclaudeLayerAccessVerdict
	resolveTclaudeLayerAccessVerdict = fn
	return func() { resolveTclaudeLayerAccessVerdict = previous }
}

func SetTclaudeLayerAccessVerdictWithIdentityForTest(
	fn func(string, sandboxpolicy.NetworkPosture, sandboxpolicy.RootPosture,
		sandboxpolicy.NetworkEngine, bool) (harness.LaunchOSSandbox, error),
) func() {
	previous := resolveTclaudeLayerAccessVerdictWithIdentity
	resolveTclaudeLayerAccessVerdictWithIdentity = fn
	return func() { resolveTclaudeLayerAccessVerdictWithIdentity = previous }
}

func SetFilteredNetworkPrerequisiteForTest(
	fn func() session.FilteredNetworkPrerequisite,
) func() {
	previous := probeFilteredNetworkPrerequisite
	probeFilteredNetworkPrerequisite = fn
	return func() { probeFilteredNetworkPrerequisite = previous }
}

// SetTclaudeLayerHostAvailabilitiesForTest independently controls the
// interactive-pane and relay-free-server capability disclosures.
func SetTclaudeLayerHostAvailabilitiesForTest(
	interactive, server func() error,
) func() {
	prev := tclaudeLayerHostAvailability
	prevServer := tclaudeLayerServerHostAvailability
	prevPresence := tclaudeLayerHostPresence
	prevServerPresence := tclaudeLayerServerHostPresence
	tclaudeLayerHostAvailability = interactive
	tclaudeLayerServerHostAvailability = server
	// The disclosure reads presence, the launch reads availability. A test
	// describing a host without the tooling must move both, or it would assert
	// a dashboard that contradicts the refusal on the same machine.
	tclaudeLayerHostPresence = interactive
	tclaudeLayerServerHostPresence = server
	resetSandboxImplHostProbeCache()
	return func() {
		tclaudeLayerHostAvailability = prev
		tclaudeLayerServerHostAvailability = prevServer
		tclaudeLayerHostPresence = prevPresence
		tclaudeLayerServerHostPresence = prevServerPresence
		resetSandboxImplHostProbeCache()
	}
}

// SetClipboardWriterForTest swaps the platform clipboard-write seam so a
// flow test can assert that handleClipboard reached the copy path with the
// exact text — without execing a real wl-copy/xclip/pbcopy/clip.exe (which
// would fail on a headless CI host anyway). The recorder returns the error
// the fake wants the handler to see, so a test can also drive the
// copy-tool-failure branch. Returns a restore function for t.Cleanup.
func SetClipboardWriterForTest(fn func(text string) error) func() {
	prev := clipboardWrite
	clipboardWrite = fn
	return func() { clipboardWrite = prev }
}

// SetDetachAgentWindowsForTest swaps the per-agent unfocus/detach seam
// behind the bulk /api/agent-windows endpoint. The fake returns the
// detached-client count the real session.DetachSessionClients would
// have, so a flow test can drive the no_window / detached / failed
// outcomes. Returns a restore function for t.Cleanup.
func SetDetachAgentWindowsForTest(fn func(*db.SessionRow) (int, error)) func() {
	prev := detachAgentWindows
	detachAgentWindows = fn
	return func() { detachAgentWindows = prev }
}

// UnfocusAllAgentWindowsForTest drives the in-process unfocus-all path
// the tray's "Unfocus all agents" item triggers, returning the outcome
// counts. The detach seam (SetDetachAgentWindowsForTest) is honoured, so
// a flow test can assert which agents were detached — and that they keep
// running — without real tmux.
func UnfocusAllAgentWindowsForTest() (targeted, detached, noWindow, failed int, err error) {
	resp, err := unfocusAllAgentWindows()
	if err != nil {
		return 0, 0, 0, 0, err
	}
	return resp.Targeted, resp.Detached, resp.NoWindow, resp.Failed, nil
}

// SetTileConfigForFocusForTest swaps the post-focus tiling config gate so
// a flow test can force auto-tiling on (and pick the layout options)
// without writing a config.json. Returns a restore for t.Cleanup.
func SetTileConfigForFocusForTest(fn func() (bool, session.TileOptions)) func() {
	prev := tileConfigForFocus
	tileConfigForFocus = fn
	return func() { tileConfigForFocus = prev }
}

// SetTileAgentWindowsForTest swaps the per-platform tiling dispatch behind
// the bulk focus op so a flow test can assert the ORDERED spec set the
// tiling pass was handed — layout math included — without moving a real
// OS window. Returns a restore for t.Cleanup. Mirrors the focus seam.
func SetTileAgentWindowsForTest(fn func([]session.TileSpec, session.TileOptions)) func() {
	prev := tileAgentWindows
	tileAgentWindows = fn
	return func() { tileAgentWindows = prev }
}

// SetTileSettleWaitForTest no-ops the post-focus settle wait (the poll
// for the focused windows' tmux clients to come up) so a flow test
// doesn't sit at the stability timeout — the TmuxSim answers
// list-clients empty, so no target would ever look attached. Returns a
// restore for t.Cleanup.
func SetTileSettleWaitForTest() func() {
	prev := waitForFocusedWindows
	waitForFocusedWindows = func([]windowTarget) {}
	return func() { waitForFocusedWindows = prev }
}

// SetGitInfoResolverForTest swaps the git/gh resolver behind the
// dashboard's branch-link enrichment with a deterministic fake. The
// fake is handed a (repoDir, branch) pair and returns the repo's
// GitHub base URL, default branch, and PR info (number, URL and
// lower-cased state) — or ok=false to model a non-GitHub repo. Mirrors
// the clcommon.Default / agentd.Spawn / openTerminal seams: the
// subprocess boundary is mocked, the cache + snapshot read path under
// test runs unchanged. Returns a restore closure for t.Cleanup.
func SetGitInfoResolverForTest(fn func(repoDir, branch string) (repoURL, defaultBranch string, prNumber int, prURL, prState string, ok bool)) func() {
	return SetGitInfoResolverWithChecksForTest(
		func(repoDir, branch string) (string, string, int, string, string, string, bool) {
			repoURL, defaultBranch, prNumber, prURL, prState, ok := fn(repoDir, branch)
			return repoURL, defaultBranch, prNumber, prURL, prState, "", ok
		})
}

// SetGitInfoResolverWithChecksForTest is SetGitInfoResolverForTest plus the
// statusCheckRollup array the same `gh pr view` call returns in production.
// It exists so the piggybacked CI-check write — the path that populates every
// badge nobody has hovered — is reachable from a test at all; pass "" for the
// rollup to model a `gh` that reported no checks.
func SetGitInfoResolverWithChecksForTest(fn func(repoDir, branch string) (repoURL, defaultBranch string, prNumber int, prURL, prState, rollupJSON string, ok bool)) func() {
	prev := gitInfoResolver
	gitInfoResolver = func(repoDir, branch string) (repoBranchInfo, bool) {
		repoURL, defaultBranch, prNumber, prURL, prState, rollup, ok := fn(repoDir, branch)
		if !ok {
			return repoBranchInfo{}, false
		}
		var checks *prChecksInfo
		if rollup != "" {
			resolved := parseStatusCheckRollup(json.RawMessage(rollup), time.Now())
			checks = &resolved
		}
		return repoBranchInfo{
			Checks:        checks,
			RepoURL:       repoURL,
			DefaultBranch: defaultBranch,
			Branch:        branch,
			PRNumber:      prNumber,
			PRURL:         prURL,
			PRState:       prState,
		}, true
	}
	return func() { gitInfoResolver = prev }
}

// SetPresentedPRInfoResolverForTest swaps the GitHub PR-by-URL resolver used
// for explicitly presented PRs. The dashboard snapshot still performs the real
// preload/cache/singleflight path; only the `gh pr view <url>` boundary is
// replaced.
func SetPresentedPRInfoResolverForTest(fn func(rawURL string) (number int, resolvedURL, state string, ok bool)) func() {
	return SetPresentedPRInfoWithChecksResolverForTest(
		func(rawURL string) (int, string, string, string, bool) {
			number, resolvedURL, state, ok := fn(rawURL)
			return number, resolvedURL, state, "", ok
		})
}

// SetPresentedPRAccessValidatorForTest swaps the local-repository and remote
// policy proof on the presentation request path.
func SetPresentedPRAccessValidatorForTest(fn func(caller, repoDir, rawURL string) error) func() {
	prev := presentedPRAccessValidator
	presentedPRAccessValidator = func(_ context.Context, caller, repoDir, rawURL string) (string, error) {
		if err := fn(caller, repoDir, rawURL); err != nil {
			return "", err
		}
		return "test-validated-repo", nil
	}
	return func() { presentedPRAccessValidator = prev }
}

func SetPresentedPRRemotePolicyCheckForTest(fn func(rawURL string) error) func() {
	prev := presentedPRRemotePolicyCheck
	presentedPRRemotePolicyCheck = fn
	return func() { presentedPRRemotePolicyCheck = prev }
}

// SetPresentedPRInfoWithChecksResolverForTest is the presented-PR twin of
// SetGitInfoResolverWithChecksForTest: it also supplies the statusCheckRollup
// that rides the same `gh pr view`, so the presented-PR piggyback write is
// reachable from a test.
func SetPresentedPRInfoWithChecksResolverForTest(fn func(rawURL string) (number int, resolvedURL, state, rollupJSON string, ok bool)) func() {
	prev := presentedPRInfoResolver
	presentedPRInfoResolver = func(rawURL string) (presentedPRInfo, bool) {
		number, resolvedURL, state, rollup, ok := fn(rawURL)
		if !ok {
			return presentedPRInfo{}, false
		}
		info := presentedPRInfo{Number: number, URL: resolvedURL, State: state}
		if rollup != "" {
			resolved := parseStatusCheckRollup(json.RawMessage(rollup), time.Now())
			info.Checks = &resolved
		}
		return info, true
	}
	return func() { presentedPRInfoResolver = prev }
}

// ForgetChatPRsAskedForTest has threads ask for their pull requests again at once.
func ForgetChatPRsAskedForTest() {
	chatPRsAsked.Lock()
	defer chatPRsAsked.Unlock()
	chatPRsAsked.at = nil
}

// HoldPresentedPRForTest has it look as if the forge were being asked for it.
func HoldPresentedPRForTest(t *testing.T, url string) {
	key := presentedPRCacheKey(url)
	presentedPRInflight.Store(key, struct{}{})
	t.Cleanup(func() { presentedPRInflight.Delete(key) })
}

// SavePresentedPRTitleForTest stores what was read of an open PR a moment ago.
func SavePresentedPRTitleForTest(url, title string) {
	now := time.Now()
	savePresentedPRCache(presentedPRCacheKey(url), url, presentedPRInfo{Title: title, URL: url, State: "open", FetchedAt: now}, now)
}

// SetBranchPRTitleForTest layers a PR title onto whatever the current
// gitInfoResolver returns, modelling the `title` field the branch lookup's
// `gh pr list` returns in production. Install it after the resolver it wraps.
func SetBranchPRTitleForTest(title func(prURL string) string) func() {
	prev := gitInfoResolver
	gitInfoResolver = func(repoDir, branch string) (repoBranchInfo, bool) {
		info, ok := prev(repoDir, branch)
		if ok && info.PRURL != "" {
			info.PRTitle = title(info.PRURL)
		}
		return info, ok
	}
	return func() { gitInfoResolver = prev }
}

// SetPRDetailsFetcherForTest swaps the `gh pr view --json` boundary behind
// the PR link hover card (GET /api/pr-details). The fake returns raw gh JSON,
// so the production parse/excerpt/cache path stays under test.
func SetPRDetailsFetcherForTest(fn func(rawURL string) (string, bool)) func() {
	prev := prDetailsFetcher
	prDetailsFetcher = fn
	return func() { prDetailsFetcher = prev }
}

// SetPRChecksResolverForTest swaps the `gh pr view --json statusCheckRollup`
// boundary behind the hover-driven CI refresh (GET /api/pr-checks). The fake
// receives the PR URL and returns the raw statusCheckRollup array exactly as
// gh would print it, so the production parse/bucket/cache path stays under
// test. Returns a restore closure for t.Cleanup.
func SetPRChecksResolverForTest(fn func(rawURL string) (rollupJSON string, ok bool)) func() {
	prev := prChecksResolver
	prChecksResolver = func(rawURL string) (prChecksInfo, bool) {
		rollup, ok := fn(rawURL)
		if !ok {
			return prChecksInfo{}, false
		}
		return parseStatusCheckRollup(json.RawMessage(rollup), time.Now()), true
	}
	return func() { prChecksResolver = prev }
}

// SetPRChecksStateResolverForTest also supplies the fresh PR lifecycle state
// returned by the production gh-pr-view resolver.
func SetPRChecksStateResolverForTest(fn func(rawURL string) (rollupJSON, state string, ok bool)) func() {
	prev := prChecksResolver
	prChecksResolver = func(rawURL string) (prChecksInfo, bool) {
		rollup, state, ok := fn(rawURL)
		if !ok {
			return prChecksInfo{}, false
		}
		info := parseStatusCheckRollup(json.RawMessage(rollup), time.Now())
		info.PRState = state
		return info, true
	}
	return func() { prChecksResolver = prev }
}

func ResetTriggerCIWatchStateForTest() {
	triggerCIWatchState.Lock()
	triggerCIWatchState.initialized = false
	triggerCIWatchState.identities = make(map[string]struct{})
	triggerCIWatchState.Unlock()
}

func InitializeTriggerCIWatchStateForTest() { initializeTriggerCIWatchState() }

func StartTriggerRuntimeForTest(stop <-chan struct{}) {
	startTriggerScheduler(stop)
	startTriggerSourcePollers(stop)
}

func SetTriggerIntervalsForTest(tick, ci time.Duration) func() {
	previousTick, previousCI := triggerTickInterval, triggerCIPollInterval
	triggerTickInterval, triggerCIPollInterval = tick, ci
	return func() { triggerTickInterval, triggerCIPollInterval = previousTick, previousCI }
}

// SetRecentlyMergedPRsResolverForTest swaps the single bulk GitHub-search
// boundary behind the daemon-wide presented-PR poller. The fake receives the
// deduped repository list and returns merged PR URLs.
func SetRecentlyMergedPRsResolverForTest(fn func(repos []string, resultLimit int) ([]string, bool)) func() {
	prev := recentlyMergedPRsResolver
	recentlyMergedPRsResolver = func(repos []string, resultLimit int) ([]presentedPRInfo, error) {
		urls, ok := fn(repos, resultLimit)
		if !ok {
			return nil, errors.New("test resolver failure")
		}
		out := make([]presentedPRInfo, 0, len(urls))
		for _, u := range urls {
			out = append(out, presentedPRInfo{URL: u, State: "merged"})
		}
		return out, nil
	}
	return func() { recentlyMergedPRsResolver = prev }
}

// PollRecentlyMergedPRsForTest runs one synchronous daemon-wide merged-PR
// poll, avoiding the production ticker in flow tests.
func PollRecentlyMergedPRsForTest() {
	_, _ = pollRecentlyMergedPRs()
}

// SetAsyncSpawnInlineGraceForTest shrinks the non-blocking spawn's
// conv-id inline grace so a flow test can drive the JOH-205 inc2 pending
// path — a spawn whose conv-id never materialises returns PENDING and
// records a pending_spawns row — without waiting the production multi-second
// grace. Returns a restore closure for t.Cleanup.
func SetAsyncSpawnInlineGraceForTest(d time.Duration) func() {
	prev := asyncSpawnInlineGrace
	asyncSpawnInlineGrace = d
	return func() { asyncSpawnInlineGrace = prev }
}

// SetCodexAsyncSpawnResponseGraceForTest shrinks the seed-needing harness
// response grace separately from the background inline-discovery budget, so a
// flow test can assert that the HTTP response returns Pending quickly while the
// short back-fill still promotes the spawn when its conv-id appears soon after.
func SetCodexAsyncSpawnResponseGraceForTest(d time.Duration) func() {
	prev := codexAsyncSpawnResponseGrace
	codexAsyncSpawnResponseGrace = d
	return func() { codexAsyncSpawnResponseGrace = prev }
}

// SetOpenCodeAsyncSpawnResponseGraceForTest adjusts how long the deferred
// server-authoritative (OpenCode) spawn waits for its background continuation
// before answering with a Pending row. Tests shrink it (with a blocked
// runtime seam) to drive the pending path deterministically, or enlarge it to
// pin the inline fast path regardless of scheduler jitter.
func SetOpenCodeAsyncSpawnResponseGraceForTest(d time.Duration) func() {
	prev := openCodeAsyncSpawnResponseGrace
	openCodeAsyncSpawnResponseGrace = d
	return func() { openCodeAsyncSpawnResponseGrace = prev }
}

// SetBeforeExecuteSpawnForTest installs a one-shot mutation seam after the
// HTTP handler snapshots/resolves profiles but before executeSpawn re-reads
// them. It exists solely for the TCL-308 launched-value echo regression.
func SetBeforeExecuteSpawnForTest(fn func()) func() {
	prev := beforeExecuteSpawnForTest
	beforeExecuteSpawnForTest = fn
	return func() { beforeExecuteSpawnForTest = prev }
}

// SetBeforeSoftExitTargetRevalidateForTest installs a one-shot lifecycle
// pause used to prove predecessor/successor pane-swap safety.
func SetBeforeSoftExitTargetRevalidateForTest(fn func()) func() {
	prev := beforeSoftExitTargetRevalidateForTest
	beforeSoftExitTargetRevalidateForTest = fn
	return func() { beforeSoftExitTargetRevalidateForTest = prev }
}

func StopOneConvWithIntentForTest(convID, action string, relatedEventID ...string) string {
	eventID := ""
	if len(relatedEventID) > 0 {
		eventID = relatedEventID[0]
	}
	return stopOneConvWithIntent(convID, false, action, eventID).Action
}

// SetUnknownIntentCleanupScheduledForTest installs a hook that fires each
// time an observer-window intent cleanup is scheduled (and already tracked
// by WaitForBackgroundForTest).
func SetUnknownIntentCleanupScheduledForTest(fn func()) func() {
	prev := unknownIntentCleanupScheduledForTest
	unknownIntentCleanupScheduledForTest = fn
	return func() { unknownIntentCleanupScheduledForTest = prev }
}

// SetAfterSoftExitTargetSendForTest installs a probe seam after exact-pane
// delivery and before the post-send liveness probe.
func SetAfterSoftExitTargetSendForTest(fn func()) func() {
	prev := afterSoftExitTargetSendForTest
	afterSoftExitTargetSendForTest = fn
	return func() { afterSoftExitTargetSendForTest = prev }
}

// SetAfterResolveCodexFastModeForTest installs a deterministic race hook
// between selector resolution and launch-lock acquisition.
func SetAfterResolveCodexFastModeForTest(fn func()) func() {
	prev := afterResolveCodexFastModeForTest
	afterResolveCodexFastModeForTest = fn
	return func() { afterResolveCodexFastModeForTest = prev }
}

func SetBeforeSoftExitTargetRetryProbeForTest(fn func(int)) func() {
	prev := beforeSoftExitTargetRetryProbeForTest
	beforeSoftExitTargetRetryProbeForTest = fn
	return func() { beforeSoftExitTargetRetryProbeForTest = prev }
}

// RunPendingSpawnSweepForTest runs one pending-spawn sweep synchronously,
// so a flow test can deterministically trigger the back-fill that enrolls a
// pending spawn once its conv-id has materialised — without starting the
// sweeper's goroutine or waiting its interval.
func RunPendingSpawnSweepForTest() { sweepPendingSpawns() }

// SetAwaitCodexAppServerReadyForTest replaces the post-enrollment readiness
// wait. Pending-spawn flow tests use it to exercise durable drive binding
// without standing up a second app-server protocol fixture.
func SetAwaitCodexAppServerReadyForTest(fn func(string) bool) func() {
	previous := awaitCodexAppServerReady
	awaitCodexAppServerReady = fn
	return func() { awaitCodexAppServerReady = previous }
}

func SetAwaitCodexAppServerLaunchReadyForTest(fn func(string, string) bool) func() {
	previous := awaitCodexAppServerLaunchReady
	awaitCodexAppServerLaunchReady = fn
	return func() { awaitCodexAppServerLaunchReady = previous }
}

// SessionReaperHandle wraps a sessionReaper so flow tests can drive
// ticks deterministically without starting its goroutine.
type SessionReaperHandle struct{ r *sessionReaper }

// NewSessionReaperForTest builds a reaper with the grace window set to
// `grace` (pass 0 to disable the fresh-row exemption) and the offline
// notification routed to `onNotify` instead of the OS notifier — so a
// flow test can assert exactly which sessions produced an alive→dead
// transition. onNotify receives the conv-id and the pre-exit status.
func NewSessionReaperForTest(grace time.Duration, onNotify func(convID, prevStatus string)) *SessionReaperHandle {
	r := newSessionReaper()
	r.grace = grace
	r.notify = func(st *session.SessionState, prevStatus string) {
		onNotify(st.ConvID, prevStatus)
	}
	return &SessionReaperHandle{r: r}
}

// Tick runs one reaper sweep and returns the number of sessions reaped.
func (h *SessionReaperHandle) Tick() int { return h.r.tick(time.Now()) }

// TickAt runs one sweep at a caller-controlled time. Background-idle tests use
// it to cross the production stability window without sleeping.
func (h *SessionReaperHandle) TickAt(now time.Time) int { return h.r.tick(now) }

// SetIdleNotify routes daemon-confirmed idle notifications to a test recorder.
func (h *SessionReaperHandle) SetIdleNotify(onNotify func(convID, prevStatus string)) {
	h.r.idleNotify = func(st *session.SessionState, prevStatus string) {
		onNotify(st.ConvID, prevStatus)
	}
}

// SeedPendingApprovalForTest registers a minimal pending approval under
// id so flow tests can drive the dashboard access-request decision endpoint
// against it. The decision channel is buffered, so a POST approve/deny records
// without a blocked reader. Returns a cleanup that removes the entry.
func SeedPendingApprovalForTest(id string) func() {
	return SeedApprovalForTest(id, "self.rename", false)
}

// SeedApprovalForTest is SeedPendingApprovalForTest with control over the
// perm slug and the autoGrantable flag, so a flow test can drive the
// popup's "always" decision path (JOH-367) and assert its server-side
// eligibility gate for both an eligible and an ineligible slug. Returns a
// cleanup that removes the entry.
func SeedApprovalForTest(id, perm string, autoGrantable bool) func() {
	req := &approvalRequest{
		id:            id,
		perm:          perm,
		autoGrantable: autoGrantable,
		decision:      make(chan approvalOutcome, 1),
		extend:        make(chan time.Duration, 1),
		createdAt:     time.Now(),
		timeout:       60 * time.Second,
	}
	approvals.mu.Lock()
	approvals.pending[id] = req
	approvals.mu.Unlock()
	return func() {
		approvals.mu.Lock()
		delete(approvals.pending, id)
		approvals.mu.Unlock()
	}
}

// ResetApprovalsForTest clears the in-memory approval registry so a flow test
// that leaves a pending approval doesn't leak it into another test's snapshot
// (the registry is a package global). Handled history lives in each test's temp
// DB and is isolated there. Called from newFlow.
func ResetApprovalsForTest() {
	approvals.mu.Lock()
	approvals.pending = map[string]*approvalRequest{}
	approvals.mu.Unlock()
}

// SeedApprovalWithWaiterForTest registers a pending approval (perm,
// convID, autoGrantable) AND starts a goroutine that consumes the first
// decision exactly as the production waiter does — through
// applyApprovalOutcome — so the audit + persist side-effects run for real.
// Lets a flow test POST a decision to the dashboard access-request endpoint
// and observe the end-to-end effect (e.g. the persisted override), rather
// than testing the handler and the persist in disconnected halves.
// The returned channel yields the waiter's approved() result once a
// decision lands (or the internal timeout fires); cleanup removes the
// pending entry.
func SeedApprovalWithWaiterForTest(id, perm, convID string, autoGrantable bool) (<-chan bool, func()) {
	return SeedApprovalCallerWithWaiterForTest(id, perm, convID, peerAgentID(convID), autoGrantable)
}

// SeedApprovalCallerWithWaiterForTest is the stable-caller form of
// SeedApprovalWithWaiterForTest. Keeping agentID independent from convID lets
// display-flow tests prove that refreshes never borrow another actor's title.
func SeedApprovalCallerWithWaiterForTest(id, perm, convID, agentID string, autoGrantable bool) (<-chan bool, func()) {
	req := &approvalRequest{
		id:            id,
		perm:          perm,
		convID:        convID,
		agentID:       agentID,
		autoGrantable: autoGrantable,
		decision:      make(chan approvalOutcome, 1),
		extend:        make(chan time.Duration, 1),
		createdAt:     time.Now(),
		timeout:       10 * time.Second,
	}
	approvals.mu.Lock()
	approvals.pending[id] = req
	approvals.mu.Unlock()

	// Mirror realRequestHumanApproval's request-raise side-effect: the
	// agent-attributed approval.request audit row (JOH-392) is written at
	// registration, before any decision, so a flow test observes the same
	// request→decision pair production writes.
	recordApprovalRequest(req)

	done := make(chan bool, 1)
	go func() {
		timer := time.NewTimer(req.timeout)
		defer timer.Stop()
		// Mirror realRequestHumanApproval: run the outcome side-effects, record
		// the resolution into the recent-history ring, and drop the pending
		// entry — so a flow test sees the same pending→handled transition the
		// dashboard snapshot renders in production.
		remove := func() {
			approvals.mu.Lock()
			delete(approvals.pending, id)
			approvals.mu.Unlock()
		}
		select {
		case d := <-req.decision:
			approved := applyApprovalOutcome(req, d)
			approvals.recordResolved(req, outcomeLabel(d))
			remove()
			done <- approved
		case <-timer.C:
			approvals.recordResolved(req, "timed out")
			remove()
			done <- false
		}
	}()
	return done, func() {
		approvals.mu.Lock()
		delete(approvals.pending, id)
		approvals.mu.Unlock()
	}
}

// SetWorktreeFnsForTest swaps the git-worktree seam — directory
// classification + linked-worktree removal — so cleanup flow tests
// can exercise worktree deletion without real git repos on disk.
// Returns a restore func for t.Cleanup.
func SetWorktreeFnsForTest(
	inspect func(dir string) worktree.WorktreeStatus,
	remove func(root string, force bool) (bool, error),
) func() {
	prevInspect := inspectWorktreeFn
	prevRemove := removeWorktreeFn
	inspectWorktreeFn = inspect
	removeWorktreeFn = remove
	return func() {
		inspectWorktreeFn = prevInspect
		removeWorktreeFn = prevRemove
	}
}

// SetRetireWorktreeFnForTest swaps the retire-time worktree+branch
// removal seam (removeWorktreeBranchFn), so retire flow tests can
// exercise worktree+branch cleanup without real git repos. Returns a
// restore func for t.Cleanup.
func SetRetireWorktreeFnForTest(
	remove func(root, branch string, force bool) (bool, bool, error),
) func() {
	prev := removeWorktreeBranchFn
	removeWorktreeBranchFn = remove
	return func() { removeWorktreeBranchFn = prev }
}

// SetRegisteredWorktreeFnForTest swaps the repo-anchored removal seam used
// when Git still lists a worktree whose directory is already missing.
func SetRegisteredWorktreeFnForTest(
	remove func(repoPath, root string, deleteBranch, force bool) (bool, bool, string, error),
) func() {
	prev := removeRegisteredWorktreeFn
	removeRegisteredWorktreeFn = remove
	return func() { removeRegisteredWorktreeFn = prev }
}

// SetRetireWorktreeAtFnForTest swaps the CONDITIONAL retire-time removal
// seam (removeWorktreeAtFn), the one whose branch deletion is a
// compare-and-swap on a proven commit. Returns a restore func for
// t.Cleanup.
func SetRetireWorktreeAtFnForTest(
	remove func(anchorPath, root, branch, expectTip string, force bool) (bool, bool, string, error),
) func() {
	prev := removeWorktreeAtFn
	removeWorktreeAtFn = remove
	return func() { removeWorktreeAtFn = prev }
}

// SetUnmergedCommitsFnForTest swaps the count of commits a retire-time
// branch deletion would lose (unmergedCommitsFn). Returns a restore func
// for t.Cleanup.
func SetUnmergedCommitsFnForTest(count func(dir, branch string) (int, error)) func() {
	prev := unmergedCommitsFn
	unmergedCommitsFn = count
	return func() { unmergedCommitsFn = prev }
}

// SetSweepWorktreeFnsForTest swaps the repo-wide worktree-janitor seams
// — repo listing, repo-root resolution and dirty detection — so the
// worktree-sweep discovery/cleanup flow tests run without real git repos.
// Returns a restore func for t.Cleanup.
func SetSweepWorktreeFnsForTest(
	list func(dir string) ([]worktree.WorktreeInfo, error),
	repoRoot func(path string) (string, error),
	dirty func(dir string) bool,
) func() {
	prevList, prevRoot, prevDirty := listWorktreesInFn, repoRootForPathFn, worktreeDirtyFn
	listWorktreesInFn = list
	repoRootForPathFn = repoRoot
	worktreeDirtyFn = dirty
	return func() {
		listWorktreesInFn, repoRootForPathFn, worktreeDirtyFn = prevList, prevRoot, prevDirty
	}
}

// SetSweepBranchRiskFnForTest swaps the execute-time unpublished-commit check.
func SetSweepBranchRiskFnForTest(risk func(root, path, branch, commit string) string) func() {
	prev := sweepBranchRiskFn
	sweepBranchRiskFn = risk
	return func() { sweepBranchRiskFn = prev }
}

// SetPruneWorktreeFnsForTest swaps the prune dry-run and mutation seams used
// by repo-wide stale-record cleanup. The mutation seam returns stderr even on
// a nil error because real Git may report per-entry failures while exiting 0.
func SetPruneWorktreeFnsForTest(
	preview func(dir string) ([]worktree.PrunableWorktree, error),
	prune func(dir string) (string, error),
) func() {
	prevPreview, prevPrune := prunableWorktreesFn, pruneWorktreesFn
	prunableWorktreesFn, pruneWorktreesFn = preview, prune
	return func() {
		prunableWorktreesFn, pruneWorktreesFn = prevPreview, prevPrune
	}
}

// SetRetireWorktreeGraceForTest shrinks the deferred retire cleanup's
// exit-grace window so a flow test can exercise the grace-timeout branch
// (agent never exits → worktree kept → human notice) without waiting the
// production 60s. Returns a restore func for t.Cleanup.
func SetRetireWorktreeGraceForTest(grace time.Duration) func() {
	prev := retireWorktreeExitGrace
	retireWorktreeExitGrace = grace
	return func() { retireWorktreeExitGrace = prev }
}

// StartConvMonitorForTest starts the live conv_index fsnotify monitor
// against the current test HOME's ~/.claude/projects, with the debounce
// shrunk to `debounce` so a test does not have to wait the production
// convMonitorDebounce for a Write to settle. Registers a t.Cleanup that
// stops the monitor synchronously — closes the stop channel and blocks
// until the event-loop goroutine has fully exited — so no in-flight
// ScanAndUpsertFile can race the next test's db.ResetForTest.
//
// Returns the *convMonitor, which is nil when the watcher could not be
// created (e.g. a sandbox with no inotify); a caller can t.Skip on nil.
func StartConvMonitorForTest(t *testing.T, debounce time.Duration) *convMonitor {
	t.Helper()
	prevDebounce := convMonitorDebounce
	prevFacts := convops.OnTranscriptFactsRecorded
	convMonitorDebounce = debounce
	stop := make(chan struct{})
	m := startConvMonitor(stop)
	t.Cleanup(func() {
		close(stop)
		m.wait()
		convMonitorDebounce = prevDebounce
		convops.OnTranscriptFactsRecorded = prevFacts
	})
	return m
}

// WaitForConvMonitorStartupForTest waits until the monitor's startup scan has
// returned. The scan and live event handling share one goroutine, so this is a
// causal barrier: once it closes, every startup reindex/skip decision is done.
func WaitForConvMonitorStartupForTest(t *testing.T, m *convMonitor) {
	t.Helper()
	if m == nil {
		return
	}
	select {
	case <-m.startupDone:
	case <-m.done:
		t.Fatal("conv monitor stopped before completing its startup scan")
	case <-time.After(10 * time.Second):
		t.Fatal("conv monitor did not complete its startup scan")
	}
}

// StartCodexApprovalMonitorForTest starts the managed-profile approval
// monitor against the current test CODEX_HOME and stops it synchronously.
func StartCodexApprovalMonitorForTest(t *testing.T, debounce time.Duration) *codexApprovalMonitor {
	t.Helper()
	prevDebounce := codexApprovalMonitorDebounce
	codexApprovalMonitorDebounce = debounce
	stop := make(chan struct{})
	m := startCodexApprovalMonitorWithProcessing(stop, make(chan string, 32))
	t.Cleanup(func() {
		close(stop)
		m.wait()
		codexApprovalMonitorDebounce = prevDebounce
	})
	return m
}

// WaitForCodexApprovalProcessingForTest waits until the real fsnotify event for
// path has passed through debounce and reconcile. Tests can then assert a
// negative result without using a short wall-clock observation window.
func WaitForCodexApprovalProcessingForTest(t *testing.T, m *codexApprovalMonitor, path string) {
	t.Helper()
	if m == nil {
		return
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case processed := <-m.processed:
			if processed == path {
				return
			}
		case <-m.done:
			t.Fatalf("Codex approval monitor stopped before processing %s", path)
		case <-timer.C:
			t.Fatalf("Codex approval monitor did not process %s", path)
		}
	}
}

// ResetPerfForTest clears the in-memory poll-timing rings (perf.go) so a
// flow test asserting on /api/perf starts from an empty recorder rather
// than samples recorded by earlier tests in the same process.
func ResetPerfForTest() { perfReset() }

// SetOperatorMessageAttachmentBasesForTest isolates browser attachment staging
// and durable agent-message files for flow tests.
func SetOperatorMessageAttachmentBasesForTest(staging, durable string) func() {
	previousStaging := spawnAttachmentsBase
	previousDurable := operatorMessageAttachmentsBase
	spawnAttachmentsBase = staging
	operatorMessageAttachmentsBase = durable
	return func() {
		spawnAttachmentsBase = previousStaging
		operatorMessageAttachmentsBase = previousDurable
	}
}

// RegisterDaemonStagedAttachmentForTest makes path a file that the dashboard uploaded.
func RegisterDaemonStagedAttachmentForTest(path string) { registerDaemonStagedAttachment(path) }

// SetQueuedSpawnAttachmentBasesForTest isolates browser attachment staging
// and the queued-spawn attachment store for flow tests.
func SetQueuedSpawnAttachmentBasesForTest(staging, queued string) func() {
	previousStaging := spawnAttachmentsBase
	previousQueued := queuedSpawnAttachmentsBase
	spawnAttachmentsBase = staging
	queuedSpawnAttachmentsBase = queued
	return func() {
		spawnAttachmentsBase = previousStaging
		queuedSpawnAttachmentsBase = previousQueued
	}
}

type dashTestHandler struct{ inner http.Handler }

func (h *dashTestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Cookie") == "" {
		r.AddCookie(&http.Cookie{
			Name:  dashboardCookieName,
			Value: dashboardSessionToken,
		})
	}
	if popupBaseURL != "" && r.Header.Get("Origin") == "" {
		r.Header.Set("Origin", popupBaseURL)
	}
	h.inner.ServeHTTP(w, r)
}

// ResetBrokerLimiterForTest clears the process-wide broker rate-limiter
// state, including the memoised enforcement flag. The limiter is
// deliberately global (one daemon, one set of ceilings), so a flow test
// that drives an endpoint hard has to start from a clean slate or it
// inherits whatever the previous test left in the bucket.
func ResetBrokerLimiterForTest() func() {
	defaultBrokerLimiter.mu.Lock()
	defaultBrokerLimiter.buckets = map[string]*brokerBucket{}
	defaultBrokerLimiter.mu.Unlock()
	resetBrokerEnforcementForTest()
	return func() {
		defaultBrokerLimiter.mu.Lock()
		defaultBrokerLimiter.buckets = map[string]*brokerBucket{}
		defaultBrokerLimiter.mu.Unlock()
		resetBrokerEnforcementForTest()
	}
}

// FreezeBrokerLimiterClockForTest stops the broker rate limiter's clock, so
// every request a test makes falls in the same one-second window and a
// ceiling is reached by count, not by how fast the test runs.
func FreezeBrokerLimiterClockForTest() func() {
	frozen := time.Now()
	defaultBrokerLimiter.mu.Lock()
	defaultBrokerLimiter.now = func() time.Time { return frozen }
	defaultBrokerLimiter.mu.Unlock()
	return func() {
		defaultBrokerLimiter.mu.Lock()
		defaultBrokerLimiter.now = nil
		defaultBrokerLimiter.mu.Unlock()
	}
}

// ResetBrokerRefusalsForTest clears the process-wide brokered-refusal
// recorder. It is daemon-wide state (one daemon, one view of the
// condition), so a test that drives a refusal must start clean or it
// inherits the previous test's counts.
func ResetBrokerRefusalsForTest() func() {
	brokerRefusals.resetForTest()
	return func() { brokerRefusals.resetForTest() }
}

// MarkSessionShuttingDownForTest records sessionID as shutting down, as a
// soft exit or a recorded pane exit would. The cleanup forgets every mark.
func MarkSessionShuttingDownForTest(sessionID string) func() {
	markSessionShuttingDown(sessionID)
	return func() {
		sessionShutdowns.Lock()
		sessionShutdowns.at = map[string]time.Time{}
		sessionShutdowns.Unlock()
	}
}

// AgentLaunchClaimsForTest reports how many agent launches are currently
// claimed as in flight — the in-memory set that keeps a materialising agent's
// pane out of the terminal console's plain-session listing. A finished launch
// must leave none: the claim's release is handed from cloneSpawnOnce to its
// caller, so a caller that forgets it strands one here forever.
func AgentLaunchClaimsForTest() int {
	agentLaunchIdentities.Lock()
	defer agentLaunchIdentities.Unlock()
	return len(agentLaunchIdentities.ids)
}

// TUIConsole drives the `agentd serve --tui` terminal console from a flow
// test: it holds the real model, wired to the real in-process API client, and
// applies messages the way the bubbletea runtime would — including running the
// commands an update returns, so a keypress that spawns an agent completes
// before the assertion. The periodic poll command is skipped (a flow test
// refreshes explicitly with Refresh) and Quit is recorded rather than
// executed, since there is no program to stop.
type TUIConsole struct {
	m tuiModel
	// Quit records that the console asked the runtime to exit — the console's
	// way of shutting the daemon down.
	Quit bool
}

// NewTUIConsoleForTest builds the console over the daemon's own /v1 mux.
func NewTUIConsoleForTest() *TUIConsole {
	return &TUIConsole{m: newTUIModel(newInProcessTUIAPI())}
}

// Resize gives the console a terminal size, as the runtime does on startup.
func (c *TUIConsole) Resize(width, height int) {
	c.send(tea.WindowSizeMsg{Width: width, Height: height})
}

// Refresh re-reads the agent + group listings, synchronously.
func (c *TUIConsole) Refresh() {
	c.m.refreshing = true
	c.send(c.m.refreshCmd()())
}

// RefreshUsage re-reads the account's subscription usage readout,
// synchronously. In production that poll rides the periodic tick (on its own
// slower cadence), which a flow test does not run.
func (c *TUIConsole) RefreshUsage() {
	c.m.usageFetching = true
	c.m.lastUsageAttempt = time.Now()
	c.send(c.m.usageCmd()())
}

// Press feeds one keystroke per argument — a single printable character, or
// one of the named keys below — and runs whatever command the console
// returns, so an action key finishes its work before the test looks.
func (c *TUIConsole) Press(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		c.send(tuiKeyForTest(t, key))
	}
}

// Type feeds a string into the focused text field, one character at a time.
// Unlike Press it drops the returned command: a text field's only command is
// the cursor's blink timer, and running those would make a typed word cost a
// second per character.
func (c *TUIConsole) Type(t *testing.T, text string) {
	t.Helper()
	for _, r := range text {
		updated, _ := c.m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		c.m = updated.(tuiModel)
	}
}

// View renders whatever the console is currently showing.
func (c *TUIConsole) View() string {
	return c.m.View().Content
}

func (c *TUIConsole) send(msg tea.Msg) {
	if msg == nil {
		return
	}
	updated, cmd := c.m.Update(msg)
	c.m = updated.(tuiModel)
	c.run(cmd, 0)
}

// run executes a returned command and feeds its message back in, the way the
// runtime's event loop does. Depth-bounded so a refresh-after-spawn chain
// cannot loop forever if a future change makes one self-perpetuating.
func (c *TUIConsole) run(cmd tea.Cmd, depth int) {
	if cmd == nil || depth > 8 {
		return
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, sub := range msg {
			c.run(sub, depth+1)
		}
	case tuiTickMsg:
		// The 2s poll: a flow test drives refreshes itself.
	case tea.QuitMsg:
		c.Quit = true
	default:
		c.send(msg)
	}
}

func tuiKeyForTest(t *testing.T, key string) tea.KeyPressMsg {
	t.Helper()
	switch key {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "delete":
		return tea.KeyPressMsg{Code: tea.KeyDelete}
	}
	runes := []rune(key)
	if len(runes) != 1 {
		t.Fatalf("tuiKeyForTest: %q is not a single key", key)
	}
	return tea.KeyPressMsg{Code: runes[0], Text: key}
}

// SetTUIAttachForTest replaces the console's terminal handover with a
// recorder, so a flow test can assert which tmux session `enter` aims at
// without a tmux server or a real terminal to give away. Returns a restore
// function tests schedule via t.Cleanup.
func SetTUIAttachForTest(fn func(agentName, tmuxSession string, inTmux bool) tea.Cmd) func() {
	prev := tuiAttachToPane
	tuiAttachToPane = fn
	return func() { tuiAttachToPane = prev }
}

// HoldSeanceWorktreeForTest and HeldSeanceWorktreesForTest expose the séance
// worktree claim registry so a flow test can assert the hold is released with
// the séance, and drive concurrent hold/read overlap under -race. Production
// registration happens in handleWhoamiSeanceRun, above the RunSeanceHarness
// seam, so the HTTP path exercises the real thing without these.
func HoldSeanceWorktreeForTest(dir string) func() { return holdSeanceWorktree(dir) }

func HeldSeanceWorktreesForTest() []string { return heldSeanceWorktrees() }

// SetPowerOnOnlineGraceForTest shrinks how long a bulk resume waits for a
// resumed agent to actually appear online. Production keeps the full spawn
// budget so a real harness has time to boot; a flow test that asserts the
// never-came-up path must not sit through it.
func SetPowerOnOnlineGraceForTest(d time.Duration) func() {
	prev := powerOnOnlineGrace
	powerOnOnlineGrace = d
	return func() { powerOnOnlineGrace = prev }
}

// DashboardAssetsVersionForTest exposes the embedded-frontend fingerprint so
// flow tests can assert /api/snapshot surfaces the exact value the served
// page was stamped with.
func DashboardAssetsVersionForTest() string { return dashboardAssetsVersion() }

// SetProcAliveForTest replaces the caller-liveness probe the brokered
// endpoints use to tell a vanished caller from an ancestry mismatch.
// Returns a restore function.
func SetProcAliveForTest(fn func(pid int) bool) func() {
	prev := procAlive
	procAlive = fn
	return func() { procAlive = prev }
}

// RegisterHookAckForTest registers a pending hook acknowledgement bound to
// sessionID and returns its token, so a flow test can drive the brokered
// hook endpoint through its identity checks without hook side effects.
func RegisterHookAckForTest(sessionID string) (string, error) {
	return registerHookAck(sessionID, nil, nil)
}

// DisableBrokerPaneCacheForTest makes the brokered proof always take the
// direct pane probe. Called from TestMain: the existing proof tests pin
// brokerLivePaneProbe to specific answers, and a cache fed by the simulator
// would answer ahead of it. Tests of the cache itself opt back in with
// EnableBrokerPaneCacheForTest.
// DisableFleetMetadataForTest keeps federation runtimes started by tests
// from reading release metadata from the internet.
func DisableFleetMetadataForTest() {
	startFleetMetadata = func(context.Context, *sync.WaitGroup) {}
}

// SetFleetMetadataStartForTest observes the federation runtime starting its
// release metadata loop: fn gets the runtime's context.
func SetFleetMetadataStartForTest(fn func(context.Context)) func() {
	prev := startFleetMetadata
	startFleetMetadata = func(ctx context.Context, _ *sync.WaitGroup) { fn(ctx) }
	return func() { startFleetMetadata = prev }
}

func DisableBrokerPaneCacheForTest() {
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) { return nil, errDisabledForTest }
	resetBrokerPaneCache()
}

// EnableBrokerPaneCacheForTest routes the proof's pane facts through the
// shared cache, read from whatever clcommon.Default answers `list-panes -a`
// with (the simulator, in a flow). Returns a restore function.
func EnableBrokerPaneCacheForTest() func() {
	prev := brokerPaneListFn
	brokerPaneListFn = listBrokerPanes
	resetBrokerPaneCache()
	return func() {
		brokerPaneListFn = prev
		resetBrokerPaneCache()
	}
}

// ResetBrokerPaneCacheForTest drops the cached pane table so the next proof
// re-reads it.
func ResetBrokerPaneCacheForTest() { resetBrokerPaneCache() }

func resetBrokerPaneCache() {
	// A refresh still in flight would publish a table read before the reset.
	waitBackground()
	brokerPaneCache.mu.Lock()
	brokerPaneCache.table, brokerPaneCache.taken = nil, time.Time{}
	brokerPaneCache.mu.Unlock()
}

// BrokerPaneCacheReadsForTest wraps the pane-list read to count how many
// times the cache actually reached tmux. Returns the counter and a restore.
func BrokerPaneCacheReadsForTest() (*int, func()) {
	prev := brokerPaneListFn
	reads := 0
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) {
		reads++
		return prev()
	}
	return &reads, func() { brokerPaneListFn = prev }
}

var errDisabledForTest = errors.New("disabled for test")

// ResetFederationForTest stops any running federation runtime and drops the
// cached instance identity, so the next scenario's HOME gets a fresh key.
func ResetFederationForTest() {
	stopFederation()
	fedIdentityMu.Lock()
	fedIdentity = nil
	fedIdentityMu.Unlock()
}

// FederationInstanceIDForTest returns this daemon's federation instance id.
func FederationInstanceIDForTest() string {
	id, err := federationIdentity()
	if err != nil {
		panic(err)
	}
	return id.ID()
}

// HoldFederationOutboxForTest runs fn while no outbox pass can run: it holds
// the lock flushOutbox takes for its whole pass. A fixture that seeds an
// outbox row and then settles it does both inside fn, so the loop never sees
// the row in between (a placeholder's junk sealed bytes would otherwise get it
// refused as corrupt first, and the settle would then match nothing).
func HoldFederationOutboxForTest(fn func()) {
	rt := currentFederation()
	if rt == nil {
		fn()
		return
	}
	rt.outboxMu.Lock()
	defer rt.outboxMu.Unlock()
	fn()
}

// FlushFederationOutboxForTest runs one outbox pass now.
func FlushFederationOutboxForTest() {
	if rt := currentFederation(); rt != nil {
		rt.flushOutbox(context.Background())
	}
}

// StartFederationAwayApprovalForTest exercises the production waiter, including
// its original deadline, forwarding and consumption-time authority checks.
func StartFederationAwayApprovalForTest(id, conv string, timeout time.Duration) (<-chan bool, func()) {
	req := &approvalRequest{id: id, perm: "self.rename", convID: conv, agentID: peerAgentID(conv), convTitle: "away requester", method: http.MethodPost, path: "/v1/agent/rename", decision: make(chan approvalOutcome, 1), extend: make(chan time.Duration, 1), createdAt: time.Now(), timeout: timeout}
	done := make(chan bool, 1)
	finished := make(chan struct{})
	go func() { defer close(finished); done <- realRequestHumanApproval(req, "") }()
	return done, func() {
		select {
		case req.decision <- outcomeDeny:
		default:
		}
		<-finished
	}
}

// RefreshHostMetricsForTest runs the production sampler against the real host
// and the flow's normal tmux subprocess simulator and SQLite state.
func RefreshHostMetricsForTest() { refreshHostMetrics() }

// SetCatalogBuiltHookForTest runs fn after each federation catalog is built
// and before it is sent, while that peer's catalog lock is held.
func SetCatalogBuiltHookForTest(fn func(*proto.CatalogPayload)) func() {
	catalogBuiltHook.Lock()
	old := catalogBuiltHook.fn
	catalogBuiltHook.fn = fn
	catalogBuiltHook.Unlock()
	return func() { catalogBuiltHook.Lock(); catalogBuiltHook.fn = old; catalogBuiltHook.Unlock() }
}

// SetControlSendHookForTest runs fn at the start of each federation control
// send, on the goroutine that sends.
func SetControlSendHookForTest(fn func(kind string)) func() {
	old := controlSendHook.Swap(&fn)
	return func() { controlSendHook.Store(old) }
}

// HoldPendingApprovalsForTest holds the lock of the pending approvals.
func HoldPendingApprovalsForTest() (release func()) {
	approvals.mu.Lock()
	return approvals.mu.Unlock
}

// HoldFederationLifecycleForTest keeps federation from starting or stopping.
func HoldFederationLifecycleForTest() (release func()) {
	fedLifecycleMu.Lock()
	return fedLifecycleMu.Unlock
}

// SetStatusGatherHookForTest blocks/counts the common production gather.
func SetStatusGatherHookForTest(fn func()) func() {
	statusHook.Lock()
	old := statusHook.fn
	statusHook.fn = fn
	statusHook.Unlock()
	return func() { statusHook.Lock(); statusHook.fn = old; statusHook.Unlock() }
}

// SetPeerStatusGatherHookForTest counts only gathers initiated by peer polling,
// separately from local/background consumers sharing the receiving process.
func SetPeerStatusGatherHookForTest(fn func()) func() {
	statusHook.Lock()
	old := statusHook.peerFn
	statusHook.peerFn = fn
	statusHook.Unlock()
	return func() { statusHook.Lock(); statusHook.peerFn = old; statusHook.Unlock() }
}

// SetPeerStatusCacheTTLForTest pins how long peer polls share one gather.
func SetPeerStatusCacheTTLForTest(ttl time.Duration) func() {
	old := peerStatusCacheTTL.Swap(int64(ttl))
	return func() { peerStatusCacheTTL.Store(old) }
}

func ResetStatusSnapshotForTest() {
	peerStatusCache.mu.Lock()
	peerStatusCache.value = nil
	peerStatusCache.mu.Unlock()
	sharedStatusCache.mu.Lock()
	sharedStatusCache.value = nil
	sharedStatusCache.mu.Unlock()
}
func FederationCatalogForStatusTest(peer string) (*proto.CatalogPayload, error) {
	return buildFederationCatalog(peer)
}

// AuthoredOpenPRForTest is one fake pull request for SeedAuthoredOpenPRsForTest.
type AuthoredOpenPRForTest struct {
	Number                  int
	Title                   string
	Draft                   bool
	Passed, Pending, Failed int
}

// SeedAuthoredOpenPRsForTest runs one footer "Open PRs" poll against a canned
// GitHub answer, so the dashboard's open-PR indicator and popover render from
// the same cache production fills. The returned closure clears the active
// login the poll published (a package global).
func SeedAuthoredOpenPRsForTest(login, repoURL string, prs []AuthoredOpenPRForTest) (func(), error) {
	items := make([]dashboardAuthoredOpenPR, 0, len(prs))
	repo := strings.TrimPrefix(repoURL, "https://github.com/")
	for _, pr := range prs {
		sum := prChecksSummary{
			Total: pr.Passed + pr.Pending + pr.Failed, Passed: pr.Passed, Pending: pr.Pending, Failed: pr.Failed,
			State: "passing",
		}
		switch {
		case pr.Failed > 0:
			sum.State = "failing"
		case pr.Pending > 0:
			sum.State = "pending"
		}
		items = append(items, dashboardAuthoredOpenPR{
			Number: pr.Number, URL: repoURL + "/pull/" + strconv.Itoa(pr.Number), Title: pr.Title,
			Repository: repo, Draft: pr.Draft, Checks: &sum,
		})
	}
	prev := authoredOpenPRResolver
	authoredOpenPRResolver = func() (dashboardAuthoredOpenPRs, error) {
		return dashboardAuthoredOpenPRs{Login: login, Total: len(items), Items: items}, nil
	}
	defer func() { authoredOpenPRResolver = prev }()
	return func() { setAuthoredOpenPRActiveLogin("") }, pollAuthoredOpenPRs()
}

// SetTrackedPRSourcesForTest swaps every GitHub seam behind the footer's
// colleague tabs: the active gh identity, the add-time user lookup, and the
// per-author GraphQL search, which receives the real argv and returns a canned
// response for the production decoder.
func SetTrackedPRSourcesForTest(self string, exists func(login string) bool, search func(args []string) ([]byte, error)) func() {
	prevConfigured, prevEnv := githubConfiguredLoginResolver, githubEnvironmentTokenPresent
	prevLookup, prevSearch := trackedPRUserLookup, trackedPRGraphQL
	githubConfiguredLoginResolver = func() (string, bool) { return self, true }
	githubEnvironmentTokenPresent = func() bool { return false }
	trackedPRUserLookup = func(login string) (bool, bool) { return exists(login), true }
	trackedPRGraphQL = search
	setAuthoredOpenPRActiveLogin(self)
	trackedPRReviewsFetchedAt.Store(0)
	return func() {
		githubConfiguredLoginResolver, githubEnvironmentTokenPresent = prevConfigured, prevEnv
		trackedPRUserLookup, trackedPRGraphQL = prevLookup, prevSearch
		trackedPRSlowAuthors.Lock()
		clear(trackedPRSlowAuthors.byLogin)
		trackedPRSlowAuthors.Unlock()
		setAuthoredOpenPRActiveLogin("")
		githubLoginCache.Lock()
		githubLoginCache.login = ""
		githubLoginCache.Unlock()
	}
}

// PollTrackedPRAuthorsForTest runs one colleague-tabs poll synchronously.
// Requests are not staggered.
func PollTrackedPRAuthorsForTest() error {
	_, _, err := pollTrackedPRAuthors(0, nil)
	return err
}

// RecheckFederationRouteAuthorityForTest runs the periodic watcher's authority
// check immediately, so revocation flows need not race its five-second ticker.
// Teardown still runs asynchronously through the production broker read loop.
func RecheckFederationRouteAuthorityForTest() {
	rt := currentFederation()
	if rt == nil {
		return
	}
	rt.mu.Lock()
	var ends []*fedRouteEnd
	for _, e := range rt.routesLocked().proxies {
		ends = append(ends, e)
	}
	for _, e := range rt.routesLocked().mirrors {
		ends = append(ends, e)
	}
	rt.mu.Unlock()
	for _, e := range ends {
		e.recheckAuthority()
	}
}

// RefreshFederationCatalogsForTest runs the production periodic refresh without
// waiting for its two-minute clock.
func RefreshFederationCatalogsForTest() {
	if rt := currentFederation(); rt != nil {
		rt.broadcastCatalogs()
	}
}

// ResetBoardUpdatesForTest gives the test a fresh drawing-board-update state
// (nothing checked, nothing announced) and restores the previous one.
func ResetBoardUpdatesForTest(notesPath string) func() {
	prev, prevPath := boardUpdates, boardUpdateNotesPath
	boardUpdates = &boardUpdateState{}
	boardUpdateNotesPath = func() string { return notesPath }
	return func() { boardUpdates, boardUpdateNotesPath = prev, prevPath }
}

// RestartBoardUpdatesForTest forgets the in-memory state, as a daemon
// restart does, keeping the notes file.
func RestartBoardUpdatesForTest() { boardUpdates = &boardUpdateState{} }

// ExpireBoardUpdatesForTest makes the next drawing-board-update read scan again.
func ExpireBoardUpdatesForTest() { boardUpdates.expire() }

// Source fixture uses the real managed-server launch on its seeded native ID;
// the OpenCode executable is the external subprocess simulator on PATH.
func StartHistoryOpenCodeRuntimeForTest(label, cwd, id string) error {
	_, err := startOpenCodeRuntimeForSpawn(label, cwd, "traveller", id, `[]`, "off", nil, "")
	return err
}
func StopHistoryOpenCodeRuntimeForTest(label string) { _ = stopOpenCodeRuntime(label) }

// Exercise the destructive lifecycle observers against a dormant home record.
// The AWB monitor's guard runs before any subprocess or tracker request.
func RunAwayLifecycleObserversForTest(conv string) bool {
	cleanupRetiredCodexNativeProfiles(conv)
	cleanupAgentDirectoriesAfterRetire(conv, false)
	id, _ := db.AgentIDForConv(conv)
	return !(awbReadyWorker{}).cleanupAfterClose(context.Background(), &db.AWBReadyDispatch{AgentID: id}, awbReadyPRState{})
}

// SweepPendingMorphsForTest runs one synchronous pass of the pending-morph
// idle watcher.
func SweepPendingMorphsForTest() { sweepPendingMorphs(true) }

// SetFederationReconnectBackoffForTest must be called before starting federation,
// and restored after stopping it. It preserves all production callbacks.
func SetFederationReconnectBackoffForTest(backoff time.Duration) func() {
	previous := newFederationClient
	newFederationClient = func(opts client.Options) (*client.Client, error) { opts.MaxBackoff = backoff; return previous(opts) }
	return func() { newFederationClient = previous }
}

// SetPaneInputWaitForTest exposes the retry boundary without real sleeps.
func SetPaneInputWaitForTest(wait func()) func() {
	old := waitPaneInputRetry
	waitPaneInputRetry = wait
	return func() { waitPaneInputRetry = old }
}

// RunSpawnPostInitForTest exercises the production asynchronous title path.
func RunSpawnPostInitForTest(convID, name string) {
	runSpawnPostInit(convID, name, "", "", "", 0, false, "", "", "", "", true)
}

// SetFederationPollIntervalForTest changes only polling cadence. Call before
// starting runtimes, and restore after stopping them; deadlines stay unchanged.
func SetFederationPollIntervalForTest(interval time.Duration) func() {
	oldOutbox, oldSessions, oldCompletion := fedOutboxTick, fedSessionsTick, fedCompletionTick
	fedOutboxTick, fedSessionsTick, fedCompletionTick = interval, interval, interval
	return func() { fedOutboxTick, fedSessionsTick, fedCompletionTick = oldOutbox, oldSessions, oldCompletion }
}

// SetProcessProgramLayerWrapForTest replaces only the rendering of tclaude's
// own sandbox around a scoped program step. Scope resolution, recording, and
// the program's execution stay on the production path.
func SetProcessProgramLayerWrapForTest(fn func(cwd string, snapshot *sandboxpolicy.Snapshot, argv []string) ([]string, error)) func() {
	previous := processProgramLayerWrap
	processProgramLayerWrap = fn
	return func() { processProgramLayerWrap = previous }
}

// JoinCodeForTest builds a join code as an admin node's invites.create does.
func JoinCodeForTest(hubURL, caFile, invite, space string, expires time.Time) (string, error) {
	return joinCodeFor(hubURL, caFile, invite, space, expires)
}

// SetProfileStoreDirForTest points the daemon profile capture store at dir.
func SetProfileStoreDirForTest(dir string) func() {
	prev := profileStoreDir
	profileStoreDir = func() string { return dir }
	return func() { profileStoreDir = prev }
}

// TermSessionNameForGroupForTest exposes termSessionNameForGroup: an agent's
// shell opened from a group's roster.
func TermSessionNameForGroupForTest(convID, which, group string) string {
	return termSessionNameForGroup(convID, which, group)
}

// TermSessionNameForTest exposes the per-agent web shell's tmux session name.
func TermSessionNameForTest(convID, which string) string {
	return termSessionName(convID, which)
}

// ForgetClaudeSubscriptionsForTest drops every in-memory Claude subscription
// token, as a daemon restart does; the agents' markers stay.
func ForgetClaudeSubscriptionsForTest() {
	claudeSubscriptions.Lock()
	claudeSubscriptions.agents = map[string]claudeSubscriptionHandoff{}
	claudeSubscriptions.armed = map[string]bool{}
	claudeSubscriptions.Unlock()
}

// PollUsageRulesForTest runs one usage-rule evaluation, as the usage poller
// tick does (legacy spend-limit conversion first).
func PollUsageRulesForTest(now time.Time) {
	migrateLegacySpendLimits(now)
	pollUsageRules(now)
}

// PollUsageFleetForTest runs one fleet usage-limit evaluation, as the fleet
// poller tick does, with fresh local totals.
func PollUsageFleetForTest(now time.Time) {
	resetUsageTotalsCache()
	pollUsageFleet(now)
}

// SetUsageFleetExchangeForTest replaces the peer-view exchange fleet limits
// use to read members and send them enforcement; it also clears the fleet
// state. It returns a restore func.
func SetUsageFleetExchangeForTest(fn func(peer, method, uri string, body []byte) (int, []byte, error)) func() {
	prev := usageFleetExchange
	usageFleetExchange = func(_ context.Context, p *db.FederationPeer, method, uri string, body []byte) (int, []byte, error) {
		return fn(p.InstanceID, method, uri, body)
	}
	resetUsageFleetForTest()
	return func() { usageFleetExchange = prev; resetUsageFleetForTest() }
}

// SetUsageRulesLiveSessionsForTest replaces the live tmux session listing
// usage rules act on. It returns a restore func.
func SetUsageRulesLiveSessionsForTest(fn func() (map[string]struct{}, error)) func() {
	prev := usageRulesLiveSessions
	usageRulesLiveSessions = fn
	return func() { usageRulesLiveSessions = prev }
}

// HoldsPermissionForTest is the context-free check triggers and listings use.
func HoldsPermissionForTest(convID, slug string) bool { return holdsPermission(convID, slug) }

// HoldsGroupBoundPermissionForTest is the group-bound verdict a route gate
// reads: whether convID holds slug through groupID itself, not through any
// other group it belongs to.
func HoldsGroupBoundPermissionForTest(convID, slug string, groupID int64) (bool, error) {
	r, err := http.NewRequest(http.MethodGet, "/", nil)
	if err != nil {
		return false, err
	}
	verdict, err := resolveGroupBoundPermissionVerdictForRequest(r, convID, slug, groupID)
	return verdict.Resolution == permAllow, err
}

// SudoCountabilityForTest maps every registered slug to why it takes no use limit.
func SudoCountabilityForTest() map[string]string {
	out := map[string]string{}
	for _, slug := range knownSlugs() {
		out[slug] = sudoUseLimitRefusal(slug)
	}
	return out
}

// IsCountableForTest reports what the registry tells the editor.
func IsCountableForTest(slug string) bool {
	for _, p := range permissionRegistry {
		if p.Slug == slug {
			return p.Countable
		}
	}
	return false
}

// SweepCopilotUsageForTest runs one tick of the daemon's Copilot poller.
func SweepCopilotUsageForTest() { sweepCopilotUsage(context.Background()) }

// SetCopilotContextRefreshIntervalForTest replaces the per-session refresh
// throttle (0 lets every sweep re-read the log) and returns its restore.
func SetCopilotContextRefreshIntervalForTest(d time.Duration) func() {
	copilotContextRefreshMu.Lock()
	defer copilotContextRefreshMu.Unlock()
	old := copilotContextRefreshInterval
	copilotContextRefreshInterval = d
	return func() {
		copilotContextRefreshMu.Lock()
		defer copilotContextRefreshMu.Unlock()
		copilotContextRefreshInterval = old
	}
}

// ReconcileStewardAccessForTest runs what a daemon start runs.
func ReconcileStewardAccessForTest() {
	cfg, _ := clconfig.Load()
	reconcileStewardAccess(cfg)
	knowledgeStartup.Wait()
}

// MigrateStewardDefaultPermissionsForTest runs the daemon start's migration.
func MigrateStewardDefaultPermissionsForTest() {
	cfg, _ := clconfig.Load()
	migrateStewardDefaultPermissions(cfg)
}

// AddStewardBaseSlugForTest stands in for a release adding a slug to the base set.
func AddStewardBaseSlugForTest(slug string) func() {
	before := stewardBaseSlugs
	stewardBaseSlugs = append(slices.Clone(before), slug)
	return func() { stewardBaseSlugs = before }
}

// SetOperatorMessageAttachmentsBaseForTest repoints durable message attachments
// and returns the restore.
func SetOperatorMessageAttachmentsBaseForTest(dir string) func() {
	previous := operatorMessageAttachmentsBase
	operatorMessageAttachmentsBase = dir
	return func() { operatorMessageAttachmentsBase = previous }
}

// SetLegacyMessageAttachmentsBaseForTest repoints the old attachment tree and
// returns the restore.
func SetLegacyMessageAttachmentsBaseForTest(dir string) func() {
	previous := legacyMessageAttachmentsBase
	legacyMessageAttachmentsBase = dir
	return func() { legacyMessageAttachmentsBase = previous }
}

func MigrateLegacyMessageAttachmentsForTest() { migrateLegacyMessageAttachments() }

// SetAttachmentLimitsForTest limits the bytes of stored files, and returns the
// restore.
func SetAttachmentLimitsForTest(perAgent, total int64) func() {
	previous := humanMessageAttachmentLimits
	humanMessageAttachmentLimits[attachmentBytesPerAgent] = perAgent
	humanMessageAttachmentLimits[attachmentBytesTotal] = total
	return func() { humanMessageAttachmentLimits = previous }
}

func ReconcileMessageAttachmentsForTest() { reconcileAgentMessageAttachments() }

func MessageAttachmentsBaseForTest() string { return operatorMessageAttachmentsBase }

// CapturedApproval is what a stubbed popup showed the human.
type CapturedApproval struct{ Label, Body string }

// StubCapturingApprovalForTest answers popups with decision and records what
// each one showed. Returns the records and a restore function.
func StubCapturingApprovalForTest(decision bool) (*[]CapturedApproval, func()) {
	prev := RequestHumanApprovalImpl
	captured := &[]CapturedApproval{}
	RequestHumanApprovalImpl = func(req *approvalRequest, _ string) bool {
		*captured = append(*captured, CapturedApproval{Label: req.bodyLabel, Body: req.bodyPreview})
		return decision
	}
	return captured, func() { RequestHumanApprovalImpl = prev }
}

// StubApprovalFuncForTest has decide answer each ask-human request by what it shows.
func StubApprovalFuncForTest(decide func(body string) bool) (restore func()) {
	prev := RequestHumanApprovalImpl
	RequestHumanApprovalImpl = func(req *approvalRequest, _ string) bool { return decide(req.bodyPreview) }
	return func() { RequestHumanApprovalImpl = prev }
}

// StubWaitingApprovalForTest makes each ask-human request wait until the
// returned answer func is called, as a real popup waits for the human. raised
// receives one value per request that reached the popup.
func StubWaitingApprovalForTest() (raised <-chan struct{}, answer func(), restore func()) {
	prev := RequestHumanApprovalImpl
	reached := make(chan struct{}, maxPendingApprovals*2)
	answered := make(chan struct{})
	RequestHumanApprovalImpl = func(*approvalRequest, string) bool {
		reached <- struct{}{}
		<-answered
		return true
	}
	return reached, func() { close(answered) }, func() { RequestHumanApprovalImpl = prev }
}

// SetApprovalHeldBytesForTest lowers the limits on bytes held for waiting
// requests to n, with no free allowance.
func SetApprovalHeldBytesForTest(n int64) (restore func()) {
	total, perCaller, free := maxApprovalHeldBytes, maxApprovalHeldBytesPerCaller, approvalBodyFreeBytes
	maxApprovalHeldBytes, maxApprovalHeldBytesPerCaller, approvalBodyFreeBytes = n, n, 0
	return func() {
		maxApprovalHeldBytes, maxApprovalHeldBytesPerCaller, approvalBodyFreeBytes = total, perCaller, free
	}
}

// AsExternalStewardPeer attaches the peer a verified external steward
// credential produces.
func AsExternalStewardPeer(r *http.Request, convID string) *http.Request {
	p := &peer{PID: 1, HasClaudeAncestor: true, ConvID: convID, ExternalSteward: true}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// FleetIdleLongerForTest is the fleet brief's attention kind for a long idle.
const FleetIdleLongerForTest = fleetIdleLonger

// ExternalStewardRefusesForTest reports whether slug is on the never-list.
func ExternalStewardRefusesForTest(slug string) bool { return externalStewardRefuses(slug) }

// SetExternalDaemonPIDForTest changes which pid counts as the daemon in the
// external steward's managed check, returning the restore function.
func SetExternalDaemonPIDForTest(pid int) func() {
	prev := externalDaemonPID
	externalDaemonPID = func() int { return pid }
	return func() { externalDaemonPID = prev }
}

// SetExternalCallerManagedForTest says whether the socket peer counts as a
// tclaude-managed agent.
func SetExternalCallerManagedForTest(managed bool) (restore func()) {
	old := externalCallerManaged
	externalCallerManaged = func(int, string) bool { return managed }
	return func() { externalCallerManaged = old }
}

// ExternalCallerManagedForTest runs the production managed-caller check.
func ExternalCallerManagedForTest(pid int, claimedID string) bool {
	return externalCallerManaged(pid, claimedID)
}

// ExternalStewardNeverForTest lists the slugs the ceiling refuses.
func ExternalStewardNeverForTest() []string { return slices.Clone(externalStewardNever) }

// RegularAgentMessageQueueLimitForTest is the regular-message backlog cap.
const RegularAgentMessageQueueLimitForTest = regularAgentMessageQueueLimit

// DaemonSocketClientForTest serves the production identity middleware and mux
// on a real Unix socket in the test's temp dir, and returns a client for it. It
// never touches the operator's daemon.
func DaemonSocketClientForTest(t *testing.T) *http.Client {
	t.Helper()
	return identitySocketClientForTest(t, buildMux())
}

// CapturingSocketClientForTest is DaemonSocketClientForTest with h behind the
// identity middleware instead of the mux, to see what a handler is given.
func CapturingSocketClientForTest(t *testing.T, h http.Handler) *http.Client {
	t.Helper()
	return identitySocketClientForTest(t, h)
}

func identitySocketClientForTest(t *testing.T, h http.Handler) *http.Client {
	t.Helper()
	// Not t.TempDir: its path holds the test name and can outgrow sun_path.
	dir, err := os.MkdirTemp("", "es")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "d.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{
		Handler: withIdentity(h), ReadHeaderTimeout: time.Second,
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			if unixConn, ok := conn.(*net.UnixConn); ok {
				return context.WithValue(ctx, unixConnKey{}, unixConn)
			}
			return ctx
		},
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
}

// ExternalStewardChildDeniesForTest is what a principal's child is denied at birth.
func ExternalStewardChildDeniesForTest() []string { return externalStewardChildDenies() }

// ExecuteSpawnAsForTest runs executeSpawn without handleGroupSpawn's gate, the way
// any other caller of it would, and returns the refusal's kind.
func ExecuteSpawnAsForTest(group, spawnedByConv string) string {
	g, err := db.GetAgentGroupByName(group)
	if err != nil || g == nil {
		return "no group"
	}
	if _, failure := executeSpawn(g, spawnParams{SpawnedByConv: spawnedByConv}); failure != nil {
		return failure.Kind
	}
	return ""
}

// HoldExternalStewardSpawnForTest stands in for a spawn on its way, which no
// conversation or pending row shows yet. The returned function ends it.
func HoldExternalStewardSpawnForTest(agentID string) func() {
	externalStewardSpawning.Lock()
	defer externalStewardSpawning.Unlock()
	externalStewardSpawning.active[agentID]++
	return func() {
		externalStewardSpawning.Lock()
		defer externalStewardSpawning.Unlock()
		delete(externalStewardSpawning.active, agentID)
	}
}

// ExternalStewardSpawningForTest counts the holds left under the cap.
func ExternalStewardSpawningForTest(agentID string) int {
	externalStewardSpawning.Lock()
	defer externalStewardSpawning.Unlock()
	return externalStewardSpawning.active[agentID]
}

// PlacementSpawnAllowedForTest reports whether conv may place a spawn at a peer.
func PlacementSpawnAllowedForTest(r *http.Request, conv, peer, group string) bool {
	return placementSpawnAllowed(r, conv, peer, group)
}

// NotifyExternalStewardExpiriesForTest runs one pass of the expiry watch.
func NotifyExternalStewardExpiriesForTest(now time.Time) {
	notifyExternalStewardExpiries(now)
}

// RunSpawnQueueForTest runs one capacity-queue pass, as the daemon's ticker would.
func RunSpawnQueueForTest() { runSpawnQueue() }

// ReconcileSpawnQueueAtForTest settles launching entries, as daemon start does, at the time now.
func ReconcileSpawnQueueAtForTest(now time.Time) { reconcileSpawnQueue(now) }

// SetCapacityResourcesForTest replaces the free RAM/disk probe: ramMB of free
// RAM (negative: reading unavailable) and diskMB free on every directory.
func SetCapacityResourcesForTest(ramMB, diskMB int64) func() {
	return SetCapacityDiskForTest(ramMB, func(string) int64 { return diskMB })
}

// SetCapacityDiskForTest is SetCapacityResourcesForTest with the free disk
// chosen per probed directory.
func SetCapacityDiskForTest(ramMB int64, diskMB func(dir string) int64) func() {
	prev := capacityProbe
	capacityProbe = func(dirs []string) capacityResources {
		out := capacityResources{RAMError: "RAM: unavailable in test"}
		if ramMB >= 0 {
			v := uint64(ramMB) << 20
			out.RAMAvailable = &v
		}
		for _, d := range dirs {
			out.Disks = append(out.Disks, hostmetrics.Disk{Path: hostmetrics.Path{Kind: "capacity", Path: d},
				TotalBytes: 1 << 40, AvailableBytes: uint64(diskMB(d)) << 20})
		}
		return out
	}
	return func() { capacityProbe = prev }
}

// PollAuthoredOpenMRsForTest runs one Open MRs poll synchronously, against
// whatever GitLab transport the test installed.
func PollAuthoredOpenMRsForTest() (time.Duration, error) {
	return pollAuthoredOpenMRs(context.Background())
}

// ResetAuthoredOpenMRsForTest forgets the Open MRs poller's last result.
func ResetAuthoredOpenMRsForTest() { resetAuthoredOpenMRs("") }

// ResetGitLabReviewStatesForTest forgets which GitLab instances lack reviewer
// states, the recently closed query's fields or the diffstat, so one test's
// old instance does not carry into the next.
func ResetGitLabReviewStatesForTest() {
	glReviewStatesMissing.Clear()
	glRecentMRsMissing.Clear()
	glDiffStatsMissing.Clear()
}

// SetCreatedPRRecorderForTest swaps how `pr create` and `mr create` record a
// created pull or merge request for the dashboard, so a test can make that
// record fail.
func SetCreatedPRRecorderForTest(fn func(agentID, prURL, summary, state, branch string, draft bool, repoRoot string) (db.AgentPR, error)) func() {
	prev := recordCreatedPR
	recordCreatedPR = fn
	return func() { recordCreatedPR = prev }
}

// ApprovalPopupFields is the set-once part of an approval popup request, as a
// gate site built it.
type ApprovalPopupFields struct {
	Perm, ConvID, ConvTitle, Method, Path, RawQuery string
	BodyPreview, BodyLabel                          string
	TargetGroup, TargetConvID, TargetConvTitle      string
	AutoGrantable                                   bool
	ScopeJSON, ScopeDisplay                         string
	Timeout                                         time.Duration
	HasChannels                                     bool
}

// CaptureApprovalPopupForTest swaps the popup for a stub that records each request
// it is shown and answers decision.
func CaptureApprovalPopupForTest(decision bool) (func() []ApprovalPopupFields, func()) {
	var mu sync.Mutex
	var got []ApprovalPopupFields
	prev := RequestHumanApprovalImpl
	RequestHumanApprovalImpl = func(req *approvalRequest, _ string) bool {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, ApprovalPopupFields{
			Perm: req.perm, ConvID: req.convID, ConvTitle: req.convTitle, Method: req.method,
			Path: req.path, RawQuery: req.rawQuery, BodyPreview: req.bodyPreview, BodyLabel: req.bodyLabel,
			TargetGroup: req.targetGroup, TargetConvID: req.targetConvID, TargetConvTitle: req.targetConvTitle,
			AutoGrantable: req.autoGrantable, ScopeJSON: req.scopeJSON, ScopeDisplay: req.scopeDisplay,
			Timeout:     req.timeout,
			HasChannels: req.decision != nil && cap(req.decision) == 1 && req.extend != nil && cap(req.extend) == 1 && !req.createdAt.IsZero() && req.id != "",
		})
		return decision
	}
	return func() []ApprovalPopupFields {
			mu.Lock()
			defer mu.Unlock()
			return append([]ApprovalPopupFields(nil), got...)
		}, func() {
			RequestHumanApprovalImpl = prev
		}
}

// ResetAgentPeerViewLimitsForTest forgets every agent's peer view attempts.
func ResetAgentPeerViewLimitsForTest() {
	agentPeerViewLimits.mu.Lock()
	defer agentPeerViewLimits.mu.Unlock()
	agentPeerViewLimits.attempts, agentPeerViewLimits.inFlight = map[string][]time.Time{}, map[string]int{}
}

// SetAgentPeerViewClockForTest replaces the agent peer view limiter's clock.
func SetAgentPeerViewClockForTest(now func() time.Time) func() {
	prev := agentPeerViewNow
	agentPeerViewNow = now
	return func() { agentPeerViewNow = prev }
}

// PeerCeilingCoversForTest is peerCeilingCovers with a scope given by
// dimension name.
func PeerCeilingCoversForTest(peer, slug string, scope map[string][]string) error {
	s := PermissionScope{}
	for dim, values := range scope {
		s[ScopeDim(dim)] = values
	}
	return peerCeilingCovers(peer, slug, s)
}

// PeerCeilingSlugsForTest lists the slugs a peer may confer.
func PeerCeilingSlugsForTest() []string {
	var out []string
	for slug := range peerCeilingSlugs {
		out = append(out, slug)
	}
	return out
}

// SeedPRCachesForTest writes what the agent rows' forge reads would have
// cached for a pull request: its state and title, a CI summary of passed of
// total checks, and its review decision.
func SeedPRCachesForTest(rawURL, state, title string, passed, total int, decision string) {
	now := time.Now()
	savePresentedPRCache(presentedPRCacheKey(rawURL), rawURL, presentedPRInfo{URL: rawURL, State: state, Title: title,
		FetchedAt: now, TitleCheckedAt: now}, now)
	checks := make([]prCheckRun, 0, total)
	for i := range total {
		bucket := "pass"
		if i >= passed {
			bucket = "fail"
		}
		checks = append(checks, prCheckRun{Name: "check-" + strconv.Itoa(i), Bucket: bucket})
	}
	savePRChecks(rawURL, prChecksInfo{PRState: state, Checks: checks, FetchedAt: now, Summary: summarizePRChecks(checks, now)})
	savePRReviewObservation(rawURL, prReviewObservation{Decision: decision}, now)
}

// SeedPRReviewerForTest stores that login approved the PR, on top of SeedPRCachesForTest.
func SeedPRReviewerForTest(rawURL, login string) {
	savePRReviewObservation(rawURL, prReviewObservation{Decision: "approved", ReviewersFetched: true, Reviewers: []prReviewer{{Login: login, State: "approved"}}}, time.Now())
}

// SaveTaskRefTrackerForTest keeps what a lookup of a GitHub ref found, at resolvedURL.
func SaveTaskRefTrackerForTest(refURL, resolvedURL, title string) {
	saveTaskRefTracker("github", refURL, resolvedURL, "", title, "open")
}

// SetAWBCLIStatusForTest swaps the `awb status --json` run that tells the
// board the awb CLI's server (taskboard_reflinks.go), and forgets what the
// last one said. Returns a restore function for t.Cleanup.
func SetAWBCLIStatusForTest(fn func(context.Context) ([]byte, error)) func() {
	prev := setAWBCLIProbe(fn)
	return func() { setAWBCLIProbe(prev) }
}

// DisableHarnessCatalogCacheForTest makes every harness catalog read build
// the catalog inline, so a test that changes a harness opt-in or a readiness
// probe sees the change on its next snapshot rather than a poll later.
func DisableHarnessCatalogCacheForTest() {
	harnessCatalogCache.Lock()
	defer harnessCatalogCache.Unlock()
	harnessCatalogCache.enabled = false
}

// ProbeShellTimesInlineForTest makes an expired shell-times read probe tmux on
// the snapshot's own goroutine, so no background probe outlives the flow test
// that swapped the tmux runner.
func ProbeShellTimesInlineForTest() {
	shellTimesProbe.mu.Lock()
	defer shellTimesProbe.mu.Unlock()
	shellTimesProbe.inline = true
}

// WebTerminalTmuxFlagsForTest is webTerminalTmuxFlags: the sandbox's swipe
// TUI attaches with the client flags a dashboard terminal uses.
func WebTerminalTmuxFlagsForTest() string { return webTerminalTmuxFlags() }

// DashboardIndexHTMLForTest is the dashboard page as agentd serves it.
func DashboardIndexHTMLForTest() []byte { return dashboardIndexHTML() }

// DashboardManifestForTest is the web app manifest built for the icons in
// fsys's pwa/ (dashboard_pwa.go).
func DashboardManifestForTest(fsys fs.FS) []byte { return buildDashboardManifest(fsys) }

// OrphanedDependentsCheckTitleForTest is the Doctor's orphaned-dependents
// check title, or "" when it reports nothing.
func OrphanedDependentsCheckTitleForTest() string {
	checks := orphanedDependentsChecks()
	if len(checks) == 0 {
		return ""
	}
	return checks[0].Title
}

// SetApprovalClockForTest pins the approval waiter's clock (request
// creation, deadline and wait-ceiling arithmetic) to now. Returns a restore
// function.
func SetApprovalClockForTest(now func() time.Time) func() {
	prev := approvalNow
	approvalNow = now
	return func() { approvalNow = prev }
}

// SetPushTransportForTest makes the push sender post with client and take
// subscriptions on hosts (a fake push service's) besides the real push
// services.
func SetPushTransportForTest(client *http.Client, hosts ...string) func() {
	prevClient, prevHosts := pushHTTPClient, pushServiceHosts
	copied := *client
	pushHTTPClient = noRedirects(&copied)
	pushServiceHosts = append(slices.Clone(pushServiceHosts), hosts...)
	return func() { pushHTTPClient, pushServiceHosts = prevClient, prevHosts }
}

// SetPushClockForTest replaces the push sender's clock.
func SetPushClockForTest(now func() time.Time) func() {
	prev := pushClock
	pushClock = now
	return func() { pushClock = prev }
}

// DrainPushForTest runs one pass of the push sender and returns how many
// queued pushes it handled.
func DrainPushForTest() int { return thePushSender.drain(context.Background()) }

// AgentRestartIdleFailureForTest is the restart preflight's verdict on a row.
func AgentRestartIdleFailureForTest(row *db.SessionRow) string {
	return agentRestartIdleFailure(row, time.Now())
}

// StartFederationForTest starts the hub client as a reload would.
func StartFederationForTest(fc *clconfig.FederationConfig) error { return startFederationWith(fc) }

// SelfUpdateSchedulerRunsForTest starts the schedule as the daemon does, says
// whether it runs, and stops it.
func SelfUpdateSchedulerRunsForTest() bool {
	startSelfUpdateScheduler()
	defer stopSelfUpdateScheduler()
	selfUpdateSchedule.Lock()
	defer selfUpdateSchedule.Unlock()
	return selfUpdateSchedule.cancel != nil
}

// FleetBackupLoopForTest runs the backup schedule on the test's own clock.
func FleetBackupLoopForTest(ctx context.Context, ticks <-chan time.Time) { fleetBackupLoop(ctx, ticks) }

var defaultMessageAttachmentsBase string

// DefaultMessageAttachmentsBaseForTest is where the files of messages are
// outside of tests.
func DefaultMessageAttachmentsBaseForTest() string { return defaultMessageAttachmentsBase }

// IsolateFileFoldersForTest puts the daemon's folders for uploads and for the
// files of messages under dir, for the whole test binary.
func IsolateFileFoldersForTest(dir string) {
	defaultMessageAttachmentsBase = operatorMessageAttachmentsBase
	spawnAttachmentsBase = filepath.Join(dir, "uploads")
	operatorMessageAttachmentsBase = filepath.Join(dir, "message-files")
	legacyMessageAttachmentsBase = filepath.Join(dir, "legacy-message-files")
	queuedSpawnAttachmentsBase = filepath.Join(dir, "queued-uploads")
}

// MessageNudgeTextForTest is what is pasted for a message.
func MessageNudgeTextForTest(id int64) string { return messageNudgeText(id) }

// SetNoticeGapForTest sets the gap between two notices to one agent, 0 for none, and
// SetNoticeClockForTest the clock that it goes by. after gets what is to run later.
func SetNoticeGapForTest(d time.Duration) func() {
	prev := noticeGap
	noticeGap = func() time.Duration { return d }
	return func() { noticeGap = prev }
}

// SetNoticeStartMaxForTest sets how long mail waits for a harness that was just started.
func SetNoticeStartMaxForTest(d time.Duration) func() {
	prev := noticeStartMax
	noticeStartMax = d
	return func() { noticeStartMax = prev }
}

func SetNoticeClockForTest(now func() time.Time, after func(time.Duration, func())) func() {
	prevNow, prevAfter := noticeNow, noticeAfter
	noticeNow, noticeAfter = now, after
	return func() { noticeNow, noticeAfter = prevNow, prevAfter }
}

// ForgetDeliveryStateForTest drops what a daemon has in memory about deliveries, as
// when it stops.
func ForgetDeliveryStateForTest() {
	noticeWakesMu.Lock()
	noticeWakes = map[string]bool{}
	noticeWakesMu.Unlock()
	flushDebounceMu.Lock()
	flushDebounce = map[string]time.Time{}
	flushDebounceMu.Unlock()
}

func TellOfGroupLinksForTest() (bool, error) { return tellOfGroupLinks() }

// TellOfLinkChannelsForTest is what the daemon does at its start and every minute.
func TellOfLinkChannelsForTest() error { return tellOfLinkChannels() }

// TellOfPeerHumanChatForTest is what it does then too.
func TellOfPeerHumanChatForTest() error { return tellOfPeerHumanChat() }

// CountChatUnreadForTest counts how often what is new for the operator is worked out.
func CountChatUnreadForTest() (count func() int64, restore func()) {
	var n atomic.Int64
	old := chatUnreadOfOperator
	chatUnreadOfOperator = func() (map[string]*db.ChatUnread, error) { n.Add(1); return old() }
	return n.Load, func() { chatUnreadOfOperator = old }
}

// NoticeNameForTest is a name as a notice has it.
func NoticeNameForTest(name string, most int) string { return noticeName(name, most) }

// ChatRightsOfElsewhereForTest is what somebody of another machine may do in a channel, asked as
// the chat's own code asks it.
func ChatRightsOfElsewhereForTest(t *testing.T, participant, channel string) (read, post bool) {
	t.Helper()
	by := chatCaller{kind: chatOperatorElsewhere, ID: participant}
	if strings.Contains(participant, "/agent:") {
		by.kind = chatAgentElsewhere
	}
	c, err := db.GetChatChannel(channel)
	if err != nil {
		t.Fatal(err)
	}
	r := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/"}}
	if read, err = chatReads(r, by, c); err != nil {
		t.Fatal(err)
	}
	if post, err = chatHolds(r, by, PermChatPost, c); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{PermChatChannelsManage, PermChatChannelsCreateUngrouped, PermGroupsMembersManage, ""} {
		if more, err := chatHolds(r, by, slug, c); err != nil || more {
			t.Fatalf("a link gives reading and posting only, not %q (%v)", slug, err)
		}
	}
	return read, post
}

// ChatLinkToMachineForTest reports whether a link lets an agent here, or the operator with conv
// "", use the open channels of a group on another machine.
func ChatLinkToMachineForTest(t *testing.T, conv, slug, peer, remoteGroupID string) bool {
	t.Helper()
	link, err := chatLinkToMachine(&http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/"}}, conv, slug, peer, remoteGroupID)
	if err != nil {
		t.Fatal(err)
	}
	return link != nil
}

// RunLinkChannelsNoticeForTest runs the daemon's look at the links, which waits for gather after a
// change. The returned function ends it.
func RunLinkChannelsNoticeForTest(gather <-chan time.Time) (stop func()) {
	prev := linkChannelsGather
	linkChannelsGather = func() <-chan time.Time { return gather }
	select {
	case <-linkChannelsChanged: // of an earlier test
	default:
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); runLinkChannelsNotice(quit) }()
	return func() { close(quit); <-done; linkChannelsGather = prev }
}

// ChatFetchForTest is a file of another machine by its content, to open without that machine.
type ChatFetchForTest struct {
	Machine, Hash string
	Size          int64
}

type ChatFetchReaderForTest struct{ *chatFetchReader }

func (r ChatFetchReaderForTest) Begin() error { return r.begin() }

func (k ChatFetchForTest) Open(ctx context.Context, piece func(at, length int64) ([]byte, error)) ChatFetchReaderForTest {
	return ChatFetchReaderForTest{&chatFetchReader{ctx: ctx, key: chatFetchKey{k.Machine, k.Hash, k.Size},
		piece: func(_ context.Context, at, length int64) (chatFilePieceJSON, error) {
			data, err := piece(at, length)
			return chatFilePieceJSON{Size: k.Size, Offset: at, Data: data}, err
		}}}
}

// ForgetHumanChatShownForTest is a restart, for what the machines were shown.
func ForgetHumanChatShownForTest() {
	peerHumanChatShown.Lock()
	defer peerHumanChatShown.Unlock()
	clear(peerHumanChatShown.at)
}
