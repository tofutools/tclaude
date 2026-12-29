package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/launcher"
)

func linkIntoGroupLetsThrough(l *db.FederationGroupLink) (mail, channels bool, err error) {
	onlyInTests()
	target, err := db.FederationGroupIdentity(l.LocalGroupID)
	if err != nil {
		return false, false, err
	}
	mail = inboundGroupLink(l.Peer, &proto.GroupLinkMailAuthority{ProposalID: l.ProposalID, ItemID: l.ItemID, SourceGroupID: l.RemoteGroupID, GroupID: target}) != nil
	if !chatMachinesOn() {
		return mail, false, nil
	}
	open, err := theChat.Routes.PeerGroup(operatorElsewhere(l.Peer), target)
	return mail, open != nil, err
}

// InstallLauncherTestDefaults keeps every agentd test away from the real
// systemctl and launchctl: detection sees a plain unsupervised process and
// both runners refuse. Tests that need a supervisor use SetLauncherForTest.
func InstallLauncherTestDefaults() {
	onlyInTests()
	refuse := func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("agentd tests: supervisor commands are suppressed")
	}
	launcherRunner, launcherRestartRunner = refuse, refuse
	launcherProcessEnv = func() launcher.Env {
		return launcher.Env{GOOS: "linux", PID: 1, Args: []string{"tclaude", "agentd", "serve"},
			Getenv: func(string) string { return "" }, ReadFile: func(string) ([]byte, error) { return nil, errors.New("suppressed") }}
	}
	restartDelay = 0
	autostartFactory = func() launcher.Autostart {
		return launcher.Autostart{GOOS: "linux", UID: 1000, User: "tester",
			Paths: launcher.AutostartPaths("linux", "/nonexistent-test-home", ""), Run: refuse, FS: NewMemFS()}
	}
	autostartLookupEnv = func(string) (string, bool) { return "", false }
	appLauncherFactory = func() launcher.AppLauncher {
		return launcher.AppLauncher{GOOS: "linux", Paths: launcher.AppLauncherPathsFor("linux", "/nonexistent-test-home", ""),
			Run: refuse, FS: NewMemFS(), Current: launcher.AppLauncherSpec{Exe: "/nonexistent-test-home/bin/tclaude", Version: "v0.0.0-test"}}
	}
}

// MemFS is an in-memory launcher.FS for autostart tests.
type MemFS struct {
	mu    sync.Mutex
	Files map[string][]byte
	Modes map[string]os.FileMode
}

func NewMemFS() *MemFS {
	onlyInTests()
	return &MemFS{Files: map[string][]byte{}, Modes: map[string]os.FileMode{}}
}

func (m *MemFS) ReadFile(p string) ([]byte, error) {
	onlyInTests()
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.Files[p]; ok {
		return append([]byte(nil), b...), nil
	}
	return nil, os.ErrNotExist
}

func (m *MemFS) WriteFile(p string, b []byte, mode os.FileMode) error {
	onlyInTests()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Files[p], m.Modes[p] = append([]byte(nil), b...), mode
	return nil
}

func (m *MemFS) MkdirAll(string, os.FileMode) error {
	onlyInTests()
	return nil
}

