package processes_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func assignNode(t *testing.T, f *testharness.Flow, runID, nodeID, agent string) *httptest.ResponseRecorder {
	t.Helper()
	rec := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost,
		"/v1/process/runs/"+runID+"/nodes/"+nodeID+"/assign", map[string]any{"agent": agent})
	processes.WaitForProcessDispatchForTest()
	return rec
}

// Scenario: a person moves a delivered agent node to another group member.
// The new performer gets the prompt, the previous one is told to stop and can
// no longer report, and the new performer's report completes the run.
func TestProcessPerformerAssign_ReassignsDeliveredAttempt(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const first, second = "asg1-1111-2222-3333-4444", "asg2-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "crew", first, "alice", "dev", "idle")
	bob := flowtest.HavePerformerAgent(t, f, "crew", second, "bob", "reviewer", "idle")
	view := flowtest.StartPerformerRun(t, f, root, "run_assign", flowtest.PerformerTemplate("assign", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	require.Equal(t, alice, view.Commands[0].Performer.AgentID)

	rec := assignNode(t, f, "run_assign", flowtest.PerformerNode, "bob")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	moved := flowtest.ShowPerformerRun(t, f, "run_assign")
	require.NotNil(t, moved.Commands[0].Performer)
	assert.Equal(t, bob, moved.Commands[0].Performer.AgentID)
	assert.Equal(t, "reassigned", moved.Commands[0].Performer.Resolution)
	assert.Equal(t, db.ProcessDispatchDelivered, moved.Commands[0].State)

	aliceInbox := flowtest.ProcessInbox(t, first)
	require.Len(t, aliceInbox, 2)
	assert.Contains(t, aliceInbox[1].Subject, "withdrawn")
	bobInbox := flowtest.ProcessInbox(t, second)
	require.Len(t, bobInbox, 1)
	assert.Contains(t, bobInbox[0].Body, "Implement the feature")

	again := assignNode(t, f, "run_assign", flowtest.PerformerNode, bob)
	require.Equal(t, http.StatusOK, again.Code, again.Body.String())
	assert.Len(t, flowtest.ProcessInbox(t, second), 1, "assigning the current performer again is a no-op")

	stale := flowtest.ReportAs(t, f, first, map[string]any{"runId": "run_assign", "nodeId": flowtest.PerformerNode, "outcome": "succeeded"})
	assert.Equal(t, http.StatusForbidden, stale.Code, stale.Body.String())
	ok := flowtest.ReportAs(t, f, second, map[string]any{"outcome": "succeeded"})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	assert.Equal(t, engine.RunCompleted, flowtest.ShowPerformerRun(t, f, "run_assign").Status)

	done := assignNode(t, f, "run_assign", flowtest.PerformerNode, "alice")
	assert.Equal(t, http.StatusConflict, done.Code, done.Body.String())
	assert.Contains(t, done.Body.String(), "process_assign_not_outstanding")
}

// Scenario: a node waits for a performer because nobody has its role; a
// person assigns it to a member directly.
func TestProcessPerformerAssign_ResolvesNeedsPerformer(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const conv = "asg3-1111-2222-3333-4444"
	carol := flowtest.HavePerformerAgent(t, f, "crew", conv, "carol", "reviewer", "idle")
	view := flowtest.StartPerformerRun(t, f, root, "run_assign_wait", flowtest.PerformerTemplate("assign-wait", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	require.Equal(t, "needs_performer", view.Action)

	rec := assignNode(t, f, "run_assign_wait", flowtest.PerformerNode, carol)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assigned := flowtest.ShowPerformerRun(t, f, "run_assign_wait")
	assert.Equal(t, "awaiting_performer", assigned.Action)
	assert.Equal(t, carol, assigned.Commands[0].Performer.AgentID)
	require.Len(t, flowtest.ProcessInbox(t, conv), 1)
}

// Scenario: assignments outside the run's scope, or to nothing assignable,
// are refused and change nothing.
func TestProcessPerformerAssign_Refusals(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	f.HaveGroup("elsewhere")
	const member, outsider = "asg4-1111-2222-3333-4444", "asg5-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "crew", member, "alice", "dev", "idle")
	flowtest.HavePerformerAgent(t, f, "elsewhere", outsider, "olga", "dev", "idle")
	flowtest.StartPerformerRun(t, f, root, "run_assign_no", flowtest.PerformerTemplate("assign-no", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})

	foreign := assignNode(t, f, "run_assign_no", flowtest.PerformerNode, "olga")
	assert.Equal(t, http.StatusUnprocessableEntity, foreign.Code, foreign.Body.String())
	assert.Contains(t, foreign.Body.String(), "not an active member of the run's group")

	unknown := assignNode(t, f, "run_assign_no", "start", "alice")
	assert.Equal(t, http.StatusConflict, unknown.Code, unknown.Body.String())
	assert.Contains(t, unknown.Body.String(), "process_assign_not_outstanding")

	empty := assignNode(t, f, "run_assign_no", flowtest.PerformerNode, " ")
	assert.Equal(t, http.StatusUnprocessableEntity, empty.Code, empty.Body.String())

	view := flowtest.ShowPerformerRun(t, f, "run_assign_no")
	assert.Equal(t, alice, view.Commands[0].Performer.AgentID, "refusals change nothing")
	assert.Empty(t, flowtest.ProcessInbox(t, outsider))

	// An agent-scoped run stays with its bound agent.
	flowtest.StartPerformerRun(t, f, root, "run_assign_bound", flowtest.PerformerTemplate("assign-bound", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "agent", AgentID: alice})
	bound := assignNode(t, f, "run_assign_bound", flowtest.PerformerNode, "olga")
	assert.Equal(t, http.StatusUnprocessableEntity, bound.Code, bound.Body.String())
	assert.Contains(t, bound.Body.String(), "bound to")
}

// Scenario: a feedback-same-session retry is handed to someone else. The new
// performer gets the previous attempt's failure, as ordinary resolution would
// have handed it back.
func TestProcessPerformerAssign_CarriesRetryFeedback(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const first, second = "asg6-1111-2222-3333-4444", "asg7-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", first, "alice", "dev", "idle")
	flowtest.HavePerformerAgent(t, f, "crew", second, "bob", "reviewer", "idle")
	retry := &model.RetryPolicy{MaxAttempts: 2, OnFail: model.RetryModeFeedbackSameSession}
	flowtest.StartPerformerRun(t, f, root, "run_assign_fb", flowtest.PerformerTemplate("assign-fb", flowtest.DevPerformer(), retry),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	failed := flowtest.ReportAs(t, f, first, map[string]any{"outcome": "failed", "note": "tests are red on CI"})
	require.Equal(t, http.StatusOK, failed.Code, failed.Body.String())

	rec := assignNode(t, f, "run_assign_fb", flowtest.PerformerNode, "bob")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	inbox := flowtest.ProcessInbox(t, second)
	require.Len(t, inbox, 1)
	assert.Contains(t, inbox[0].Body, "Attempt: 2")
	assert.Contains(t, inbox[0].Body, "tests are red on CI")
}

// Scenario: the Terminals and Groups reassign controls post from the
// dashboard, so the dashboard handler serves the assign route too.
func TestProcessPerformerAssign_ServedOnDashboardMux(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	flowtest.HavePerformerAgent(t, f, "crew", "asgd-1111-2222-3333-4444", "alice", "dev", "idle")
	bob := flowtest.HavePerformerAgent(t, f, "crew", "asgd-5555-2222-3333-4444", "bob", "reviewer", "idle")
	flowtest.StartPerformerRun(t, f, root, "run_assign_dash", flowtest.PerformerTemplate("assign-dash", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})

	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(),
		flowtest.DashReq(t, http.MethodPost, "/v1/process/runs/run_assign_dash/nodes/"+flowtest.PerformerNode+"/assign", map[string]any{"agent": bob}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	processes.WaitForProcessDispatchForTest()
	assert.Equal(t, bob, flowtest.ShowPerformerRun(t, f, "run_assign_dash").Commands[0].Performer.AgentID)
}
