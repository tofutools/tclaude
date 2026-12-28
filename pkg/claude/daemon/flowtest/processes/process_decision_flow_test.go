package processes_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/executor"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// processDecisionTemplate is an exclusive diamond whose first stop is the
// decision: choose {approve: fast, reject: slow} -> merge -> end.
func processDecisionTemplate(id string) *model.Template {
	task := func(next string) model.Node {
		return model.Node{
			Type: model.NodeTypeTask, Next: model.Next{"next": next},
			Performer: &model.Performer{Kind: model.PerformerProgram, Profile: "safe", Run: "true"},
		}
	}
	return &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: id, Start: "start",
		Nodes: map[string]model.Node{
			"start": {Type: model.NodeTypeStart, Next: model.Next{"next": "choose"}},
			"choose": {
				Type:      model.NodeTypeDecision,
				Performer: &model.Performer{Kind: model.PerformerHuman, Ask: "Approve?"},
				Next:      model.Next{"approve": "fast", "reject": "slow"},
			},
			"fast":  task("merge"),
			"slow":  task("merge"),
			"merge": task("end"),
			"end":   {Type: model.NodeTypeEnd, Result: "success"},
		},
	}
}

type processDecideResponse struct {
	Started bool                  `json:"started"`
	Run     processRuntimeRunView `json:"run"`
}

func TestProcessRuntimeDecisionLifecycleWithStaleDuplicateAndInvalidInput(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	flowtest.PutProcessRuntimeTemplate(t, root, processDecisionTemplate("decision-diamond"))

	completed := make(chan struct{}, 4)
	t.Cleanup(processes.SetProcessProgramPerformForTest(func(ctx context.Context, dispatch *executor.Dispatch) (executor.Result, error) {
		result, err := executor.Perform(ctx, dispatch)
		completed <- struct{}{}
		return result, err
	}))

	created := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs", map[string]any{
		"templateId": "decision-diamond", "authorizeProgramProfiles": []string{"safe"},
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var run processRuntimeRunView
	testharness.DecodeJSON(t, created, &run)
	require.Equal(t, "awaiting_decision", run.Action)
	require.NotNil(t, run.AwaitingDecision)
	assert.Equal(t, "choose", run.AwaitingDecision.NodeID)
	assert.Equal(t, []string{"approve", "reject"}, run.AwaitingDecision.Verdicts)
	require.NotNil(t, run.Checkpoint.FirstAwaitingDecision())
	assert.Equal(t, engine.NodeReady, run.Checkpoint.Nodes["choose"])
	versionAwaiting := run.StateVersion

	// Resuming an awaiting run is a durable no-op: nothing starts and no new
	// state version or evidence row is minted.
	resume := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/"+run.ID+"/resume", map[string]any{})
	require.Equal(t, http.StatusAccepted, resume.Code, resume.Body.String())
	var resumed processDecideResponse
	testharness.DecodeJSON(t, resume, &resumed)
	assert.False(t, resumed.Started)
	assert.Equal(t, versionAwaiting, resumed.Run.StateVersion)
	assert.Equal(t, "awaiting_decision", resumed.Run.Action)

	invalidVerdict := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/"+run.ID+"/decide",
		map[string]any{"nodeId": "choose", "verdict": "maybe"})
	assert.Equal(t, http.StatusUnprocessableEntity, invalidVerdict.Code, invalidVerdict.Body.String())
	assert.Contains(t, invalidVerdict.Body.String(), `"code":"process_decision_verdict"`)

	wrongNode := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/"+run.ID+"/decide",
		map[string]any{"nodeId": "merge", "verdict": "approve"})
	assert.Equal(t, http.StatusConflict, wrongNode.Code, wrongNode.Body.String())
	assert.Contains(t, wrongNode.Body.String(), `"code":"process_decision_stale"`)

	invalidInput := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/"+run.ID+"/decide",
		map[string]any{"nodeId": "choose", "verdict": "approve", "evidence": "bad\x00bytes"})
	assert.Equal(t, http.StatusUnprocessableEntity, invalidInput.Code, invalidInput.Body.String())
	assert.Contains(t, invalidInput.Body.String(), `"code":"process_decision_invalid"`)

	decide := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/"+run.ID+"/decide",
		map[string]any{"nodeId": "choose", "verdict": "approve", "evidence": "intake report checked"})
	require.Equal(t, http.StatusAccepted, decide.Code, decide.Body.String())
	var decided processDecideResponse
	testharness.DecodeJSON(t, decide, &decided)
	assert.True(t, decided.Started, "the chosen branch task must start executing")

	<-completed
	<-completed
	processes.WaitForProcessRunRuntimeForTest()
	assert.Zero(t, processes.ProcessRunClaimCountForTest())

	show := flowtest.ProcessRuntimeRequest(t, f, http.MethodGet, "/v1/process/runs/"+run.ID, nil)
	require.Equal(t, http.StatusOK, show.Code, show.Body.String())
	var final processRuntimeRunView
	testharness.DecodeJSON(t, show, &final)
	assert.Equal(t, engine.RunCompleted, final.Status)
	assert.Equal(t, "terminal", final.Action)
	assert.Nil(t, final.AwaitingDecision)
	assert.Equal(t, engine.NodeSkipped, final.Checkpoint.Nodes["slow"])
	assert.Equal(t, engine.NodeDone, final.Checkpoint.Nodes["fast"])
	assert.Equal(t, engine.EdgeArrived, final.Checkpoint.Edges["choose"]["approve"])
	assert.Equal(t, engine.EdgeNotTaken, final.Checkpoint.Edges["choose"]["reject"])
	assert.Equal(t, engine.EdgeNotTaken, final.Checkpoint.Edges["slow"]["next"])

	duplicate := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/"+run.ID+"/decide",
		map[string]any{"nodeId": "choose", "verdict": "reject"})
	assert.Equal(t, http.StatusConflict, duplicate.Code, duplicate.Body.String())
	assert.Contains(t, duplicate.Body.String(), `"code":"process_decision_stale"`)

	events := flowtest.ProcessRuntimeRequest(t, f, http.MethodGet, "/v1/process/runs/"+run.ID+"/events", nil)
	require.Equal(t, http.StatusOK, events.Code, events.Body.String())
	var page processRuntimeEventPage
	testharness.DecodeJSON(t, events, &page)
	kinds := make([]string, 0, len(page.Events))
	decisionActor := ""
	decisionPayload := ""
	for _, event := range page.Events {
		kinds = append(kinds, event.Kind)
		if event.Kind == "decision_recorded" {
			decisionActor = event.Actor
			decisionPayload = string(event.Payload)
			assert.Equal(t, "choose", event.NodeID)
		}
	}
	assert.Equal(t, []string{
		"run_created", "decision_awaited", "decision_recorded",
		"program_prepared", "program_observed", "program_prepared", "program_observed", "engine_advanced",
	}, kinds)
	assert.NotEmpty(t, decisionActor, "the decision actor is the authenticated caller")
	assert.Contains(t, decisionPayload, `"verdict":"approve"`)
	assert.Contains(t, decisionPayload, `"evidence":"intake report checked"`)
	assert.Contains(t, decisionPayload, `"chosenEdge":{"from":"choose","outcome":"approve","to":"fast"}`)
}

