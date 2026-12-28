package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/executor"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/store"
	"github.com/tofutools/tclaude/pkg/claude/process/strictjson"
)

const (
	processRunFallbackInterval = time.Minute
	processRunListDefault      = 20
	// Evidence payloads may each reach 256 KiB. Keep the public page at a
	// deliberate 4 MiB worst-case payload instead of exposing the store's
	// larger transition/read bound as a wire contract.
	processRunEventListMax     = 16
	processRunEventListDefault = processRunEventListMax
	processRunMaxClaims        = db.MaxProcessRunReadPage
	maxProcessRunRequestBytes  = db.MaxProcessRunParamsBytes + db.MaxProcessRunAuthorizationsBytes + 16<<10
	// processRunConcurrency is the fixed number of external programs one run
	// may have in flight. Ready branches past it simply stay ready: there is no
	// durable queue, and the next completion plans the next one.
	processRunConcurrency = 4
	// processRunInputAttempts bounds the alternation between routing an external
	// input to a live owner and taking the claim ourselves. Each pass loses only
	// if the claim changed hands in between, which cannot repeat indefinitely
	// under a real workload; the bound exists so a pathological hand-off storm
	// fails closed instead of spinning.
	processRunInputAttempts = 8
)

var (
	errProcessRunClaimed     = errors.New("process run is already being driven")
	errProcessRunCapacity    = errors.New("process runtime is at its active-run limit")
	errProcessRuntimeStopped = errors.New("process runtime is shutting down")
	processProgramPerform    = executor.Perform
	processRuns              = newProcessRunManager()
)

// processRunInput is one authenticated external input for a run's single state
// owner. Exactly one member is set: this is a typed union of the things an
// operator or a performer can hand a live run, NOT a generic event bus.
type processRunInput struct {
	decision    *executor.DecisionInput
	resolution  *executor.ResolutionInput
	agentReport *executor.AgentReport
	// outcome is an operator-recorded outcome for an agent command: human
	// preemption of a performer, which must not wait for sibling programs.
	outcome *processRunOutcomeInput
	// cancel gives the whole run up; block parks an agent step that is out.
	cancel *processRunCancelInput
	block  *executor.MarkBlockInput
	back   *executor.SendBackInput
	amend  *executor.AmendInput
	// wait ends a wait step: its deadline passed, someone skipped it, or its
	// deadline could not be worked out.
	wait *executor.WaitFinish
}

type processRunCancelInput struct {
	note string
}

type processRunOutcomeInput struct {
	selector string
	outcome  executor.RecordedOutcome
}

// cancels reports whether this input gives the run up — the one input an
// orphaned run still accepts.
func (i processRunInput) cancels() bool {
	return i.cancel != nil || (i.resolution != nil && i.resolution.Action == engine.ResolveCancel)
}

// apply commits this input against the run. It is called only by the run's
// owner — either the live claim's driver goroutine or the fresh claim a
// begin() took — so it is never a second writer.
func (i processRunInput) apply(run *executor.Run, actor string) error {
	switch {
	case i.decision != nil:
		return executor.RecordDecision(run, actor, *i.decision)
	case i.resolution != nil:
		return executor.ResolveBlocked(run, actor, *i.resolution)
	case i.agentReport != nil:
		return executor.RecordAgentReport(run, actor, *i.agentReport)
	case i.outcome != nil:
		return executor.RecordOutcome(run, actor, i.outcome.selector, i.outcome.outcome)
	case i.cancel != nil:
		return executor.CancelRun(run, actor, i.cancel.note)
	case i.block != nil:
		return executor.MarkBlocked(run, actor, *i.block)
	case i.back != nil:
		return executor.SendBack(run, actor, *i.back)
	case i.amend != nil:
		return executor.Amend(run, actor, *i.amend)
	case i.wait != nil:
		return executor.FinishWait(run, actor, *i.wait)
	default:
		return fmt.Errorf("process run input names no decision, blocked resolution, or agent report")
	}
}

// processRunInputRequest is the entire live-claim request seam: one
// authenticated input handed to the run's single state owner, answered exactly
// once. It is deliberately not a general mailbox — nothing else is routed this
// way, and the owner is the only reader.
type processRunInputRequest struct {
	actor string
	input processRunInput
	// reply is buffered, so the owner answers without ever blocking on an HTTP
	// caller that gave up. The owner MUST send exactly one answer for every
	// request it receives, before it exits.
	reply chan error
}

// processRunProgramResult is one worker's report back to the owner. The worker
// produces it and touches nothing else.
type processRunProgramResult struct {
	dispatch *executor.Dispatch
	result   executor.Result
	err      error
}

type processRunClaim struct {
	// run is owned exclusively by the driver goroutine. No handler and no
	// worker may read or mutate it.
	run    *executor.Run
	ctx    context.Context
	cancel context.CancelFunc
	// workerCtx is cancelled to stop sibling programs best-effort once a branch
	// has failed, without tearing down the owner itself. Shutdown cancels the
	// parent ctx instead and reaches the same workers.
	workerCtx     context.Context
	cancelWorkers context.CancelFunc
	inputs        chan *processRunInputRequest
	// gone is closed once this claim can no longer accept anything, after the
	// manager has already dropped it. A sender that observes it can safely fall
	// back to the ordinary load/claim path.
	gone     chan struct{}
	released sync.Once

	// mu guards only the accounting set below, and is HELD ACROSS every planning
	// commit this owner makes. That ordering is the whole point: a reader that
	// can see a committed command in SQLite can never fail to see this owner
	// accounting for it, so a durable command is never briefly presented as
	// needing reconciliation while its owner is about to run it.
	//
	// accounted names every command this claim has taken responsibility for. It
	// is never pruned while the claim lives — a handled command stays accounted
	// until the claim goes away — which keeps a stale read conservative: it may
	// say executing a moment longer than necessary, but it can never invite an
	// operator to reconcile work the owner is executing or has just committed.
	// On release the claim disappears and any still-durable command honestly
	// becomes needs_reconcile.
	//
	// It is accounting, not run state: the executor's own live dispatch table
	// remains the authority on what may still be planned or observed.
	mu        sync.Mutex
	accounted map[string]struct{}
}

// processRunManager owns only short-lived in-process claims. SQLite remains
// authoritative for every checkpoint and command transition; a claim retains
// the one prepared executor.Run only while that run is actively advancing.
type processRunManager struct {
	mu          sync.Mutex
	claims      map[string]*processRunClaim
	sweepCursor string
	stopped     bool
	wg          sync.WaitGroup
}

// plan runs one planning call with the accounting lock held, so the command it
// commits and this claim's responsibility for that command become visible to
// readers together. Every path that can durably produce a command for this
// owner — the initial fill, an operator reissue, and the refill an observation
// plans — goes through here.
func (c *processRunClaim) plan(commit func() (*executor.Dispatch, error)) (*executor.Dispatch, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	dispatch, err := commit()
	if dispatch != nil {
		c.accounted[dispatch.Command().NodeID] = struct{}{}
	}
	return dispatch, err
}

func (c *processRunClaim) accountedNodes() map[string]struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	nodes := make(map[string]struct{}, len(c.accounted))
	for nodeID := range c.accounted {
		nodes[nodeID] = struct{}{}
	}
	return nodes
}

// submitInput hands one external input to this claim's owner and waits for its
// answer. delivered is false only when the claim died before accepting it, in
// which case the caller retries through the ordinary path.
func (c *processRunClaim) submitInput(actor string, input processRunInput) (err error, delivered bool) {
	request := &processRunInputRequest{actor: actor, input: input, reply: make(chan error, 1)}
	select {
	case c.inputs <- request:
	case <-c.gone:
		return nil, false
	}
	// The owner answers every accepted request before it exits, so the reply
	// always arrives. Selecting on gone as well keeps a broken owner from
	// hanging an HTTP handler forever, and draining the buffered reply first
	// keeps a committed verdict from being reported as refused.
	select {
	case err := <-request.reply:
		return err, true
	case <-c.gone:
		select {
		case err := <-request.reply:
			return err, true
		default:
			return errProcessRunClaimed, true
		}
	}
}

type processRunStartMode int

const (
	processRunResume processRunStartMode = iota
	processRunReissue
	processRunRecordOutcome
	// processRunApplyInput covers both operator inputs a live run accepts — a
	// decision verdict and a blocked resolution. They start a run identically:
	// commit the input, then plan whatever it made ready.
	processRunApplyInput
)

type processRunStart struct {
	mode processRunStartMode
	// selector names which outbox entry a reconciliation action means, by node
	// id. It may be empty only while exactly one command is reconcilable.
	selector string
	actor    string
	outcome  executor.RecordedOutcome
	input    processRunInput
}

type processRunView struct {
	ID                    string            `json:"id"`
	TemplateRef           string            `json:"templateRef"`
	Params                map[string]string `json:"params"`
	ProgramAuthorizations []string          `json:"programAuthorizations"`
	Status                engine.RunStatus  `json:"status"`
	StateVersion          int64             `json:"stateVersion"`
	Checkpoint            engine.Checkpoint `json:"checkpoint"`
	// Action is a coarse one-word summary for humans and scripts. Commands and
	// AwaitingDecisions are the addressable truth: a run under bounded
	// concurrency can hold several of each at once.
	Action string `json:"action"`
	// Warnings says to who starts the run which steps could have no worker
	// spawned as things are.
	Warnings       []string `json:"warnings,omitempty"`
	NeedsReconcile bool     `json:"needsReconcile"`
	// AwaitingDecision repeats the first entry of AwaitingDecisions so existing
	// single-decision clients keep working.
	AwaitingDecision  *processRunDecisionView  `json:"awaitingDecision,omitempty"`
	AwaitingDecisions []processRunDecisionView `json:"awaitingDecisions"`
	Commands          []processRunCommandView  `json:"commands"`
	Blocked           []processRunBlockedView  `json:"blocked"`
	// Failure is the step whose unhandled failure ended the run, and why
	// (the checkpoint's failure, repeated for clients that read no checkpoint).
	Failure *engine.StepFailure `json:"failure,omitempty"`
	// Draining is a run given up (canceled, or a step failed) that is still
	// waiting for work that was out to come back.
	Draining bool                `json:"draining,omitempty"`
	Scope    processRunScopeView `json:"scope"`
	// Performers is every agent node attempt's performer, oldest attempt first
	// per node: who was chosen, how, and what they reported.
	Performers []processRunPerformerView `json:"performers"`
	// Paused says an operator paused the run: it plans no new agent turns or
	// program commands until resumed, while in-flight attempts finish.
	Paused *processRunPauseView `json:"paused,omitempty"`
	// MadeBy is the linked machine that started the run here, or resumed it last.
	MadeBy *db.MadeByView `json:"madeBy,omitempty"`
	// ProgramBounds is, per executable program node, where its latest attempt
	// ran as recorded when it was planned: working directory and sandbox, or
	// unconfined. A node whose attempts ran unscoped is absent.
	ProgramBounds map[string]processProgramBoundsView `json:"programBounds,omitempty"`
	// Loops are the template's bounded back edges with the round each is in
	// (tcl-eu70x9). Listed while a decision is awaited or a loop went back;
	// the context projection carries rounds on every read.
	Loops []engine.LoopEdge `json:"loops,omitempty"`
	// Gates are the agreement gates still collecting votes this round: who
	// agreed, who did not, and who has yet to vote.
	Gates []processRunGateView `json:"gates,omitempty"`
	// Overseer is who answers concerns about the run (process_oversight.go),
	// and Concerns its open concerns and most recently settled ones.
	Overseer *processRunOverseerView `json:"overseer,omitempty"`
	Concerns []processRunConcernView `json:"concerns"`
	// Amendments are changes made to this run's own copy of its template,
	// newest first; Amended is set once one was applied.
	Amendments []processRunAmendmentView `json:"amendments,omitempty"`
	Amended    bool                      `json:"amended,omitempty"`
	CreatedAt  time.Time                 `json:"createdAt"`
	UpdatedAt  time.Time                 `json:"updatedAt"`
}

