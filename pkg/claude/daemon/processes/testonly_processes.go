package processes

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/executor"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
)

// onlyInTests ends a program that isn't a test program.
func onlyInTests() {
	if !testing.Testing() {
		panic("processes: this is only for tests")
	}
}

// SetProcessOversightClockForTest replaces the oversight clock and returns a
// restore func.
func SetProcessOversightClockForTest(now func() time.Time) func() {
	onlyInTests()
	prev := processOversightNow
	processOversightNow = now
	return func() { processOversightNow = prev }
}

// ProcessConcernPatienceForTest is how long a holder has to answer.
func ProcessConcernPatienceForTest() time.Duration {
	onlyInTests()
	return processConcernPatience
}

// SweepProcessConcernsForTest runs the oversight sweep once, as the runtime
// ticker does.
func SweepProcessConcernsForTest() {
	onlyInTests()
	sweepProcessConcerns()
}

// SweepProcessStuckSignalsForTest runs the stuck-signal sweep once, as the
// runtime ticker does.
func SweepProcessStuckSignalsForTest() {
	onlyInTests()
	sweepProcessStuckSignals()
}

// ProcessRunScopeForTest is the run scope a flow test binds a run to without
// going through scoped run creation, so a test can pick an owner or an
// orphaned state directly. TestProcessPerformer_PersistedGroupScope covers the
// persisted scope end to end.
type ProcessRunScopeForTest struct {
	Kind     string // "none", "group", or "agent"
	GroupID  int64
	AgentID  string
	Owner    string
	Orphaned bool
}

// SetProcessRunScopeForTest binds runID to scope for the dispatcher. Runs not
// named keep the production default.
func SetProcessRunScopeForTest(runID string, scope ProcessRunScopeForTest) func() {
	onlyInTests()
	previous := core.ProcessRunScopeOf
	core.ProcessRunScopeOf = func(id string) (core.ProcessRunScope, error) {
		if id != runID {
			return previous(id)
		}
		owner := scope.Owner
		if owner == "" {
			owner = "human:operator"
		}
		return core.ProcessRunScope{Kind: scope.Kind, GroupID: scope.GroupID, AgentID: scope.AgentID,
			Owner: owner, Orphaned: scope.Orphaned}, nil
	}
	return func() { core.ProcessRunScopeOf = previous }
}

// SweepProcessAgentDispatchesForTest runs one periodic recovery pass
// synchronously: the pass a daemon runs at startup and on every tick.
func SweepProcessAgentDispatchesForTest() {
	onlyInTests()
	sweepProcessAgentDispatches()
	WaitForProcessDispatchForTest()
}

// WaitForProcessDispatchForTest drains background dispatch passes and the run
// claims they may start, until both are quiet.
func WaitForProcessDispatchForTest() {
	onlyInTests()
	for range 4 {
		processDispatchWG.Wait()
		processRuns.wg.Wait()
	}
}

// ReapProcessSpawnedPerformersForTest waits for every run end the executor has
// told of (its hook also reaps), then runs the spawned-performer sweep once.
func ReapProcessSpawnedPerformersForTest() {
	onlyInTests()
	executor.WaitTerminalHooks()
	reapProcessSpawnedPerformers()
	processSpawnedTeardowns.Wait()
}

// SetProcessSpawnedSettledForTest swaps the settled check the reaper uses.
func SetProcessSpawnedSettledForTest(t interface{ Cleanup(func()) }, settled func(agentID string) (bool, error)) {
	onlyInTests()
	previous := processSpawnedSettledFn
	processSpawnedSettledFn = settled
	t.Cleanup(func() { processSpawnedSettledFn = previous })
}

// SetProcessWaitNowForTest swaps the clock wait steps are timed by.
func SetProcessWaitNowForTest(now func() time.Time) func() {
	onlyInTests()
	previous := processWaitNow
	processWaitNow = now
	return func() { processWaitNow = previous }
}

// SweepProcessWaitsForTest runs the wait sweep once (fix new deadlines, end
// due waits), then waits for what ending them set going.
func SweepProcessWaitsForTest() {
	onlyInTests()
	WaitForProcessDispatchForTest()
	sweepProcessWaits()
	WaitForProcessDispatchForTest()
}

// StartProcessWaitLoopForTest runs the daemon's wait loop until the test
// ends, as serve does: waits get their deadlines and end on time.
func StartProcessWaitLoopForTest(t interface{ Cleanup(func()) }) {
	onlyInTests()
	stop := make(chan struct{})
	go runProcessWaitLoop(stop)
	t.Cleanup(func() { close(stop) })
}