func TestProcessRuntimeAwaitingDecisionSurvivesRestartAndIsExcludedFromSweep(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	tmpl := processDecisionTemplate("decision-restart")
	record := flowtest.PutProcessRuntimeTemplate(t, root, tmpl)

	// Persist a run already parked on its decision, exactly as a daemon crash
	// after `decision_awaited` would leave it.
	definition, err := engine.Prepare(tmpl, map[string]string{})
	require.NoError(t, err)
	checkpoint, err := engine.Initialize("run_decision_restart", definition)
	require.NoError(t, err)
	checkpoint, err = engine.AdvanceUntilQuiescent(checkpoint, definition)
	require.NoError(t, err)
	require.NotNil(t, checkpoint.FirstAwaitingDecision())
	createProcessRunFixtureWithCheckpoint(t, "run_decision_restart", record.Ref, tmpl, checkpoint)

	var dispatches atomic.Int32
	completed := make(chan struct{}, 4)
	t.Cleanup(processes.SetProcessProgramPerformForTest(func(ctx context.Context, dispatch *executor.Dispatch) (executor.Result, error) {
		dispatches.Add(1)
		result, err := executor.Perform(ctx, dispatch)
		completed <- struct{}{}
		return result, err
	}))

	// The bounded recovery sweep classifies the run in SQLite and never loads
	// or re-prepares it: an awaited decision is not runnable work.
	processes.RunProcessRunSweepForTest()
	processes.WaitForProcessRunRuntimeForTest()
	assert.Zero(t, dispatches.Load())

	show := flowtest.ProcessRuntimeRequest(t, f, http.MethodGet, "/v1/process/runs/run_decision_restart", nil)
	require.Equal(t, http.StatusOK, show.Code, show.Body.String())
	var view processRuntimeRunView
	testharness.DecodeJSON(t, show, &view)
	assert.Equal(t, "awaiting_decision", view.Action)
	require.NotNil(t, view.AwaitingDecision)
	assert.Equal(t, []string{"approve", "reject"}, view.AwaitingDecision.Verdicts)

	decide := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/run_decision_restart/decide",
		map[string]any{"nodeId": "choose", "verdict": "reject"})
	require.Equal(t, http.StatusAccepted, decide.Code, decide.Body.String())

	<-completed
	<-completed
	processes.WaitForProcessRunRuntimeForTest()
	record2, err := db.GetProcessRun("run_decision_restart")
	require.NoError(t, err)
	assert.Equal(t, db.ProcessRunStatusCompleted, record2.Status)
	var final engine.Checkpoint
	require.NoError(t, record2.DecodeCheckpoint(&final))
	assert.Equal(t, engine.NodeDone, final.Nodes["slow"])
	assert.Equal(t, engine.NodeSkipped, final.Nodes["fast"])
}