// processRunPauseView is who paused a run, and when.
type processRunPauseView struct {
	At time.Time `json:"at"`
	By string    `json:"by,omitempty"`
}

func processRunPauseViewOf(scope db.ProcessRunScope) *processRunPauseView {
	if !scope.Paused() {
		return nil
	}
	return &processRunPauseView{At: scope.PausedAt, By: scope.PausedBy}
}

// processRunDecisionView presents one awaited decision with its selectable
// verdicts derived from the prepared definition; the durable checkpoint keeps
// only the obligation identity.
//
// Attempt is the recurring half of that identity and appears for a
// plan-approval gate, whose window reopens once per human rework, and for a
// decision in a loop body from its second round on (tcl-eu70x9). It is DERIVED
// from the checkpoint's own plan attempt counter through the same accessor the
// reducer checks against, so a caller reading it here and deciding with it can
// never be told one number and refused for another. An authored decision opens
// exactly once, so its window is always zero and the field stays absent.
//
// A step a person performs is listed here too, with Kind "task": its verdicts
// are the choices they finish it with, Attempt is the step's attempt, and
// Outputs are what a passing choice must fill in. Ask and Prompt are what the
// person is asked and told, with parameters and earlier outputs filled in.
type processRunDecisionView struct {
	NodeID   string   `json:"nodeId"`
	Verdicts []string `json:"verdicts"`
	Attempt  int      `json:"attempt,omitempty"`
	// Kind is "decision" or "task".
	Kind   string `json:"kind"`
	Ask    string `json:"ask,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	// Passing is, for a task, the choices that finish it as done; the rest
	// fail it.
	Passing []string `json:"passing,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
}

const (
	processAwaitingDecision = "decision"
	processAwaitingTask     = "task"
)

// processHumanStepView presents an open step a person performs.
func processHumanStepView(runID string, command engine.Command) processRunDecisionView {
	human := command.Human
	view := processRunDecisionView{
		NodeID: command.NodeID, Verdicts: slices.Clone(human.Choices), Attempt: command.Attempt,
		Kind: processAwaitingTask, Outputs: slices.Clone(human.Captures),
	}
	for _, choice := range human.Choices {
		if outcome, _ := human.Outcome(choice); outcome == engine.ProgramSucceeded {
			view.Passing = append(view.Passing, choice)
		}
	}
	values := processPlainCaptureValues(runID, command.NodeID)
	view.Ask = model.InterpolateCaptures(human.Ask, values)
	view.Prompt = model.InterpolateCaptures(human.Prompt, values)
	return view
}

// processRunBlockedView presents one parked branch with the exact attempt a
// resolution has to name. The attempt is DERIVED from the checkpoint's own
// counter — a blocked node's attempt cannot move — so no reader ever has to
// replay evidence to find out what to resolve against.
type processRunBlockedView struct {
	NodeID  string `json:"nodeId"`
	Attempt int    `json:"attempt"`
	Reason  string `json:"reason,omitempty"`
}

// processRunCommandView presents one durable outbox entry. State is executing
// while this daemon still accounts for the program, and needs_reconcile once it
// does not — the two are indistinguishable in SQLite alone, which is exactly
// why a cold load reports every entry as the latter.
//
// An agent command is never ambiguous: its State is its dispatch state
// (pending, needs_performer, delivered, reported), and Performer says who has
// it.
type processRunCommandView struct {
	CommandID string                   `json:"commandId"`
	NodeID    string                   `json:"nodeId"`
	Kind      engine.CommandKind       `json:"kind"`
	Attempt   int                      `json:"attempt"`
	Round     int                      `json:"round,omitempty"`
	Rounds    int                      `json:"rounds,omitempty"`
	Profile   string                   `json:"profile,omitempty"`
	Program   string                   `json:"program"`
	State     string                   `json:"state"`
	Performer *processRunPerformerView `json:"performer,omitempty"`
	// Parkable marks an agent task step a person may park (POST .../block):
	// not a decider, a vote, or a check or review stage.
	Parkable bool `json:"parkable,omitempty"`
	// Wait is a waiting wait step's deadline (state "waiting").
	Wait *processRunWaitView `json:"wait,omitempty"`
}

const (
	processCommandExecuting      = "executing"
	processCommandNeedsReconcile = "needs_reconcile"
	processCommandNeedsPerformer = "needs_performer"
	processCommandAwaitPerformer = "awaiting_performer"
	// processCommandAwaitingPerson is an open step a person performs.
	processCommandAwaitingPerson = "awaiting_person"
	// processCommandWaiting is a wait step waiting for its deadline.
	processCommandWaiting = "waiting"
)

type processRunSummaryView struct {
	ID          string           `json:"id"`
	TemplateRef string           `json:"templateRef"`
	Status      engine.RunStatus `json:"status"`
	// Failure is, for a failed run, the step whose unhandled failure ended
	// it and why.
	Failure      *engine.StepFailure  `json:"failure,omitempty"`
	StateVersion int64                `json:"stateVersion"`
	Scope        processRunScopeView  `json:"scope"`
	Paused       *processRunPauseView `json:"paused,omitempty"`
	MadeBy       *db.MadeByView       `json:"madeBy,omitempty"`
	CreatedAt    time.Time            `json:"createdAt"`
	UpdatedAt    time.Time            `json:"updatedAt"`
}

type processRunEventView struct {
	Sequence   int64           `json:"sequence"`
	OccurredAt time.Time       `json:"occurredAt"`
	NodeID     string          `json:"nodeId,omitempty"`
	Kind       string          `json:"kind"`
	Payload    json.RawMessage `json:"payload"`
	Actor      string          `json:"actor,omitempty"`
}

type processRunCreateRequest struct {
	ID                       string            `json:"id,omitempty"`
	TemplateID               string            `json:"templateId"`
	Params                   map[string]string `json:"params,omitempty"`
	AuthorizeProgramProfiles []string          `json:"authorizeProgramProfiles"`
	// Group or Agent (at most one) binds the run's scope; neither leaves it
	// unscoped. Both accept the selectors the agent CLI uses elsewhere.
	Group string `json:"group,omitempty"`
	Agent string `json:"agent,omitempty"`
	// ExpectedRef and TemplateRef (at most one) pin a start to the version the
	// caller reviewed. With neither the run takes the template's head.
	// ExpectedRef refuses the start with process_run_template_moved when the
	// head is no longer that version; TemplateRef runs that stored version of
	// templateId even though a newer one exists, and only the operator may ask
	// for that.
	ExpectedRef string `json:"expectedRef,omitempty"`
	TemplateRef string `json:"templateRef,omitempty"`
	// Task runs the process for a board task (its id): the run is scoped to
	// the task's group unless an agent is named, the task's text and id are
	// its task and task_ref params, the task card shows its progress, and its
	// end settles the task (process_run_task.go).
	Task string `json:"task,omitempty"`
	// Overseer sets the run's overseer at start (an agent selector, or
	// "operator"); empty takes the default: the group's lead, else whoever
	// started the run.
	Overseer string `json:"overseer,omitempty"`
}

type processRunOutcomeRequest struct {
	NodeID   string                `json:"nodeId,omitempty"`
	Outcome  engine.ProgramOutcome `json:"outcome"`
	ExitCode int                   `json:"exitCode"`
	Error    string                `json:"error,omitempty"`
	Note     string                `json:"note,omitempty"`
}

// processRunReissueRequest carries only the selector: which outstanding command
// the operator means. It stays optional so the single-command case needs no
// ceremony.
type processRunReissueRequest struct {
	NodeID string `json:"nodeId,omitempty"`
}

// processRunDecideRequest carries the verdict and the window it was formed
// against. Attempt stays optional: an authored decision opens exactly once and
// requires zero, so a client that predates the field keeps working, while a
// recurring plan-approval gate refuses a verdict that names any window but its
// current one.
type processRunDecideRequest struct {
	NodeID   string `json:"nodeId"`
	Verdict  string `json:"verdict"`
	Evidence string `json:"evidence,omitempty"`
	// Attempt is a pointer so an omitted window is told apart from window
	// zero: omitted, an authored decision takes its current window, which a
	// loop's decision moves on every round (tcl-eu70x9).
	Attempt *int `json:"attempt,omitempty"`
	// Outputs are what a person fills in when the node is a step they
	// perform and they finish it with a passing choice (its captures).
	Outputs map[string]string `json:"outputs,omitempty"`
}

type processRunResolveBlockedRequest struct {
	NodeID  string `json:"nodeId"`
	Attempt int    `json:"attempt"`
	Action  string `json:"action"`
	Note    string `json:"note,omitempty"`
}

func newProcessRunManager() *processRunManager {
	return &processRunManager{claims: make(map[string]*processRunClaim)}
}