func (m *MemFS) Remove(p string) error {
	onlyInTests()
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.Files[p]; !ok {
		return os.ErrNotExist
	}
	delete(m.Files, p)
	return nil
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
	onlyInTests()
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
func WaitForBackgroundForTest() {
	onlyInTests()
	waitBackground()
}

// ResetDeliveryDebounceForTest clears the process-local delivery throttle.
// Flow scenarios reuse stable fixture conv IDs across -count iterations, while
// production naturally retains this state for the daemon lifetime.
func ResetDeliveryDebounceForTest() {
	onlyInTests()
	flushDebounceMu.Lock()
	flushDebounce = map[string]time.Time{}
	flushDebounceMu.Unlock()
}

// SetTmuxCacheTTLForTest overrides the shared LiveTmuxSessions cache TTL and
// clears any warm entry, returning a restore closure. newFlow sets it to 0 so
// the cache is transparent (every call re-probes) — preserving each existing
// scenario's tmux-liveness freshness across back-to-back fetches. The TCL-370
// coalescing test re-sets a positive TTL to observe the tick's parallel
// handlers share one probe.
func SetTmuxCacheTTLForTest(ttl time.Duration) func() {
	onlyInTests()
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

// SetWaitTimingsForTest overrides reincarnateAliveTimeout +
// reincarnateReadyDelay for the duration of a test. Returns a restore
// closure intended for t.Cleanup. Flow tests call this at setup so the
// post-init drain in WaitForBackgroundForTest can't sit for 60s when a
// scenario doesn't bring the new conv online.
func SetWaitTimingsForTest(aliveTimeout, readyDelay time.Duration) func() {
	onlyInTests()
	prevAlive := reincarnateAliveTimeout
	prevDelay := reincarnateReadyDelay
	reincarnateAliveTimeout = aliveTimeout
	reincarnateReadyDelay = readyDelay
	return func() {
		reincarnateAliveTimeout = prevAlive
		reincarnateReadyDelay = prevDelay
	}
}

// SetInjectSettleDelayForTest shrinks injectTextAndSubmit's per-send-keys
// settle gap for the duration of a test. The simulator processes
// keystrokes synchronously, so the production 500 ms window is pure dead
// wait in flow tests — every soft /exit, /rename, welcome and nudge pays
// ~1 s of it. Flow setup calls this so the whole suite stops sleeping.
// Returns a restore closure for t.Cleanup.
func SetInjectSettleDelayForTest(d time.Duration) func() {
	onlyInTests()
	prevSettle := injectSettleDelay
	prevGap := signalExitKeyGap
	injectSettleDelay = d
	signalExitKeyGap = d
	return func() {
		injectSettleDelay = prevSettle
		signalExitKeyGap = prevGap
	}
}

// SetSoftExitRetryDelayForTest shrinks the background soft-exit retry's
// per-attempt wait for the duration of a test. Production waits a few
// seconds between re-injecting /exit into a still-alive pane; under the
// synchronous simulator that is pure dead wait that every stop/retire/
// reincarnate flow would pay (and WaitForBackgroundForTest would block
// on). Returns a restore closure for t.Cleanup.
func SetSoftExitRetryDelayForTest(d time.Duration) func() {
	onlyInTests()
	prev := softExitRetryDelay
	softExitRetryDelay = d
	return func() { softExitRetryDelay = prev }
}

// SetSoftExitEscalationTimingForTest shrinks the escalation ladder's waits.
// Production gives a pane 10s to honour its soft exit and 2s per signal step;
// under the synchronous simulator both are pure dead wait that every
// stop/retire flow (and the WaitForBackgroundForTest drain) would pay.
func SetSoftExitEscalationTimingForTest(deadline, signalGrace, poll time.Duration) func() {
	onlyInTests()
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
	onlyInTests()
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

// SetUnknownIntentCleanupDelayForTest shrinks the observer window retained
// after a delivered soft-exit whose outcome cannot yet be observed. Production
// leaves enough time for the reaper; flow tests use a short, explicit window.
func SetUnknownIntentCleanupDelayForTest(d time.Duration) func() {
	onlyInTests()
	prev := unknownIntentCleanupDelay
	unknownIntentCleanupDelay = d
	return func() { unknownIntentCleanupDelay = prev }
}

// SetRemoteControlConfirmDelayForTest shrinks the remote-control disable
// timing for the duration of a test — the pause before CC's confirm menu
// renders, the gap between the menu keystrokes (Up/Up/Enter) and the pause
// between the two halves of an "open" cycle — the same reason as
// SetInjectSettleDelayForTest (the sim is synchronous). Returns a restore
// closure for t.Cleanup.
func SetRemoteControlConfirmDelayForTest(d time.Duration) func() {
	onlyInTests()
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

// SetOpenTerminalForTest swaps the terminal-spawning seam so flow
// tests can assert the `dir` endpoints' open path without popping a
// real window (and without failing on CI hosts that have no terminal
// emulator). Returns a restore function for t.Cleanup.
func SetOpenTerminalForTest(fn func(string) error) func() {
	onlyInTests()
	prev := openTerminal
	openTerminal = fn
	return func() { openTerminal = prev }
}

// SetHumanMessageAttachmentUploadTimerForTest controls when a stalled upload
// times out without waiting for a real timer. start receives the production
// timeout and callback and returns the callback used to stop the timer.
func SetHumanMessageAttachmentUploadTimerForTest(start func(time.Duration, func()) func()) func() {
	onlyInTests()
	old := core.HumanMessageAttachmentStartUploadTimer
	core.HumanMessageAttachmentStartUploadTimer = start
	return func() { core.HumanMessageAttachmentStartUploadTimer = old }
}

// SetTileConfigForFocusForTest swaps the post-focus tiling config gate so
// a flow test can force auto-tiling on (and pick the layout options)
// without writing a config.json. Returns a restore for t.Cleanup.
func SetTileConfigForFocusForTest(fn func() (bool, session.TileOptions)) func() {
	onlyInTests()
	prev := tileConfigForFocus
	tileConfigForFocus = fn
	return func() { tileConfigForFocus = prev }
}

// SetTileAgentWindowsForTest swaps the per-platform tiling dispatch behind
// the bulk focus op so a flow test can assert the ORDERED spec set the
// tiling pass was handed — layout math included — without moving a real
// OS window. Returns a restore for t.Cleanup. Mirrors the focus seam.
func SetTileAgentWindowsForTest(fn func([]session.TileSpec, session.TileOptions)) func() {
	onlyInTests()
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
	onlyInTests()
	prev := waitForFocusedWindows
	waitForFocusedWindows = func([]windowTarget) {}
	return func() { waitForFocusedWindows = prev }
}

// SetPresentedPRInfoWithChecksResolverForTest is the presented-PR twin of
// SetGitInfoResolverWithChecksForTest: it also supplies the statusCheckRollup
// that rides the same `gh pr view`, so the presented-PR piggyback write is
// reachable from a test.
func SetPresentedPRInfoWithChecksResolverForTest(fn func(rawURL string) (number int, resolvedURL, state, rollupJSON string, ok bool)) func() {
	onlyInTests()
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

// HoldPresentedPRForTest has it look as if the forge were being asked for it.
func HoldPresentedPRForTest(t *testing.T, url string) {
	onlyInTests()
	key := presentedPRCacheKey(url)
	core.PresentedPRInflight.Store(key, struct{}{})
	t.Cleanup(func() { core.PresentedPRInflight.Delete(key) })
}

// SavePresentedPRTitleForTest stores what was read of an open PR a moment ago.
func SavePresentedPRTitleForTest(url, title string) {
	onlyInTests()
	now := time.Now()
	savePresentedPRCache(presentedPRCacheKey(url), url, presentedPRInfo{Title: title, URL: url, State: "open", FetchedAt: now}, now)
}

func ResetTriggerCIWatchStateForTest() {
	onlyInTests()
	triggerCIWatchState.Lock()
	triggerCIWatchState.initialized = false
	triggerCIWatchState.identities = make(map[string]struct{})
	triggerCIWatchState.Unlock()
}

// SetCodexAsyncSpawnResponseGraceForTest shrinks the seed-needing harness
// response grace separately from the background inline-discovery budget, so a
// flow test can assert that the HTTP response returns Pending quickly while the
// short back-fill still promotes the spawn when its conv-id appears soon after.
func SetCodexAsyncSpawnResponseGraceForTest(d time.Duration) func() {
	onlyInTests()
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
	onlyInTests()
	prev := openCodeAsyncSpawnResponseGrace
	openCodeAsyncSpawnResponseGrace = d
	return func() { openCodeAsyncSpawnResponseGrace = prev }
}

// RunPendingSpawnSweepForTest runs one pending-spawn sweep synchronously,
// so a flow test can deterministically trigger the back-fill that enrolls a
// pending spawn once its conv-id has materialised — without starting the
// sweeper's goroutine or waiting its interval.
func RunPendingSpawnSweepForTest() {
	onlyInTests()
	sweepPendingSpawns()
}

// SetOperatorMessageAttachmentBasesForTest isolates browser attachment staging
// and durable agent-message files for flow tests.
func SetOperatorMessageAttachmentBasesForTest(staging, durable string) func() {
	onlyInTests()
	previousStaging := core.SpawnAttachmentsBase
	previousDurable := core.OperatorMessageAttachmentsBase
	core.SpawnAttachmentsBase = staging
	core.OperatorMessageAttachmentsBase = durable
	return func() {
		core.SpawnAttachmentsBase = previousStaging
		core.OperatorMessageAttachmentsBase = previousDurable
	}
}

// DisableBrokerPaneCacheForTest makes the brokered proof always take the
// direct pane probe. Called from TestMain: the existing proof tests pin
// brokerLivePaneProbe to specific answers, and a cache fed by the simulator
// would answer ahead of it. Tests of the cache itself opt back in with
// EnableBrokerPaneCacheForTest.
// DisableFleetMetadataForTest keeps federation runtimes started by tests
// from reading release metadata from the internet.
func DisableFleetMetadataForTest() {
	onlyInTests()
	startFleetMetadata = func(context.Context, *sync.WaitGroup) {}
}

func DisableBrokerPaneCacheForTest() {
	onlyInTests()
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) { return nil, errDisabledForTest }
	resetBrokerPaneCache()
}

func resetBrokerPaneCache() {
	onlyInTests()
	// A refresh still in flight would publish a table read before the reset.
	waitBackground()
	brokerPaneCache.mu.Lock()
	brokerPaneCache.table, brokerPaneCache.taken = nil, time.Time{}
	brokerPaneCache.mu.Unlock()
}

var errDisabledForTest = errors.New("disabled for test")

func ReconcileMessageAttachmentsForTest() {
	onlyInTests()
	reconcileAgentMessageAttachments()
}

// RunSpawnQueueForTest runs one capacity-queue pass, as the daemon's ticker would.
func RunSpawnQueueForTest() {
	onlyInTests()
	runSpawnQueue()
}

// SetInstalledHarnessesForTest has exactly these on the daemon's PATH, and all of them without names.
func SetInstalledHarnessesForTest(names ...string) (restore func()) {
	onlyInTests()
	old := harnessOnPath
	harnessOnPath = func(h *harness.Harness) bool { return len(names) == 0 || slices.Contains(names, h.Name) }
	return func() { harnessOnPath = old }
}

// DisableHarnessCatalogCacheForTest makes every harness catalog read build
// the catalog inline, so a test that changes a harness opt-in or a readiness
// probe sees the change on its next snapshot rather than a poll later.
func DisableHarnessCatalogCacheForTest() {
	onlyInTests()
	harnessCatalogCache.Lock()
	defer harnessCatalogCache.Unlock()
	harnessCatalogCache.enabled = false
}

// ProbeShellTimesInlineForTest makes an expired shell-times read probe tmux on
// the snapshot's own goroutine, so no background probe outlives the flow test
// that swapped the tmux runner.
func ProbeShellTimesInlineForTest() {
	onlyInTests()
	shellTimesProbe.mu.Lock()
	defer shellTimesProbe.mu.Unlock()
	shellTimesProbe.inline = true
}

// SetPushClockForTest replaces the push sender's clock.
func SetPushClockForTest(now func() time.Time) func() {
	onlyInTests()
	prev := core.PushClock
	core.PushClock = now
	return func() { core.PushClock = prev }
}

// DrainPushForTest runs one pass of the push sender and returns how many
// queued pushes it handled.
func DrainPushForTest() int {
	onlyInTests()
	return thePushSender.drain(context.Background())
}

var defaultMessageAttachmentsBase string

// IsolateFileFoldersForTest puts the daemon's folders for uploads and for the
// files of messages under dir, for the whole test binary.
func IsolateFileFoldersForTest(dir string) {
	onlyInTests()
	defaultMessageAttachmentsBase = core.OperatorMessageAttachmentsBase
	core.SpawnAttachmentsBase = filepath.Join(dir, "uploads")
	core.OperatorMessageAttachmentsBase = filepath.Join(dir, "message-files")
	legacyMessageAttachmentsBase = filepath.Join(dir, "legacy-message-files")
	queuedSpawnAttachmentsBase = filepath.Join(dir, "queued-uploads")
}

// MessageNudgeTextForTest is what is pasted for a message.
func MessageNudgeTextForTest(id int64) string {
	onlyInTests()
	return messageNudgeText(id)
}

// SetNoticeGapForTest sets the gap between two notices to one agent, 0 for none, and
// SetNoticeClockForTest the clock that it goes by. after gets what is to run later.
func SetNoticeGapForTest(d time.Duration) func() {
	onlyInTests()
	prev := core.NoticeGap
	core.NoticeGap = func() time.Duration { return d }
	return func() { core.NoticeGap = prev }
}

// SetNoticeStartMaxForTest sets how long mail waits for a harness that was just started.
func SetNoticeStartMaxForTest(d time.Duration) func() {
	onlyInTests()
	prev := core.NoticeStartMax
	core.NoticeStartMax = d
	return func() { core.NoticeStartMax = prev }
}

func SetNoticeClockForTest(now func() time.Time, after func(time.Duration, func())) func() {
	onlyInTests()
	prevNow, prevAfter := core.NoticeNow, core.NoticeAfter
	core.NoticeNow, core.NoticeAfter = now, after
	return func() { core.NoticeNow, core.NoticeAfter = prevNow, prevAfter }
}

// NoticeNameForTest is a name as a notice has it.
func NoticeNameForTest(name string, most int) string {
	onlyInTests()
	return core.NoticeName(name, most)
}