// parallelDecisionBranchTemplate forks into a branch parked on a human decision
// and a branch holding a program task, both reducing at a join: all end:
//
//	start -> fork -{a}-> decide-a -{yes,no}-> task-a -> join(all)
//	              -{b}-> decide-b -{yes,no}------------>
func parallelDecisionBranchTemplate(id string) *model.Template {
	decision := func(ask string) model.Node {
		return model.Node{
			Type:      model.NodeTypeDecision,
			Performer: &model.Performer{Kind: model.PerformerHuman, Ask: ask},
			Next:      model.Next{"yes": "task-a", "no": "task-a"},
		}
	}
	decideB := decision("B?")
	decideB.Next = model.Next{"yes": "join", "no": "join"}
	return &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: id, Start: "start",
		Nodes: map[string]model.Node{
			"start":    {Type: model.NodeTypeStart, Next: model.Next{"next": "fork"}},
			"fork":     {Type: model.NodeTypeParallel, Next: model.Next{"a": "decide-a", "b": "decide-b"}},
			"decide-a": decision("A?"),
			"decide-b": decideB,
			"task-a": {
				Type: model.NodeTypeTask, Next: model.Next{"next": "join"},
				Performer: &model.Performer{Kind: model.PerformerProgram, Profile: "safe", Run: "true"},
			},
			"join": {Type: model.NodeTypeEnd, Join: model.JoinAll, Result: "success"},
		},
	}
}

// TestProcessRuntimeSweepResumesReadyBranchBesideAwaitedDecision is the
// stranding regression for fan-out recovery. A decision commits in its own
// transaction and the follow-on prepare is a separate one, so a crash between
// them can leave a run whose branch task is ready while a sibling branch still
// awaits its decision. The bounded sweep must reach that run: excluding every
// run with an awaited decision — correct while a run held a single token —
// would leave the ready branch with no driver until an unrelated event happened
// to resume it.
func TestProcessRuntimeSweepResumesReadyBranchBesideAwaitedDecision(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	tmpl := parallelDecisionBranchTemplate("parallel-branch-recovery")
	record := flowtest.PutProcessRuntimeTemplate(t, root, tmpl)

	// Rebuild the exact durable state that window leaves behind: decide-a's
	// verdict is committed, so task-a is ready, while decide-b is still awaited.
	definition, err := engine.Prepare(tmpl, map[string]string{})
	require.NoError(t, err)
	checkpoint, err := engine.Initialize("run_branch_recovery", definition)
	require.NoError(t, err)
	checkpoint, err = engine.AdvanceUntilQuiescent(checkpoint, definition)
	require.NoError(t, err)
	require.Len(t, checkpoint.AwaitingDecisions, 2)
	checkpoint, err = engine.Apply(checkpoint, definition, engine.Transition{
		Kind:     engine.TransitionDecisionRecorded,
		Decision: &engine.DecisionRecord{NodeID: "decide-a", Verdict: "yes"},
	})
	require.NoError(t, err)
	require.Equal(t, engine.NodeReady, checkpoint.Nodes["task-a"], "the sibling branch task must be ready")
	require.Len(t, checkpoint.AwaitingDecisions, 1, "the other branch must still be awaited")
	require.Empty(t, checkpoint.Commands, "no command is outstanding, so this is not a reconcile case")
	createProcessRunFixtureWithCheckpoint(t, "run_branch_recovery", record.Ref, tmpl, checkpoint)

	var dispatches atomic.Int32
	t.Cleanup(processes.SetProcessProgramPerformForTest(func(ctx context.Context, dispatch *executor.Dispatch) (executor.Result, error) {
		dispatches.Add(1)
		return executor.Perform(ctx, dispatch)
	}))

	processes.RunProcessRunSweepForTest()
	processes.WaitForProcessRunRuntimeForTest()
	assert.Equal(t, int32(1), dispatches.Load(), "the sweep must plan and dispatch the ready branch task")

	reloaded, err := db.GetProcessRun("run_branch_recovery")
	require.NoError(t, err)
	var resumed engine.Checkpoint
	require.NoError(t, reloaded.DecodeCheckpoint(&resumed))
	assert.Equal(t, engine.NodeDone, resumed.Nodes["task-a"], "the stranded branch must have run")
	assert.Equal(t, string(engine.RunRunning), reloaded.Status)
	require.Len(t, resumed.AwaitingDecisions, 1, "the other branch keeps its own obligation")
	assert.Equal(t, "decide-b", resumed.AwaitingDecisions[0].NodeID)

	// The run is genuinely quiescent now, so the sweep must leave it alone
	// rather than reloading it on every tick.
	show := flowtest.ProcessRuntimeRequest(t, f, http.MethodGet, "/v1/process/runs/run_branch_recovery", nil)
	require.Equal(t, http.StatusOK, show.Code, show.Body.String())
	var view processRuntimeRunView
	testharness.DecodeJSON(t, show, &view)
	assert.Equal(t, "awaiting_decision", view.Action)

	processes.RunProcessRunSweepForTest()
	processes.WaitForProcessRunRuntimeForTest()
	assert.Equal(t, int32(1), dispatches.Load(), "a decision-only run must not be reloaded by the sweep")

	// Resolving the remaining branch completes the run through the join.
	decide := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/run_branch_recovery/decide",
		map[string]any{"nodeId": "decide-b", "verdict": "no"})
	require.Equal(t, http.StatusAccepted, decide.Code, decide.Body.String())
	processes.WaitForProcessRunRuntimeForTest()

	final, err := db.GetProcessRun("run_branch_recovery")
	require.NoError(t, err)
	assert.Equal(t, db.ProcessRunStatusCompleted, final.Status)
}