func (m *processRunManager) claim(runID string) (*processRunClaim, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, false, errProcessRuntimeStopped
	}
	if _, exists := m.claims[runID]; exists {
		return nil, false, nil
	}
	if len(m.claims) >= processRunMaxClaims {
		return nil, false, errProcessRunCapacity
	}
	ctx, cancel := context.WithCancel(context.Background())
	workerCtx, cancelWorkers := context.WithCancel(ctx)
	claim := &processRunClaim{
		ctx: ctx, cancel: cancel,
		workerCtx: workerCtx, cancelWorkers: cancelWorkers,
		inputs:    make(chan *processRunInputRequest),
		gone:      make(chan struct{}),
		accounted: make(map[string]struct{}),
	}
	m.claims[runID] = claim
	m.wg.Add(1)
	return claim, true, nil
}

func (m *processRunManager) release(runID string, claim *processRunClaim) {
	claim.released.Do(func() {
		m.mu.Lock()
		if m.claims[runID] == claim {
			delete(m.claims, runID)
		}
		m.mu.Unlock()
		claim.cancelWorkers()
		claim.cancel()
		// Closed only after the claim is unreachable, so a decision sender that
		// observes it is guaranteed to find the run claimable on its retry.
		close(claim.gone)
		m.wg.Done()
	})
}

// liveClaim returns the current owner of a run, if any.
func (m *processRunManager) liveClaim(runID string) (*processRunClaim, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, false, errProcessRuntimeStopped
	}
	claim, ok := m.claims[runID]
	return claim, ok, nil
}

// accountedCommands reports which of a run's durable commands a live owner has
// taken responsibility for, and whether the run is claimed at all. It is a
// test-observation helper; production views use snapshotRunView so the durable
// record and this accounting cannot come from different claim lifetimes.
func (m *processRunManager) accountedCommands(runID string) (map[string]struct{}, bool) {
	m.mu.Lock()
	claim, ok := m.claims[runID]
	m.mu.Unlock()
	if !ok {
		return map[string]struct{}{}, false
	}
	return claim.accountedNodes(), true
}

// snapshotRunView reads one durable run and its in-memory ownership as a
// single observation. The manager lock pins the claim's lifetime, while the
// claim lock prevents a planning commit from making a command durable without
// including it in the copied accounting set.
//
// Holding both locks across the SQLite read is intentional. Bracketing the
// read with two independent accounting snapshots is not sufficient: a fast
// claim can be acquired, commit and resolve a command, and be released wholly
// between those snapshots, leaving the record read at the middle of that
// interval looking falsely abandoned.
func (m *processRunManager) snapshotRunView(runID string) (*db.ProcessRun, map[string]struct{}, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	claim, claimed := m.claims[runID]
	if claimed {
		claim.mu.Lock()
		defer claim.mu.Unlock()
	}

	record, err := db.GetProcessRun(runID)
	if err != nil {
		return nil, nil, false, err
	}
	accounted := make(map[string]struct{})
	if claimed {
		accounted = make(map[string]struct{}, len(claim.accounted))
		for nodeID := range claim.accounted {
			accounted[nodeID] = struct{}{}
		}
	}
	return record, accounted, claimed, nil
}

func (m *processRunManager) begin(runID string, start processRunStart) (bool, error) {
	return m.beginRun(runID, nil, start)
}

func (m *processRunManager) beginPrepared(run *executor.Run, start processRunStart) (bool, error) {
	if run == nil || run.ID() == "" {
		return false, executor.ErrInvalidRun
	}
	return m.beginRun(run.ID(), run, start)
}

func (m *processRunManager) beginRun(runID string, prepared *executor.Run, start processRunStart) (bool, error) {
	claim, acquired, err := m.claim(runID)
	if err != nil || !acquired {
		if err == nil && !acquired && start.mode != processRunResume {
			return false, errProcessRunClaimed
		}
		return false, err
	}
	release := true
	defer func() {
		if release {
			m.release(runID, claim)
		}
	}()

	// An orphaned run is parked for a human to re-scope: nothing — resume,
	// sweep, or operator input — may advance it until then. Canceling it is
	// the one input that still applies, since it only gives the run up.
	orphaned, err := processRunOrphaned(runID)
	if err != nil {
		return false, err
	}
	if orphaned && (start.mode != processRunApplyInput || !start.input.cancels()) {
		return false, errProcessRunOrphaned
	}
	// A paused run still records what arrives — outcomes, reports, verdicts —
	// but plans nothing new. A reissue IS a new command, so it waits too.
	// The planning gate makes this pause read and the planning below one step
	// against a concurrent pause (see processRunPauseGate).
	processRunPauseGate.RLock()
	planningGated := true
	ungatePlanning := func() {
		if planningGated {
			planningGated = false
			processRunPauseGate.RUnlock()
		}
	}
	defer ungatePlanning()
	paused, err := processRunPaused(runID)
	if err != nil {
		return false, err
	}
	if paused && start.mode == processRunReissue {
		return false, errProcessRunPaused
	}
	run := prepared
	if run == nil {
		run, err = executor.LoadRun(runID)
		if err != nil {
			return false, err
		}
	}
	if claim.ctx.Err() != nil {
		return false, errProcessRuntimeStopped
	}
	run.Hold(paused)
	run.SetProgramBounds(processProgramBoundsResolver(runID))

	var dispatches []*executor.Dispatch
	// committed records that this start already made a durable change. A
	// follow-on planning refusal must not then be reported as if that change
	// had failed.
	committed := false
	var fillErr error
	switch start.mode {
	case processRunResume:
		if run.Action().Kind == executor.ActionNeedsReconcile {
			return false, executor.ErrNeedsReconcile
		}
		dispatches, err = fillProcessRun(claim, run, processRunConcurrency)
	case processRunReissue:
		var reissued *executor.Dispatch
		reissued, err = claim.plan(func() (*executor.Dispatch, error) {
			return executor.Reissue(run, start.actor, start.selector)
		})
		if err == nil {
			committed = true
			dispatches = append(dispatches, reissued)
			var more []*executor.Dispatch
			more, fillErr = fillProcessRun(claim, run, processRunConcurrency-1)
			dispatches = append(dispatches, more...)
		}
	case processRunRecordOutcome:
		if err = executor.RecordOutcome(run, start.actor, start.selector, start.outcome); err == nil {
			committed = true
			dispatches, fillErr = fillProcessRun(claim, run, processRunConcurrency)
		}
	case processRunApplyInput:
		if err = start.input.apply(run, start.actor); err == nil {
			committed = true
			// The input itself committed atomically above. The sweep reaches
			// this run again even when a sibling branch is still awaiting its
			// own decision, because the runnable predicate admits a run whose
			// ready nodes outnumber its awaited obligations.
			dispatches, fillErr = fillProcessRun(claim, run, processRunConcurrency)
		}
	default:
		err = fmt.Errorf("unknown process run start mode")
	}
	ungatePlanning()
	if err != nil {
		return false, err
	}
	if fillErr != nil && (!committed || !errors.Is(fillErr, executor.ErrNeedsReconcile)) {
		return false, fillErr
	}
	// An input may have doomed the run while agents still hold attempts: they
	// are withdrawn here, by the owner, so the run can drain.
	withdrawDrainingAgentCommands(runID, run)
	dispatches = startProcessAgentDispatches(runID, run, dispatches)
	if len(dispatches) == 0 {
		if fillErr != nil {
			// Committed, but another branch still needs a human before anything
			// can be planned. The action succeeded; nothing started.
			return false, nil
		}
		if len(run.AgentCommands()) > 0 || len(run.WaitCommands()) > 0 {
			// Agent performers hold the run's slots, or are the only live work,
			// or a wait is. Their reports and the wait's timer, not a driver,
			// move the run next.
			return false, nil
		}
		if run.Held() && run.Action().Kind != executor.ActionNeedsReconcile {
			// Paused: the operator's resume, not a driver, moves the run next.
			return false, nil
		}
		switch run.Action().Kind {
		case executor.ActionNeedsReconcile:
			return false, executor.ErrNeedsReconcile
		case executor.ActionAwaitDecision, executor.ActionBlocked, executor.ActionAwaitPerformer, executor.ActionTerminal:
			// Parked on a human or an operator, or over. Nothing started, and
			// nothing is wrong: the run waits for its next external input.
			return false, nil
		default:
			return false, fmt.Errorf("process run did not become dispatchable, decision-blocked, or terminal")
		}
	}

	claim.run = run
	release = false
	go m.drive(runID, claim, dispatches)
	return true, nil
}

// fillProcessRun plans durable commands until capacity is used up or no ready
// task remains. Each one commits before its program is allowed to start, and
// each commit carries this claim's accounting with it; the ready branches it
// did not reach are simply left ready.
func fillProcessRun(claim *processRunClaim, run *executor.Run, capacity int) ([]*executor.Dispatch, error) {
	var dispatches []*executor.Dispatch
	// An outstanding agent command occupies a slot exactly like a running
	// program, so a wide fan-out never puts more performers to work at once
	// than programs. Callers count only the programs they have in flight.
	capacity -= len(run.AgentCommands())
	for range capacity {
		dispatch, err := claim.plan(func() (*executor.Dispatch, error) { return executor.Prepare(run) })
		if err != nil {
			return dispatches, err
		}
		if dispatch == nil {
			return dispatches, nil
		}
		dispatches = append(dispatches, dispatch)
	}
	return dispatches, nil
}

// startProcessAgentDispatches hands every agent command among pending to the
// performer dispatcher and returns the program dispatches left for workers. An
// agent command is not executed by this owner: its durable outbox entry is
// accounted for by its dispatch record, so the live permission is dropped.
func startProcessAgentDispatches(runID string, run *executor.Run, pending []*executor.Dispatch) []*executor.Dispatch {
	programs := pending[:0:0]
	agents, waits := false, false
	for _, dispatch := range pending {
		switch dispatch.Command().Kind {
		case engine.CommandAgent:
			executor.Abandon(run, dispatch)
			agents = true
			continue
		case engine.CommandHuman:
			// Never a worker's: a person's step waits on the person. The
			// executor grants none; this keeps one from ever running as a
			// program.
			executor.Abandon(run, dispatch)
		case engine.CommandWait:
			// A wait's timer record accounts for it (process_wait_steps.go).
			executor.Abandon(run, dispatch)
			waits = true
			continue
		}
		programs = append(programs, dispatch)
	}
	if agents {
		kickProcessAgentDispatch(runID)
	}
	if waits {
		kickProcessWaits()
	}
	return programs
}