// MarkProcessRunCanceledForTest gives a run up in its stored checkpoint alone,
// as a cancel the daemon stopped in the middle of would leave it: canceled,
// with its outstanding commands not yet withdrawn.
func MarkProcessRunCanceledForTest(t testing.TB, runID string) {
	onlyInTests()
	t.Helper()
	record, err := db.GetProcessRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	var checkpoint engine.Checkpoint
	if err := record.DecodeCheckpoint(&checkpoint); err != nil {
		t.Fatal(err)
	}
	checkpoint.Canceled = true
	encoded, err := json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.TransitionProcessRun(runID, db.ProcessRunTransition{
		ExpectedStateVersion: record.StateVersion, Status: string(checkpoint.Status), CheckpointJSON: encoded,
	}); err != nil {
		t.Fatal(err)
	}
}

// SetProcessReportRecordedForTest runs hook once, after a report is stored and
// before the reporting request applies it.
func SetProcessReportRecordedForTest(t interface{ Cleanup(func()) }, hook func()) {
	onlyInTests()
	previous := processReportRecorded
	t.Cleanup(func() { processReportRecorded = previous })
	processReportRecorded = func() {
		processReportRecorded = previous
		hook()
	}
}

// ResetProcessRunRuntimeForTest replaces the daemon-lifetime run manager with
// a fresh instance. Tests use it to model a daemon restart without replacing
// the production HTTP mux or SQLite store.
func ResetProcessRunRuntimeForTest() func() {
	onlyInTests()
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
	onlyInTests()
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
	onlyInTests()
	previous := processProgramPerform
	processProgramPerform = fn
	return func() { processProgramPerform = previous }
}

// ProcessRunConcurrencyForTest exposes the fixed per-run program concurrency so
// a flow test asserts against the production constant rather than a copy.
func ProcessRunConcurrencyForTest() int {
	onlyInTests()
	return processRunConcurrency
}

// ProcessRunAccountedNodesForTest reports which of a run's commands the live
// claim has taken responsibility for.
func ProcessRunAccountedNodesForTest(runID string) []string {
	onlyInTests()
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
func RunProcessRunSweepForTest() {
	onlyInTests()
	sweepProcessRuns()
}

func ProcessRunClaimCountForTest() int {
	onlyInTests()
	processRuns.mu.Lock()
	defer processRuns.mu.Unlock()
	return len(processRuns.claims)
}

// ProcessRunSweepCursorForTest exposes the bounded fallback scan position.
// Flow tests use it to prove pages containing only reconciliation-blocked
// rows still advance without reconstructing those runs.
func ProcessRunSweepCursorForTest() string {
	onlyInTests()
	processRuns.mu.Lock()
	defer processRuns.mu.Unlock()
	return processRuns.sweepCursor
}

// WaitForProcessRunRuntimeForTest drains active run claims. Flow tests arrange
// deterministic executor hooks, so no production timeout is involved.
func WaitForProcessRunRuntimeForTest() {
	onlyInTests()
	processRuns.wg.Wait()
}

// SetProcessProgramLayerWrapForTest replaces only the rendering of tclaude's
// own sandbox around a scoped program step. Scope resolution, recording, and
// the program's execution stay on the production path.
func SetProcessProgramLayerWrapForTest(fn func(cwd string, snapshot *sandboxpolicy.Snapshot, argv []string) ([]string, error)) func() {
	onlyInTests()
	previous := processProgramLayerWrap
	processProgramLayerWrap = fn
	return func() { processProgramLayerWrap = previous }
}

// SetProcessStoreRootForTest redirects the authoring store and P0 cleanup.
func SetProcessStoreRootForTest(root string) func() {
	onlyInTests()
	core.ProcessStoreRootMu.Lock()
	previous := core.ProcessStoreRootOverride
	core.ProcessStoreRootOverride = root
	core.ProcessStoreRootMu.Unlock()
	return func() {
		core.ProcessStoreRootMu.Lock()
		core.ProcessStoreRootOverride = previous
		core.ProcessStoreRootMu.Unlock()
	}
}

// EditCaseForTest parses one case of a fixture of the inline mini editor as the dashboard's save does.
func EditCaseForTest(raw []byte, key string) (*model.Template, error) {
	onlyInTests()
	var fixture struct {
		Cases map[string]*processTemplateEditView `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return nil, err
	}
	view := fixture.Cases[key]
	if view == nil {
		return nil, fmt.Errorf("no mini edit case %q", key)
	}
	view.Template.ID = key
	parsed, err := parseProcessEditView(view)
	if err != nil {
		return nil, err
	}
	if parsed.Diagnostics.HasErrors() {
		return nil, fmt.Errorf("case %q: %v", key, parsed.Diagnostics)
	}
	return parsed.Template, nil
}