// TestProcessRuntimeSweepResumesReadyBranchBesidePersonStep is the same
// stranding regression for a step a person performs: its open command waits
// on the person, takes no slot and needs no reconcile, so the sweep must still
// reach a sibling branch's ready task.
func TestProcessRuntimeSweepResumesReadyBranchBesidePersonStep(t *testing.T) {
	_, root := flowtest.ProcessRuntimeFlow(t)
	tmpl := &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: "person-branch-recovery", Start: "start",
		Nodes: map[string]model.Node{
			"start": {Type: model.NodeTypeStart, Next: model.Next{"next": "fork"}},
			"fork":  {Type: model.NodeTypeParallel, Next: model.Next{"a": "check", "b": "task-b"}},
			"check": {Type: model.NodeTypeTask, Next: model.Next{"next": "join"},
				Performer: &model.Performer{Kind: model.PerformerHuman, Ask: "Check it."}},
			"task-b": {Type: model.NodeTypeTask, Next: model.Next{"next": "join"},
				Performer: &model.Performer{Kind: model.PerformerProgram, Profile: "safe", Run: "true"}},
			"join": {Type: model.NodeTypeEnd, Join: model.JoinAll, Result: "success"},
		},
	}
	record := flowtest.PutProcessRuntimeTemplate(t, root, tmpl)

	// The durable state a crash after opening the person's step leaves: its
	// command is out, and the sibling task is ready with nothing planned.
	definition, err := engine.Prepare(tmpl, map[string]string{})
	require.NoError(t, err)
	checkpoint, err := engine.Initialize("run_person_branch", definition)
	require.NoError(t, err)
	checkpoint, command, planned, err := engine.AdvanceAndPlan(checkpoint, definition)
	require.NoError(t, err)
	require.True(t, planned)
	require.Equal(t, "check", command.NodeID)
	require.Equal(t, engine.CommandHuman, command.Kind)
	require.Len(t, checkpoint.Commands, 1, "planning puts the person's command in the outbox")
	require.Equal(t, engine.NodeReady, checkpoint.Nodes["task-b"], "the sibling branch task must be ready")
	createProcessRunFixtureWithCheckpoint(t, "run_person_branch", record.Ref, tmpl, checkpoint)

	var dispatches atomic.Int32
	t.Cleanup(processes.SetProcessProgramPerformForTest(func(ctx context.Context, dispatch *executor.Dispatch) (executor.Result, error) {
		dispatches.Add(1)
		return executor.Perform(ctx, dispatch)
	}))
	processes.RunProcessRunSweepForTest()
	processes.WaitForProcessRunRuntimeForTest()
	assert.Equal(t, int32(1), dispatches.Load(), "the sweep must plan and dispatch the ready branch task")

	reloaded, err := db.GetProcessRun("run_person_branch")
	require.NoError(t, err)
	var resumed engine.Checkpoint
	require.NoError(t, reloaded.DecodeCheckpoint(&resumed))
	assert.Equal(t, engine.NodeDone, resumed.Nodes["task-b"], "the stranded branch must have run")
	require.Len(t, resumed.Commands, 1, "the person's step stays open")
	assert.Equal(t, engine.CommandHuman, resumed.Commands[0].Kind)
}