// drive is the run's single state owner. It is the ONLY goroutine that touches
// the executor.Run, the checkpoint, or the store for this run: workers execute
// immutable dispatch values and report back here, and decisions arrive here as
// typed requests rather than as a second writer.
//
// It exits when nothing is in flight — a run parked purely on humans is not
// claimed, so the ordinary load/claim path serves it.
func (m *processRunManager) drive(runID string, claim *processRunClaim, dispatches []*executor.Dispatch) {
	defer m.release(runID, claim)
	// Capacity covers every worker this owner can ever have in flight, so a
	// worker's single send never blocks and no worker can outlive the loop.
	results := make(chan processRunProgramResult, processRunConcurrency)
	inFlight := 0
	start := func(pending []*executor.Dispatch) {
		pending = startProcessAgentDispatches(runID, claim.run, pending)
		for _, dispatch := range pending {
			// Authorize the command this dispatch actually executes, not the one
			// a run-level view happens to surface first: the outbox is plural, so
			// the two only coincide while a single command is in flight.
			command := dispatch.Command()
			authorization, ok := claim.run.AuthorizationFor(command.Program.Profile)
			if command.Kind == engine.CommandMessage {
				// A message runs no program: no program profile authorizes it.
				authorization, ok = executor.Authorization{RunID: runID}, true
			}
			if !ok {
				// Creation refuses this shape, but an old/future malformed row
				// must still fail closed. Dropping the live permission makes the
				// durable command explicitly reconcilable on the next load.
				slog.Warn("process runtime: persisted program authorization missing",
					"run", runID, "node", command.NodeID, "profile", command.Program.Profile)
				executor.Abandon(claim.run, dispatch)
				continue
			}
			if err := executor.Claim(claim.run, dispatch, authorization); err != nil {
				slog.Warn("process runtime: dispatch permission is not live",
					"run", runID, "node", command.NodeID, "error", err)
				executor.Abandon(claim.run, dispatch)
				continue
			}
			inFlight++
			go func() {
				result, err := processProgramPerform(claim.workerCtx, dispatch)
				results <- processRunProgramResult{dispatch: dispatch, result: result, err: err}
			}()
		}
	}
	start(dispatches)

	for inFlight > 0 {
		var pending []*executor.Dispatch
		select {
		case result := <-results:
			inFlight--
			if next := m.observeProcessRunResult(runID, claim, result); next != nil {
				pending = append(pending, next)
			}
		case request := <-claim.inputs:
			// The owner is the single writer, so an operator input racing a
			// program result is serialized here rather than by a lock: whichever
			// the select takes first commits first, and the loser sees the state
			// the winner left behind.
			//
			// The orphan gate applies here as in beginRun, so an input is not
			// accepted merely because programs happened to still be in flight.
			if !request.input.cancels() {
				if orphaned, err := processRunOrphaned(runID); err != nil || orphaned {
					if err == nil {
						err = errProcessRunOrphaned
					}
					request.reply <- err
					break
				}
			}
			applyErr := request.input.apply(claim.run, request.actor)
			request.reply <- applyErr
			// An operator cancel dooms the run from HERE rather than from an
			// observation, so it needs the same best-effort sibling stop the
			// observation path does. Asking the run, not the input, keeps the
			// two paths on one rule. The killed programs still come back as
			// ordinary observations, so nothing is lost or assumed.
			if applyErr == nil && claim.run.Draining() {
				claim.cancelWorkers()
				withdrawDrainingAgentCommands(runID, claim.run)
			}
		}
		// Work already planned runs to its observation, but an owner whose
		// run lost its scope target plans nothing further.
		if orphaned, err := processRunOrphaned(runID); err != nil || orphaned {
			if err != nil {
				slog.Warn("process runtime: scope check failed; not planning", "run", runID, "error", err)
			}
			start(pending)
			continue
		}
		// fillProcessRun already counts outstanding agent commands, so only the
		// pending programs take a slot here.
		pendingPrograms := 0
		for _, dispatch := range pending {
			if !dispatch.Command().Kind.External() {
				pendingPrograms++
			}
		}
		ungate := gateProcessRunPlanning(runID, claim.run)
		more, err := fillProcessRun(claim, claim.run, processRunConcurrency-inFlight-pendingPrograms)
		ungate()
		if err != nil && !errors.Is(err, executor.ErrNeedsReconcile) {
			slog.Warn("process runtime: planning stopped", "run", runID, "error", err)
		}
		start(append(pending, more...))
	}
}

// observeProcessRunResult commits one worker's outcome and returns the single
// command that observation atomically planned, if any.
func (m *processRunManager) observeProcessRunResult(runID string, claim *processRunClaim, result processRunProgramResult) *executor.Dispatch {
	if result.err != nil {
		// No observation exists, and the program may well have run. Dropping the
		// permission leaves the durable command outstanding and explicitly
		// reconcilable — the honest cold-load shape — rather than guessing.
		slog.Warn("process runtime: program produced no observation", "run", runID,
			"node", result.dispatch.Command().NodeID, "error", result.err)
		executor.Abandon(claim.run, result.dispatch)
		return nil
	}
	ungate := gateProcessRunPlanning(runID, claim.run)
	next, err := claim.plan(func() (*executor.Dispatch, error) {
		return executor.Observe(claim.run, result.dispatch, result.result)
	})
	ungate()
	// Best-effort sibling cancellation, decided on the run rather than on this
	// observation: with authored retries a failed program is ordinarily just one
	// attempt ending, and the branch is re-readied for the next one. Cancelling
	// then would kill the siblings AND — because workerCtx is never reinstated —
	// every retry the run went on to plan. It is asked after the commit, so the
	// answer reflects a budget the observation may itself have exhausted.
	if claim.run.Draining() {
		// The killed programs still come back as ordinary observations, so
		// nothing is lost or assumed.
		claim.cancelWorkers()
		withdrawDrainingAgentCommands(runID, claim.run)
	}
	if err != nil {
		// The worker is gone either way, so this branch can no longer be
		// accounted for in memory. Dropping the permission is what stops the
		// owner from planning past an outcome nobody committed.
		slog.Warn("process runtime: observation not durable", "run", runID,
			"node", result.dispatch.Command().NodeID, "error", err)
		executor.Abandon(claim.run, result.dispatch)
		return nil
	}
	return next
}

// submit routes one authenticated operator input to whoever currently owns the
// run: the live claim's owner while programs are executing, or a fresh claim of
// our own when nothing is driving it. A run whose siblings are mid-program is
// exactly the case that used to be refused for as long as those programs ran,
// and a blocked resolution needs the same routing for the same reason — the
// branch that is parked is rarely the only branch.
// started reports whether the run is being actively driven afterwards, which
// for the live-owner path it already was.
func (m *processRunManager) submit(runID, actor string, input processRunInput) (started bool, err error) {
	for range processRunInputAttempts {
		claim, live, err := m.liveClaim(runID)
		if err != nil {
			return false, err
		}
		if live {
			if err, delivered := claim.submitInput(actor, input); delivered {
				return err == nil, err
			}
			// The claim was released between the lookup and the send, so the run
			// is ours to take on the next pass.
			continue
		}
		started, err := m.begin(runID, processRunStart{mode: processRunApplyInput, actor: actor, input: input})
		if !errors.Is(err, errProcessRunClaimed) {
			return started, err
		}
	}
	return false, errProcessRunClaimed
}

func (m *processRunManager) shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.stopped = true
	claims := make([]*processRunClaim, 0, len(m.claims))
	for _, claim := range m.claims {
		claims = append(claims, claim)
	}
	m.mu.Unlock()
	for _, claim := range claims {
		claim.cancel()
	}
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		// A run that just ended settles its board task first.
		executor.WaitTerminalHooks()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func startProcessRunRuntime(stop <-chan struct{}) {
	go runProcessWaitLoop(stop)
	go func() {
		sweepProcessRuns()
		// A restart puts up what runs wait on a person for and lacks a card.
		sweepProcessWaitingCards()
		// A restart rediscovers every in-flight agent dispatch here.
		sweepProcessAgentDispatches()
		ticker := time.NewTicker(processRunFallbackInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				sweepProcessRuns()
				sweepProcessAgentDispatches()
				sweepProcessConcerns()
				sweepProcessStuckSignals()
				reapProcessSpawnedPerformers()
				kickProcessWaits()
			}
		}
	}()
}

// sweepProcessRuns loads at most one ID-only store page. SQLite excludes
// terminal and outstanding-command rows before the reconstruction boundary, so
// the periodic fallback never materializes aggregate snapshots/checkpoints or
// repeatedly prepares definitions awaiting human reconciliation.
func sweepProcessRuns() {
	if count, err := db.OrphanProcessRunsWithMissingScope(); err != nil {
		slog.Warn("process runtime: scope orphan sweep failed", "error", err)
	} else if count > 0 {
		slog.Info("process runtime: orphaned runs whose scope target is gone", "runs", count)
	}
	processRuns.mu.Lock()
	after := processRuns.sweepCursor
	processRuns.mu.Unlock()
	runIDs, next, err := db.ListRunnableProcessRunIDs(after, db.MaxProcessRunReadPage)
	if err != nil {
		slog.Warn("process runtime: active-run sweep failed", "error", err)
		return
	}
	processRuns.mu.Lock()
	processRuns.sweepCursor = next
	processRuns.mu.Unlock()
	for _, runID := range runIDs {
		if _, err := processRuns.begin(runID, processRunStart{mode: processRunResume}); err != nil &&
			!errors.Is(err, executor.ErrNeedsReconcile) && !errors.Is(err, errProcessRuntimeStopped) {
			slog.Warn("process runtime: active run did not start", "run", runID, "error", err)
		}
	}
}

func handleProcessRuns(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleProcessRunList(w, r)
	case http.MethodPost:
		handleProcessRunCreate(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "method not allowed")
	}
}

func handleProcessRunList(w http.ResponseWriter, r *http.Request) {
	// A member lists its group's runs (?group=) under groups.resources.read.
	// Authorize before the filters resolve, so a miss tells an unauthorized
	// caller nothing about which groups or agents exist.
	group := ""
	if ref := strings.TrimSpace(r.URL.Query().Get("group")); ref != "" {
		if g, err := core.ResolveGroupToken(ref); err == nil && g != nil && !g.IsArchived() {
			group = g.Name
		}
	}
	if _, ok := requireGroupResourceAccess(w, r, PermProcessRunsRead, group, "", false); !ok {
		return
	}
	filter, ok := processRunListFilter(w, r)
	if !ok {
		return
	}
	limit := processRunListDefault
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > db.MaxProcessRunReadPage {
			writeError(w, http.StatusBadRequest, "process_run_limit", fmt.Sprintf("limit must be 1..%d", db.MaxProcessRunReadPage))
			return
		}
		limit = parsed
	}
	after := strings.TrimSpace(r.URL.Query().Get("after"))
	runs, err := db.ListProcessRunSummaries(after, limit, filter)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	views := make([]processRunSummaryView, 0, len(runs))
	for i := range runs {
		var failure *engine.StepFailure
		if runs[i].FailedNode != "" {
			failure = &engine.StepFailure{NodeID: runs[i].FailedNode, Reason: runs[i].FailureReason}
		}
		views = append(views, processRunSummaryView{
			ID: runs[i].ID, TemplateRef: runs[i].TemplateRef, Failure: failure,
			Status: engine.RunStatus(runs[i].Status), StateVersion: runs[i].StateVersion,
			Scope:     processRunScopeViewOf(runs[i].Scope),
			Paused:    processRunPauseViewOf(runs[i].Scope),
			MadeBy:    runs[i].Scope.MadeBy.View(),
			CreatedAt: runs[i].CreatedAt, UpdatedAt: runs[i].UpdatedAt,
		})
	}
	next := ""
	if len(runs) == limit {
		next = runs[len(runs)-1].ID
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"runs": views, "next": next})
}

func handleProcessRunCreate(w http.ResponseWriter, r *http.Request) {
	var request processRunCreateRequest
	if err := decodeProcessRuntimeRequest(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "process_run_request", err.Error())
		return
	}
	// process_template scopes match the stable user-authored template id from
	// templateId, not the current immutable version ref. This keeps grants
	// expressible through the same identifier operators use to create runs and
	// lets them survive routine template version updates.
	templateID := strings.TrimSpace(request.TemplateID)
	if id := strings.TrimSpace(request.Task); id != "" {
		defer lockProcessRunTask(id)()
	}
	task, ok := resolveProcessRunTask(w, r, &request, true)
	if !ok {
		return
	}
	caller, scope, ok := authorizeProcessRunCreate(w, r, request, templateID)
	if !ok {
		return
	}
	if task != nil {
		if !processRunTaskScopeFits(w, task, scope) {
			return
		}
		scope.TaskID = task.ID
	}
	// A grant to start a template covers what its editors made current. Going
	// back to an older version is the operator's call, not an agent's.
	if caller != "" && strings.TrimSpace(request.TemplateRef) != "" {
		writeError(w, http.StatusForbidden, "process_run_version", "only the operator can start an older version of a template")
		return
	}
	setAuditDetail(r, processRunCreateAuditDetail(request))
	actor, err := processTemplateAuthor(caller)
	if err != nil {
		writeError(w, http.StatusForbidden, "process_run_actor", err.Error())
		return
	}
	overseer, err := processOverseerRefOf(request.Overseer)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "process_overseer", err.Error())
		return
	}
	// Overseeing a run lets an agent read, pause, resume and reassign it, so
	// naming anyone but yourself is process.runs.manage, as it is later.
	if caller != "" && overseer != "" && overseer != processAgentRef(peerAgentID(caller)) {
		if _, ok := requirePermission(w, r, PermProcessRunsManage); !ok {
			return
		}
	}
	startProcessRunAs(w, r, request, string(actor), scope)
}

// startProcessRunAs creates and starts an authorized run that actor owns, and
// writes the created run's view.
func startProcessRunAs(w http.ResponseWriter, r *http.Request, request processRunCreateRequest, actor string, scope db.ProcessRunScope) {
	scope.Owner = actor
	run, warnings, err := createProcessRun(r.Context(), request, actor, scope, changeByOf(r),
		savesUnstartable(r) || !strings.HasPrefix(actor, "agent:"))
	var stuck *core.ProcessUnstartableError
	if errors.As(err, &stuck) {
		// Nothing is created yet: once more, when the operator says so.
		if _, ok := asksToSaveUnstartable(w, r, stuck.Unstartable,
			"A run of the process "+strconv.Quote(strings.TrimSpace(request.TemplateID))+" in the group "+core.GroupNameByID(scope.GroupID)+"."); !ok {
			return
		}
		run, warnings, err = createProcessRun(r.Context(), request, actor, scope, changeByOf(r), true)
	}
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	// The overseer is set before the run is first driven, so nothing it
	// raises can reach the default overseer first.
	if ref, _ := processOverseerRefOf(request.Overseer); ref != "" {
		if _, err := db.SetProcessRunOverseer(run.ID(), ref, actor); err != nil {
			slog.Warn("process runtime: set the overseer of a new run", "run", run.ID(), "error", err)
		}
	}
	if _, err := processRuns.beginPrepared(run, processRunStart{mode: processRunResume}); err != nil {
		// Persistence already succeeded, so creation must remain a successful,
		// idempotent-looking response. SQLite keeps the runnable checkpoint for
		// a later bounded sweep; reporting failure here invites a retry that
		// creates a second generated run with duplicate effects.
		slog.Warn("process runtime: created run deferred", "run", run.ID(), "error", err)
	}
	view, err := loadProcessRunView(run.ID())
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	view.Warnings = warnings
	writeProcessJSON(w, http.StatusCreated, view)
}

func processRunCreateAuditDetail(request processRunCreateRequest) string {
	profiles, _ := json.Marshal(request.AuthorizeProgramProfiles)
	detail := "template: " + strings.TrimSpace(request.TemplateID) + ", authorized profiles: " + string(profiles)
	if group := strings.TrimSpace(request.Group); group != "" {
		detail += ", group: " + stripControl(group)
	}
	if bound := strings.TrimSpace(request.Agent); bound != "" {
		detail += ", agent: " + stripControl(bound)
	}
	if pinned := strings.TrimSpace(request.TemplateRef); pinned != "" {
		detail += ", version: " + stripControl(pinned)
	}
	if overseer := strings.TrimSpace(request.Overseer); overseer != "" {
		detail += ", overseer: " + stripControl(overseer)
	}
	return detail
}

func handleProcessRun(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireProcessRunRead(w, r, r.PathValue("id")); !ok {
		return
	}
	view, err := loadProcessRunView(r.PathValue("id"))
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	writeProcessJSON(w, http.StatusOK, view)
}

func handleProcessRunEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireProcessRunRead(w, r, r.PathValue("id")); !ok {
		return
	}
	after := int64(0)
	if raw := strings.TrimSpace(r.URL.Query().Get("after")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "process_run_after", "after must be a non-negative sequence")
			return
		}
		after = parsed
	}
	limit := processRunEventListDefault
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > processRunEventListMax {
			writeError(w, http.StatusBadRequest, "process_run_limit",
				fmt.Sprintf("limit must be 1..%d", processRunEventListMax))
			return
		}
		limit = parsed
	}
	runID := r.PathValue("id")
	events, err := db.ListProcessRunEvents(runID, after, limit+1)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	if len(events) == 0 {
		// The evidence reader intentionally returns an empty page for both an
		// existing run and an unknown run. Preserve that store contract while
		// giving the HTTP surface the same stable 404 as the nearby run read.
		if _, err := db.GetProcessRun(runID); err != nil {
			writeProcessRuntimeError(w, err)
			return
		}
	}
	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
	}
	views := make([]processRunEventView, 0, len(events))
	for i := range events {
		views = append(views, processRunEventView{
			Sequence: events[i].Sequence, OccurredAt: events[i].OccurredAt,
			NodeID: events[i].NodeID, Kind: events[i].Kind,
			Payload: events[i].PayloadJSON, Actor: events[i].Actor,
		})
	}
	var next int64
	if hasMore {
		next = events[len(events)-1].Sequence
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"events": views, "next": next})
}

// handleProcessRunResume releases an operator pause, if any, and then resumes
// (or ticks) the run.
func handleProcessRunResume(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireProcessRunSteward(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if err := decodeEmptyProcessRuntimeRequest(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "process_run_request", err.Error())
		return
	}
	actor, err := processRequestActor(r, caller)
	if err != nil {
		writeError(w, http.StatusForbidden, "process_run_actor", err.Error())
		return
	}
	runID := r.PathValue("id")
	setAuditDetail(r, "run: "+runID)
	unpaused, err := releaseProcessRunPause(strings.TrimSpace(runID), string(actor), changeByOf(r))
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	started, err := resumeProcessRun(runID, unpaused)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	view, err := loadProcessRunView(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	writeProcessJSON(w, http.StatusAccepted, map[string]any{"started": started, "unpaused": unpaused, "run": view})
}

func handleProcessRunReissue(w http.ResponseWriter, r *http.Request) {
	caller, ok := requirePermission(w, r, PermProcessRunsManage)
	if !ok {
		return
	}
	var request processRunReissueRequest
	if err := decodeProcessRuntimeRequest(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "process_run_request", err.Error())
		return
	}
	actor, err := processRequestActor(r, caller)
	if err != nil {
		writeError(w, http.StatusForbidden, "process_run_actor", err.Error())
		return
	}
	runID := r.PathValue("id")
	selector := strings.TrimSpace(request.NodeID)
	setAuditDetail(r, "run: "+runID+", command node: "+stripControl(selector))
	started, err := processRuns.begin(runID, processRunStart{
		mode: processRunReissue, actor: string(actor), selector: selector,
	})
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	view, err := loadProcessRunView(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	writeProcessJSON(w, http.StatusAccepted, map[string]any{"started": started, "run": view})
}

func handleProcessRunRecordOutcome(w http.ResponseWriter, r *http.Request) {
	caller, ok := requirePermission(w, r, PermProcessRunsManage)
	if !ok {
		return
	}
	var request processRunOutcomeRequest
	if err := decodeProcessRuntimeRequest(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "process_run_outcome", err.Error())
		return
	}
	if request.Outcome != engine.ProgramSucceeded && request.Outcome != engine.ProgramFailed {
		writeError(w, http.StatusUnprocessableEntity, "process_run_outcome", "outcome must be succeeded or failed")
		return
	}
	if len(request.Error) > executor.MaxProgramErrorBytes || !utf8.ValidString(request.Error) || len(request.Note) > db.MaxProcessRunEventActor*16 || !utf8.ValidString(request.Note) {
		writeError(w, http.StatusUnprocessableEntity, "process_run_outcome", "error or note exceeds its bounded UTF-8 limit")
		return
	}
	actor, err := processRequestActor(r, caller)
	if err != nil {
		writeError(w, http.StatusForbidden, "process_run_actor", err.Error())
		return
	}
	runID := r.PathValue("id")
	selector := strings.TrimSpace(request.NodeID)
	setAuditDetail(r, "run: "+runID+", command node: "+stripControl(selector)+
		", outcome: "+stripControl(string(request.Outcome)))
	outcome := executor.RecordedOutcome{Outcome: request.Outcome, ExitCode: request.ExitCode, Error: request.Error, Note: request.Note}
	started, err := processRuns.begin(runID, processRunStart{
		mode: processRunRecordOutcome, actor: string(actor), selector: selector, outcome: outcome,
	})
	if errors.Is(err, errProcessRunClaimed) {
		// A live owner is driving sibling programs. Its executing programs are
		// never reconcilable, so routing the outcome through the owner can only
		// settle an agent command: human preemption of a performer.
		started, err = processRuns.submit(runID, string(actor), processRunInput{
			outcome: &processRunOutcomeInput{selector: selector, outcome: outcome}})
		if errors.Is(err, executor.ErrNoReconciliation) {
			// The selected command is a program the owner is executing: it is
			// not the operator's to settle while the run is claimed.
			err = errProcessRunClaimed
		}
	}
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	view, err := loadProcessRunView(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	writeProcessJSON(w, http.StatusAccepted, map[string]any{"started": started, "run": view})
}

// handleProcessRunDecide records one manual decision verdict. The input is
// bound to the awaited decision node, the window it was formed against, and the
// durable state-version CAS, so duplicate, stale, wrong-node, wrong-attempt, and
// concurrent attempts are refused; the actor is always the authenticated caller,
// never request content.
//
// It succeeds while sibling branches are mid-program: the verdict is routed to
// the run's live owner instead of being refused because the run is claimed.
func handleProcessRunDecide(w http.ResponseWriter, r *http.Request) {
	caller, ok := requirePermission(w, r, PermProcessRunsManage)
	if !ok {
		return
	}
	var request processRunDecideRequest
	if err := decodeProcessRuntimeRequest(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "process_run_request", err.Error())
		return
	}
	actor, err := processRequestActor(r, caller)
	if err != nil {
		writeError(w, http.StatusForbidden, "process_run_actor", err.Error())
		return
	}
	runID := r.PathValue("id")
	// The detail records the attempt (including refused input), so the raw
	// request fields are neutralized before they reach the audit row.
	attempt, attemptDetail := 0, "current"
	if request.Attempt != nil {
		attempt, attemptDetail = *request.Attempt, strconv.Itoa(*request.Attempt)
	}
	setAuditDetail(r, "run: "+runID+", decision node: "+stripControl(request.NodeID)+
		", verdict: "+stripControl(request.Verdict)+
		", attempt: "+attemptDetail)
	started, err := processRuns.submit(runID, string(actor), processRunInput{
		decision: &executor.DecisionInput{
			NodeID: request.NodeID, Verdict: request.Verdict,
			Evidence: request.Evidence, Attempt: attempt, CurrentWindow: request.Attempt == nil,
			Outputs: request.Outputs,
		}})
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	view, err := loadProcessRunView(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	writeProcessJSON(w, http.StatusAccepted, map[string]any{"started": started, "run": view})
}

// handleProcessRunResolveBlocked records one operator resolution — retry, skip,
// or cancel — for a parked branch. The input is bound to the exact blocked
// identity (node id plus the attempt that exhausted the budget) and the durable
// state-version CAS, so duplicate, stale, wrong-node, wrong-attempt, and
// concurrent attempts are refused; the actor is always the authenticated
// caller, never request content.
//
// Like a decision it succeeds while sibling branches are mid-program, because
// it is routed to the run's live owner rather than refused as claimed.
func handleProcessRunResolveBlocked(w http.ResponseWriter, r *http.Request) {
	caller, ok := requirePermission(w, r, PermProcessRunsManage)
	if !ok {
		return
	}
	var request processRunResolveBlockedRequest
	if err := decodeProcessRuntimeRequest(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "process_run_request", err.Error())
		return
	}
	actor, err := processRequestActor(r, caller)
	if err != nil {
		writeError(w, http.StatusForbidden, "process_run_actor", err.Error())
		return
	}
	runID := r.PathValue("id")
	// The detail records the attempt, including refused input, so the raw
	// request fields are neutralized before they reach the audit row.
	setAuditDetail(r, "run: "+runID+", blocked node: "+stripControl(request.NodeID)+
		", attempt: "+strconv.Itoa(request.Attempt)+", action: "+stripControl(request.Action))
	started, err := processRuns.submit(runID, string(actor), processRunInput{
		resolution: &executor.ResolutionInput{
			NodeID: request.NodeID, Attempt: request.Attempt,
			Action: engine.ResolutionAction(request.Action), Note: request.Note,
		}})
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	view, err := loadProcessRunView(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	writeProcessJSON(w, http.StatusAccepted, map[string]any{"started": started, "run": view})
}

// stripControl drops control characters from untrusted request text before it
// is embedded in a human-facing audit detail line.
func stripControl(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}

// errProcessRunTemplateMoved refuses a start pinned with expectedRef once the
// template has a newer version, so the caller can choose between the two.
var errProcessRunTemplateMoved = errors.New("process template has a newer version")

// processRunTemplateRef is the version a start runs: the head, unless the
// request pinned one. The start's permission is scoped by templateId, so a
// pinned version has to be one of that template's own.
func processRunTemplateRef(request processRunCreateRequest, templateID, headRef string) (string, error) {
	expected := strings.TrimSpace(request.ExpectedRef)
	pinned := strings.TrimSpace(request.TemplateRef)
	if expected != "" && pinned != "" {
		return "", fmt.Errorf("%w: expectedRef and templateRef are mutually exclusive", db.ErrProcessRunInvalid)
	}
	if expected != "" && expected != headRef {
		return "", fmt.Errorf("%w: head is %s, not %s", errProcessRunTemplateMoved, headRef, expected)
	}
	if pinned == "" {
		return headRef, nil
	}
	if id, _, ok := strings.Cut(pinned, "@sha256:"); !ok || id != templateID {
		return "", fmt.Errorf("%w: templateRef is not a version of %s", db.ErrProcessRunInvalid, templateID)
	}
	return pinned, nil
}

func createProcessRun(ctx context.Context, request processRunCreateRequest, actor string, scope db.ProcessRunScope, by db.ChangeBy, stuckToo bool) (_ *executor.Run, warnings []string, _ error) {
	templateID := strings.TrimSpace(request.TemplateID)
	if templateID == "" {
		return nil, nil, fmt.Errorf("%w: templateId is required", db.ErrProcessRunInvalid)
	}
	fs, err := store.NewFS(processStoreRoot())
	if err != nil {
		return nil, nil, err
	}
	head, err := fs.GetTemplateHead(ctx, templateID)
	if err != nil {
		return nil, nil, err
	}
	templateRef, err := processRunTemplateRef(request, templateID, head.Ref)
	if err != nil {
		return nil, nil, err
	}
	stored, err := fs.GetTemplate(ctx, templateRef)
	if err != nil {
		return nil, nil, err
	}
	// Subprocess template references are pinned and embedded here, once: the
	// run snapshot then carries every body it executes, so preparation and a
	// cold load never read the template store again.
	tmpl, err := model.ResolveSubprocessRefs(stored, processSubprocessResolver(ctx, fs))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", db.ErrProcessRunInvalid, err)
	}
	params := request.Params
	if params == nil {
		params = map[string]string{}
	}
	definition, err := engine.Prepare(tmpl, params)
	if err != nil {
		return nil, nil, err
	}
	warnings, refused, err := processStartWarnings(definition, scope, actor)
	if err != nil {
		return nil, nil, err
	}
	if refused != nil && !stuckToo {
		return nil, nil, &core.ProcessUnstartableError{Unstartable: refused}
	}
	authorizations, err := normalizeProcessRunAuthorizations(request.AuthorizeProgramProfiles)
	if err != nil {
		return nil, nil, err
	}
	if missing := missingProcessProgramAuthorizations(tmpl, authorizations); len(missing) > 0 {
		return nil, nil, &processProgramAuthorizationError{Profiles: missing}
	}
	runID := strings.TrimSpace(request.ID)
	if runID == "" {
		runID = db.NewProcessRunID()
	}
	checkpoint, err := engine.Initialize(runID, definition)
	if err != nil {
		return nil, nil, err
	}
	snapshot, err := model.CanonicalSemanticJSON(tmpl)
	if err != nil {
		return nil, nil, err
	}
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		return nil, nil, err
	}
	authorizationsJSON, err := json.Marshal(authorizations)
	if err != nil {
		return nil, nil, err
	}
	checkpointJSON, err := json.Marshal(checkpoint)
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(struct {
		TemplateRef           string   `json:"templateRef"`
		ProgramAuthorizations []string `json:"programAuthorizations"`
		ScopeKind             string   `json:"scopeKind"`
		ScopeGroupID          int64    `json:"scopeGroupId,omitempty"`
		ScopeAgentID          string   `json:"scopeAgentId,omitempty"`
	}{TemplateRef: templateRef, ProgramAuthorizations: authorizations,
		ScopeKind: scope.Kind, ScopeGroupID: scope.GroupID, ScopeAgentID: scope.AgentID})
	if err != nil {
		return nil, nil, err
	}
	record := &db.ProcessRun{
		ID: runID, TemplateRef: templateRef, TemplateSnapshotJSON: snapshot,
		ParamsJSON: paramsJSON, ProgramAuthorizationsJSON: authorizationsJSON,
		Status: string(checkpoint.Status), StateVersion: db.InitialProcessRunStateVersion,
		CheckpointJSON: checkpointJSON, Scope: scope,
	}
	createdAt := time.Now().UTC()
	initialEvents := []db.ProcessRunEvent{{
		Sequence: 1, OccurredAt: createdAt, Kind: "run_created",
		PayloadJSON: payload, Actor: actor,
	}}
	// A template whose entry node is a decision is parked on a human from the
	// moment it is created, so the obligation has to be announced here: no
	// engine advance will ever produce the evidence row for it. The caller
	// asked for a run, not for this obligation — initialization created it —
	// so it carries the same engine actor a downstream obligation would.
	for _, obligation := range checkpoint.AwaitingDecisions {
		awaited, err := json.Marshal(struct {
			NodeID string `json:"nodeId"`
		}{NodeID: obligation.NodeID})
		if err != nil {
			return nil, nil, err
		}
		initialEvents = append(initialEvents, db.ProcessRunEvent{
			Sequence: int64(len(initialEvents)) + 1, OccurredAt: createdAt, NodeID: obligation.NodeID,
			Kind: "decision_awaited", PayloadJSON: awaited, Actor: executor.EngineActor,
		})
	}
	err = db.CreateProcessRun(db.ProcessRunCreate{
		ID: record.ID, TemplateRef: record.TemplateRef, TemplateSnapshotJSON: record.TemplateSnapshotJSON,
		ParamsJSON: record.ParamsJSON, ProgramAuthorizationsJSON: record.ProgramAuthorizationsJSON,
		Status: record.Status, CheckpointJSON: record.CheckpointJSON,
		Scope: record.Scope, InitialEvents: initialEvents, By: by,
	})
	if err != nil {
		return nil, nil, err
	}
	run, err := executor.LoadPreparedRun(record, definition)
	return run, warnings, err
}

type processProgramAuthorizationError struct{ Profiles []string }

func (e *processProgramAuthorizationError) Error() string {
	profiles := make([]string, len(e.Profiles))
	for i, profile := range e.Profiles {
		if profile == "" {
			profiles[i] = "<empty>"
		} else {
			profiles[i] = profile
		}
	}
	return "program profiles require explicit authorization: " + strings.Join(profiles, ", ")
}

func normalizeProcessRunAuthorizations(profiles []string) ([]string, error) {
	if len(profiles) > db.MaxProcessRunAuthorizationProfiles {
		return nil, fmt.Errorf("%w: too many program authorization profiles", db.ErrProcessRunInvalid)
	}
	normalized := append([]string{}, profiles...)
	slices.Sort(normalized)
	for i, profile := range normalized {
		if len(profile) > db.MaxProcessRunAuthorizationProfile || !utf8.ValidString(profile) {
			return nil, fmt.Errorf("%w: invalid program authorization profile", db.ErrProcessRunInvalid)
		}
		if i > 0 && profile == normalized[i-1] {
			return nil, fmt.Errorf("%w: duplicate program authorization profile %q", db.ErrProcessRunInvalid, profile)
		}
	}
	return normalized, nil
}

// processSubprocessResolver loads a referenced subprocess template from the
// store: the pinned version when one is authored, the head otherwise.
func processSubprocessResolver(ctx context.Context, fs *store.FS) model.TemplateResolver {
	return func(id, version string) (*model.Template, string, error) {
		ref := id + "@" + version
		if version == "" {
			head, err := fs.GetTemplateHead(ctx, id)
			if err != nil {
				return nil, "", err
			}
			ref = head.Ref
		}
		tmpl, err := fs.GetTemplate(ctx, ref)
		if err != nil {
			return nil, "", err
		}
		return tmpl, strings.TrimPrefix(ref, id+"@"), nil
	}
}

func missingProcessProgramAuthorizations(tmpl *model.Template, authorized []string) []string {
	allowed := make(map[string]struct{}, len(authorized))
	for _, profile := range authorized {
		allowed[profile] = struct{}{}
	}
	missingSet := make(map[string]struct{})
	require := func(performer *model.Performer) {
		if performer == nil || performer.Kind != model.PerformerProgram {
			return
		}
		if _, ok := allowed[performer.Profile]; !ok {
			missingSet[performer.Profile] = struct{}{}
		}
	}
	// WalkNodes descends into subprocess bodies: their programs run as part of
	// this run, so they need the same authorization up front.
	model.WalkNodes(tmpl, func(_ string, node model.Node) {
		// A wait's check may be a program, run once per check.
		if node.Type == model.NodeTypeWait && node.Wait != nil && node.Wait.Check != nil {
			require(node.Wait.Check.Performer)
			return
		}
		if node.Type != model.NodeTypeTask {
			return
		}
		// A compound task dispatches one program per derived stage, not just the
		// parent's do performer, so every stage profile has to be authorized
		// before the run exists. Missing one would otherwise surface as a stage
		// that cannot be claimed halfway through a run the operator already
		// believed they had approved.
		require(node.Performer)
		if node.Plan != nil {
			require(&node.Plan.Performer)
		}
		for index := range node.Checks {
			require(&node.Checks[index].Performer)
		}
		if node.Review != nil {
			require(&node.Review.Performer)
		}
	})
	missing := make([]string, 0, len(missingSet))
	for profile := range missingSet {
		missing = append(missing, profile)
	}
	slices.Sort(missing)
	return missing
}

// loadProcessRunView reads the durable record and live-owner accounting under
// one synchronization boundary. Neither source alone can distinguish an
// executing command from an abandoned one.
func loadProcessRunView(runID string) (processRunView, error) {
	runID = strings.TrimSpace(runID)
	record, accounted, claimed, err := processRuns.snapshotRunView(runID)
	if err != nil {
		return processRunView{}, err
	}
	return processRunViewOf(record, accounted, claimed)
}

func processRunViewOf(record *db.ProcessRun, accounted map[string]struct{}, claimed bool) (processRunView, error) {
	return processRunViewWith(record, accounted, claimed, newProcessLiveness())
}

// processRunViewWith is processRunViewOf sharing one liveness read across the
// runs a caller projects.
func processRunViewWith(record *db.ProcessRun, accounted map[string]struct{}, claimed bool, live processLiveness) (processRunView, error) {
	var checkpoint engine.Checkpoint
	if err := record.DecodeCheckpoint(&checkpoint); err != nil {
		return processRunView{}, err
	}
	var params map[string]string
	if err := record.DecodeParams(&params); err != nil {
		return processRunView{}, err
	}
	var authorizations []string
	if err := record.DecodeProgramAuthorizations(&authorizations); err != nil {
		return processRunView{}, err
	}
	// SQLite alone cannot tell an executing command from an abandoned one — that
	// is precisely why a cold load calls every outstanding command ambiguous.
	// The live claim is the only thing that knows which ones it owns; see
	// loadProcessRunView for how that reading is kept conservative.
	performerByCommand, performers, err := processRunPerformerViews(record.ID, live)
	if err != nil {
		return processRunView{}, err
	}
	commands := make([]processRunCommandView, 0, len(checkpoint.Commands))
	var parkable func(string) bool
	needsReconcile := false
	anyExecuting := false
	needsPerformer := false
	awaitingPerformer := false
	waiting := false
	var waitTimers map[string]db.ProcessWaitTimer
	// definitionOf prepares the run's definition at most once per view, and
	// only when something needs it.
	var (
		prepared     *engine.Definition
		prepareErr   error
		preparedOnce bool
	)
	definitionOf := func() (*engine.Definition, error) {
		if !preparedOnce {
			preparedOnce = true
			prepared, prepareErr = prepareProcessRunDefinition(record)
		}
		return prepared, prepareErr
	}
	// specOf reads a wait check's authored limits, cached per run snapshot so
	// a refresh of a waiting run does not prepare its definition again.
	specOf := func(nodeID string) (model.WaitCheck, bool) {
		return processWaitCheckSpec(record, nodeID, definitionOf)
	}
	for i := range checkpoint.Commands {
		command := checkpoint.Commands[i]
		view := processRunCommandView{
			CommandID: command.ID, NodeID: command.NodeID, Kind: command.Kind, Attempt: command.Attempt,
			Round: command.Round, Rounds: command.Rounds,
			Profile: command.Program.Profile, Program: command.Program.Run,
		}
		if command.Kind == engine.CommandWait {
			if waitTimers == nil {
				waitTimers = processWaitTimersOf(record.ID)
			}
			view.State, waiting = processCommandWaiting, true
			view.Wait = processRunWaitViewOf(command, waitTimers, checkpoint.WaitChecks)
			if view.Wait.Check != nil {
				view.Wait = view.Wait.withCheckLimits(specOf(command.NodeID))
			}
			commands = append(commands, view)
			continue
		}
		// A wait's check that is out: its program or agent is answering.
		if state, ok := checkpoint.WaitChecks[command.NodeID]; ok {
			view.Wait = (&processRunWaitView{Check: &state, Checking: true}).withCheckLimits(specOf(command.NodeID))
		}
		if command.Kind == engine.CommandMessage && command.Message != nil {
			view.Program = "message to " + strings.Join(command.Message.To, ", ")
		}
		if command.Kind == engine.CommandAgent {
			if command.Agent != nil {
				view.Profile = command.Agent.Profile
			}
			if len(command.Verdicts) == 0 && checkpoint.Status == engine.RunRunning && !engine.Draining(checkpoint) {
				// A stage step's kind is in the definition; a top-level task's
				// is not in doubt.
				if !strings.Contains(command.NodeID, ".") {
					view.Parkable = true
				} else if parkable == nil {
					if definition, err := definitionOf(); err == nil {
						parkable = definition.Parkable
					}
				}
				if parkable != nil {
					view.Parkable = parkable(command.NodeID)
				}
			}
			view.State = db.ProcessDispatchPending
			if performer, ok := performerByCommand[command.ID]; ok {
				view.State = performer.State
				view.Performer = &performer
			}
			if view.State == db.ProcessDispatchNeedsPerformer {
				needsPerformer = true
			} else {
				awaitingPerformer = true
			}
			commands = append(commands, view)
			continue
		}
		if command.Kind == engine.CommandHuman {
			view.State = processCommandAwaitingPerson
			commands = append(commands, view)
			continue
		}
		view.State = processCommandNeedsReconcile
		if _, live := accounted[command.NodeID]; live {
			view.State, anyExecuting = processCommandExecuting, true
		} else {
			needsReconcile = true
		}
		commands = append(commands, view)
	}

	awaitingDecisions := make([]processRunDecisionView, 0, len(checkpoint.AwaitingDecisions))
	var loops []engine.LoopEdge
	var gates []processRunGateView
	if len(checkpoint.AwaitingDecisions) > 0 || len(checkpoint.Iterations) > 0 || processRunMayHaveGates(checkpoint) {
		definition, err := definitionOf()
		if err != nil {
			return processRunView{}, err
		}
		loops = definition.Loops(checkpoint)
		gates = processRunGateViews(definition, checkpoint, performers)
		for _, obligation := range checkpoint.AwaitingDecisions {
			verdicts, ok := definition.DecisionVerdicts(obligation.NodeID)
			if !ok {
				return processRunView{}, fmt.Errorf("%w: awaited node %q is not a prepared decision",
					executor.ErrInvalidRun, obligation.NodeID)
			}
			// Zero for an authored decision, and the current window's plan attempt
			// for a plan-approval gate. Read straight out of the counter, with no
			// evidence anywhere on the path.
			//
			// A gate reporting no window fails the read CLOSED rather than omitting
			// the field: omitting it is how an authored decision says "there is no
			// window", so a reader told that about a gate would form the very verdict
			// the run refuses. The load boundary already rejects such a checkpoint —
			// this is the read surface refusing to describe one anyway.
			attempt, approval := definition.ApprovalAttempt(checkpoint, obligation.NodeID)
			if approval && attempt < 1 {
				return processRunView{}, fmt.Errorf("%w: awaited approval gate %q has no recorded plan attempt",
					executor.ErrInvalidRun, obligation.NodeID)
			}
			if !approval {
				// A loop's decision reopens every round under a new window.
				attempt = definition.RequiredDecisionAttempt(checkpoint, obligation.NodeID)
			}
			ask, prompt := definition.DecisionAsk(obligation.NodeID)
			awaitingDecisions = append(awaitingDecisions, processRunDecisionView{
				NodeID: obligation.NodeID, Verdicts: verdicts, Attempt: attempt,
				Kind: processAwaitingDecision, Ask: ask, Prompt: prompt,
			})
		}
	}
	// A step a person performs waits on them as a decision does, so it is
	// listed with the decisions, after them.
	for _, command := range checkpoint.Commands {
		if command.Kind == engine.CommandHuman && command.Human != nil {
			awaitingDecisions = append(awaitingDecisions, processHumanStepView(record.ID, command))
		}
	}
	var awaiting *processRunDecisionView
	if len(awaitingDecisions) > 0 {
		first := awaitingDecisions[0]
		awaiting = &first
	}

	// The blocked attempt is read straight out of the checkpoint's counter: a
	// blocked node's attempt cannot move, so this is the exact identity a
	// resolution must name, with no evidence read anywhere on the path.
	blocked := make([]processRunBlockedView, 0, len(checkpoint.Blocked))
	for _, obligation := range checkpoint.Blocked {
		blocked = append(blocked, processRunBlockedView{
			NodeID: obligation.NodeID, Attempt: checkpoint.Attempts[obligation.NodeID],
			Reason: obligation.Reason,
		})
	}

	// A coarse summary in operator-relevance order, not a state machine: an
	// ambiguous command needs a human before anything else, live work outranks
	// a parked branch, and the plural fields above stay addressable regardless.
	action := "runnable"
	switch {
	case record.Scope.Orphaned() && checkpoint.Status == engine.RunRunning:
		action = "orphaned"
	case needsReconcile:
		action = processCommandNeedsReconcile
	case anyExecuting:
		action = processCommandExecuting
	case needsPerformer:
		action = processCommandNeedsPerformer
	case awaiting != nil:
		action = "awaiting_decision"
	case len(blocked) > 0:
		action = "blocked"
	case record.Scope.Paused() && checkpoint.Status == engine.RunRunning:
		// Below everything a human must still answer: a pause holds new work,
		// it does not settle what is already waiting on someone.
		action = "paused"
	case awaitingPerformer:
		action = processCommandAwaitPerformer
	case waiting && checkpoint.Status == engine.RunRunning:
		action = processCommandWaiting
	case checkpoint.Status != engine.RunRunning:
		action = "terminal"
	case claimed:
		action = "driving"
	}
	programBounds, err := processRunProgramBounds(record.ID)
	if err != nil {
		return processRunView{}, err
	}
	amendments := processRunAmendmentViews(record.ID, record.StateVersion)
	amended := false
	for _, a := range amendments {
		amended = amended || a.State == db.ProcessAmendmentApplied
	}
	return processRunView{
		ID: record.ID, TemplateRef: record.TemplateRef, Params: params,
		ProgramAuthorizations: authorizations, Status: checkpoint.Status,
		StateVersion: record.StateVersion, Checkpoint: checkpoint,
		Action: action, NeedsReconcile: needsReconcile,
		AwaitingDecision: awaiting, AwaitingDecisions: awaitingDecisions, Commands: commands,
		Draining: checkpoint.Status == engine.RunRunning && engine.Draining(checkpoint),
		Failure:  checkpoint.Failure,
		Blocked:  blocked, Scope: processRunScopeViewOf(record.Scope), Performers: performers,
		Paused: processRunPauseViewOf(record.Scope), MadeBy: record.Scope.MadeBy.View(), ProgramBounds: programBounds, Loops: loops,
		Gates: gates, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
		Overseer: processRunOverseerViewOf(record.ID), Concerns: processRunConcernViews(record.ID),
		Amendments: amendments, Amended: amended,
	}, nil
}

// prepareProcessRunDefinition prepares the run's pinned snapshot once for one
// read. The checkpoint deliberately stores only obligation identities, so the
// verdict vocabulary has to come from the definition.
func prepareProcessRunDefinition(record *db.ProcessRun) (*engine.Definition, error) {
	var tmpl model.Template
	if err := strictjson.Decode(record.TemplateSnapshotJSON, &tmpl); err != nil {
		return nil, fmt.Errorf("%w: decode template snapshot: %v", executor.ErrInvalidRun, err)
	}
	var params map[string]string
	if err := record.DecodeParams(&params); err != nil {
		return nil, fmt.Errorf("%w: %v", executor.ErrInvalidRun, err)
	}
	definition, err := engine.Prepare(&tmpl, params)
	if err != nil {
		return nil, fmt.Errorf("%w: prepare definition: %v", executor.ErrInvalidRun, err)
	}
	return definition, nil
}

func decodeProcessRuntimeRequest(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxProcessRunRequestBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	// Run creation must decode templateId before its scoped permission gate.
	// Restore the bytes so an --ask-human popup can still preview the exact
	// request after decoding; restoring is harmless for the other runtime
	// handlers, which consume their request only once.
	r.Body = io.NopCloser(bytes.NewReader(data))
	if err := strictjson.Decode(data, dst); err != nil {
		return err
	}
	return nil
}

func decodeEmptyProcessRuntimeRequest(w http.ResponseWriter, r *http.Request) error {
	var request struct{}
	return decodeProcessRuntimeRequest(w, r, &request)
}

func writeProcessRuntimeError(w http.ResponseWriter, err error) {
	var authorizationErr *processProgramAuthorizationError
	var eligibilityErr *engine.EligibilityError
	if writePeerTrustError(w, err) {
		return
	}
	switch {
	case errors.As(err, &authorizationErr), errors.Is(err, executor.ErrUnauthorized):
		writeError(w, http.StatusForbidden, "process_program_unauthorized", err.Error())
	case errors.Is(err, db.ErrProcessRunNotFound), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "process_run_not_found", err.Error())
	case errors.Is(err, db.ErrProcessRunExists):
		writeError(w, http.StatusConflict, "process_run_exists", err.Error())
	case errors.Is(err, errProcessRunOrphaned):
		writeError(w, http.StatusConflict, "process_run_orphaned", err.Error())
	case errors.Is(err, errProcessRunPaused):
		writeError(w, http.StatusConflict, "process_run_paused", err.Error())
	case errors.Is(err, errProcessRunTemplateMoved):
		writeError(w, http.StatusConflict, "process_run_template_moved", err.Error())
	case errors.Is(err, db.ErrProcessRunPause):
		writeError(w, http.StatusConflict, "process_run_pause", err.Error())
	case errors.Is(err, db.ErrProcessRunRescope):
		writeError(w, http.StatusConflict, "process_run_rescope", err.Error())
	case errors.Is(err, errProcessRunClaimed):
		writeError(w, http.StatusConflict, "process_run_claimed", err.Error())
	case errors.Is(err, errProcessRunCapacity):
		writeError(w, http.StatusServiceUnavailable, "process_runtime_capacity", err.Error())
	case errors.Is(err, executor.ErrNeedsReconcile):
		writeError(w, http.StatusConflict, "process_run_needs_reconcile", err.Error())
	case errors.Is(err, executor.ErrAmbiguousReconcile):
		writeError(w, http.StatusConflict, "process_run_reconcile_ambiguous", err.Error())
	case errors.Is(err, executor.ErrNoReconciliation):
		writeError(w, http.StatusConflict, "process_run_not_reconcilable", err.Error())
	case errors.Is(err, engine.ErrStaleDecision):
		writeError(w, http.StatusConflict, "process_decision_stale", err.Error())
	case errors.Is(err, engine.ErrStaleResolution):
		writeError(w, http.StatusConflict, "process_blocked_stale", err.Error())
	case errors.Is(err, errProcessNoWait), errors.Is(err, engine.ErrStaleObservation):
		writeError(w, http.StatusConflict, "process_wait_stale", err.Error())
	case errors.Is(err, db.ErrProcessRunVersionConflict):
		writeError(w, http.StatusConflict, "process_run_conflict", err.Error())
	case errors.Is(err, engine.ErrInvalidDecisionVerdict):
		writeError(w, http.StatusUnprocessableEntity, "process_decision_verdict", err.Error())
	case errors.Is(err, executor.ErrInvalidDecisionInput):
		writeError(w, http.StatusUnprocessableEntity, "process_decision_invalid", err.Error())
	case errors.Is(err, executor.ErrInvalidResolutionInput):
		writeError(w, http.StatusUnprocessableEntity, "process_blocked_invalid", err.Error())
	case errors.As(err, &eligibilityErr), errors.Is(err, engine.ErrTemplateIneligible),
		errors.Is(err, engine.ErrInvalidCheckpoint), errors.Is(err, engine.ErrInvalidTransition),
		errors.Is(err, executor.ErrInvalidRun), errors.Is(err, db.ErrProcessRunInvalid),
		errors.Is(err, db.ErrProcessRunCorrupt):
		writeError(w, http.StatusUnprocessableEntity, "process_run_invalid", err.Error())
	case errors.Is(err, errProcessRuntimeStopped):
		writeError(w, http.StatusServiceUnavailable, "process_runtime_stopping", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "process_runtime", err.Error())
	}
}
