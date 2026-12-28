package processes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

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

// tcl-09xlwr: agent performer dispatch and report-back. These flows drive a
// real run through the daemon mux with simulated agents: performers are
// resolved from the run's scope, handed their node through the agent inbox,
// and report through POST /v1/process/report as authenticated agent callers.
// Assertions read the run view (`tclaude process show`), the run's evidence,
// and each agent's inbox.

func performerEventKinds(t *testing.T, f *testharness.Flow, runID string) ([]string, []flowtest.PerformerEvent) {
	t.Helper()
	rec := flowtest.ProcessRuntimeRequest(t, f, http.MethodGet, "/v1/process/runs/"+runID+"/events", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Events []flowtest.PerformerEvent `json:"events"`
	}
	testharness.DecodeJSON(t, rec, &page)
	kinds := make([]string, 0, len(page.Events))
	for _, event := range page.Events {
		kinds = append(kinds, event.Kind)
	}
	return kinds, page.Events
}

func soleAgentCommand(t *testing.T, view flowtest.PerformerRunView) (string, int) {
	t.Helper()
	require.Len(t, view.Commands, 1, "%+v", view)
	require.Equal(t, engine.CommandAgent, view.Commands[0].Kind)
	return view.Commands[0].CommandID, view.Commands[0].Attempt
}

// Scenario: a group-scoped run dispatches its agent node to the idle member
// whose role matches, through that member's inbox; the member reports
// success and the run completes. Busy and other-role members are not chosen,
// and the performer is recorded per attempt for avatars.
func TestProcessPerformer_GroupRoleDispatchAndReportCompletesRun(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const busy, idle, reviewer = "busy-1111-2222-3333-4444", "idle-1111-2222-3333-4444", "revw-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", busy, "bob", "dev", "working")
	alice := flowtest.HavePerformerAgent(t, f, "crew", idle, "alice", "dev", "idle")
	flowtest.HavePerformerAgent(t, f, "crew", reviewer, "carol", "reviewer", "idle")

	view := flowtest.StartPerformerRun(t, f, root, "run_group_role", flowtest.PerformerTemplate("group-role", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})

	commandID, attempt := soleAgentCommand(t, view)
	assert.Equal(t, 1, attempt)
	assert.Equal(t, "awaiting_performer", view.Action)
	assert.Equal(t, db.ProcessDispatchDelivered, view.Commands[0].State)
	require.NotNil(t, view.Commands[0].Performer)
	assert.Equal(t, alice, view.Commands[0].Performer.AgentID, "the idle dev is preferred over the busy one")
	assert.Equal(t, "role", view.Commands[0].Performer.Resolution)
	assert.Equal(t, "alice", view.Commands[0].Performer.Name)
	assert.Equal(t, "idle", view.Commands[0].Performer.Status)

	inbox := flowtest.ProcessInbox(t, idle)
	require.Len(t, inbox, 1, "the node is delivered through the agent inbox")
	body := inbox[0].Body
	assert.Contains(t, body, "Run:     run_group_role")
	assert.Contains(t, body, "Node:    work")
	assert.Contains(t, body, "Attempt: 1")
	assert.Contains(t, body, "Implement the feature and open a PR.")
	assert.Contains(t, body, "tclaude process report succeeded --run run_group_role --node work --attempt 1")
	assert.Empty(t, flowtest.ProcessInbox(t, busy))
	assert.Empty(t, flowtest.ProcessInbox(t, reviewer))

	rec := flowtest.ReportAs(t, f, idle, map[string]any{
		"runId": "run_group_role", "nodeId": flowtest.PerformerNode, "attempt": 1, "outcome": "succeeded", "note": "PR #12 open",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"status":"accepted"`)

	done := flowtest.ShowPerformerRun(t, f, "run_group_role")
	assert.Equal(t, engine.RunCompleted, done.Status)
	require.Len(t, done.Performers, 1)
	assert.Equal(t, flowtest.PerformerView{NodeID: flowtest.PerformerNode, Attempt: 1, State: db.ProcessDispatchClosed,
		AgentID: alice, Name: "alice", Status: "idle", Resolution: "role", Outcome: "succeeded", Note: "PR #12 open"},
		done.Performers[0])

	kinds, events := performerEventKinds(t, f, "run_group_role")
	assert.Equal(t, []string{"run_created", "agent_prepared", "agent_reported", "engine_advanced"}, kinds)
	assert.Equal(t, "agent:"+alice, events[2].Actor, "the report is attributed to the authenticated performer")
	var reported struct {
		Observation engine.ProgramObservation `json:"observation"`
		Performer   string                    `json:"performer"`
	}
	require.NoError(t, json.Unmarshal(events[2].Payload, &reported))
	assert.Equal(t, commandID, reported.Observation.CommandID)
	assert.Equal(t, alice, reported.Performer)
}

// Scenario: a report is bound to the exact delivered attempt. A different
// agent is refused, a human cannot report as a performer, an agent with no
// open node gets a clear not-found, a repeated identical report is
// acknowledged without being applied twice, and a contradicting one is refused.
func TestProcessPerformer_ReportAuthenticationAndIdempotency(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const performer, other = "perf-1111-2222-3333-4444", "othr-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", performer, "alice", "dev", "idle")
	flowtest.HavePerformerAgent(t, f, "crew", other, "bob", "reviewer", "idle")
	flowtest.StartPerformerRun(t, f, root, "run_auth", flowtest.PerformerTemplate("auth", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})

	wrong := flowtest.ReportAs(t, f, other, map[string]any{"runId": "run_auth", "nodeId": flowtest.PerformerNode, "outcome": "succeeded"})
	assert.Equal(t, http.StatusForbidden, wrong.Code, wrong.Body.String())
	assert.Contains(t, wrong.Body.String(), "process_report_wrong_performer")

	nothing := flowtest.ReportAs(t, f, other, map[string]any{"outcome": "succeeded"})
	assert.Equal(t, http.StatusNotFound, nothing.Code, nothing.Body.String())

	human := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/report", map[string]any{"outcome": "succeeded"})
	assert.Equal(t, http.StatusUnauthorized, human.Code, human.Body.String())

	assert.Equal(t, engine.RunRunning, flowtest.ShowPerformerRun(t, f, "run_auth").Status, "refused reports change nothing")

	// A note the executor would refuse is refused before it is recorded, so
	// the performer can simply report again.
	bad := flowtest.ReportAs(t, f, performer, map[string]any{"outcome": "failed", "note": "boom \u001b[31mred"})
	assert.Equal(t, http.StatusUnprocessableEntity, bad.Code, bad.Body.String())
	assert.Contains(t, bad.Body.String(), "process_report_note")

	// The performer's single open node needs no selector.
	first := flowtest.ReportAs(t, f, performer, map[string]any{"outcome": "succeeded"})
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	assert.Contains(t, first.Body.String(), `"status":"accepted"`)

	again := flowtest.ReportAs(t, f, performer, map[string]any{"runId": "run_auth", "nodeId": flowtest.PerformerNode, "attempt": 1, "outcome": "succeeded"})
	require.Equal(t, http.StatusOK, again.Code, again.Body.String())
	assert.Contains(t, again.Body.String(), `"status":"duplicate"`)

	contradict := flowtest.ReportAs(t, f, performer, map[string]any{"runId": "run_auth", "nodeId": flowtest.PerformerNode, "outcome": "failed"})
	assert.Equal(t, http.StatusConflict, contradict.Code, contradict.Body.String())
	assert.Contains(t, contradict.Body.String(), "process_report_conflict")

	kinds, _ := performerEventKinds(t, f, "run_auth")
	assert.Equal(t, 1, countKind(kinds, "agent_reported"), "the duplicate was not applied twice: %v", kinds)
	assert.Equal(t, engine.RunCompleted, flowtest.ShowPerformerRun(t, f, "run_auth").Status)
}

func countKind(kinds []string, kind string) int {
	n := 0
	for _, k := range kinds {
		if k == kind {
			n++
		}
	}
	return n
}

// Scenario: a failed report inside a fresh-attempt retry budget mints attempt
// 2, which goes to a fresh performer. The first performer's late report for
// attempt 1 is refused as stale, and the new performer completes the run.
func TestProcessPerformer_FreshAttemptRetryAndStaleReport(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const first, second = "frst-1111-2222-3333-4444", "scnd-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "crew", first, "alice", "dev", "idle")
	bob := flowtest.HavePerformerAgent(t, f, "crew", second, "bob", "dev", "working")
	retry := &model.RetryPolicy{MaxAttempts: 2, OnFail: model.RetryModeFreshAttempt}
	view := flowtest.StartPerformerRun(t, f, root, "run_fresh", flowtest.PerformerTemplate("fresh", flowtest.DevPerformer(), retry),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	require.Equal(t, alice, view.Commands[0].Performer.AgentID)

	failed := flowtest.ReportAs(t, f, first, map[string]any{"runId": "run_fresh", "nodeId": flowtest.PerformerNode, "attempt": 1,
		"outcome": "failed", "note": "could not reproduce"})
	require.Equal(t, http.StatusOK, failed.Code, failed.Body.String())

	retried := flowtest.ShowPerformerRun(t, f, "run_fresh")
	_, attempt := soleAgentCommand(t, retried)
	assert.Equal(t, 2, attempt)
	require.NotNil(t, retried.Commands[0].Performer)
	assert.Equal(t, bob, retried.Commands[0].Performer.AgentID, "a fresh attempt goes to a fresh performer")
	require.Len(t, flowtest.ProcessInbox(t, second), 1)
	assert.Contains(t, flowtest.ProcessInbox(t, second)[0].Body, "Attempt: 2")
	assert.NotContains(t, flowtest.ProcessInbox(t, second)[0].Body, "could not reproduce", "fresh attempts carry no feedback")

	late := flowtest.ReportAs(t, f, first, map[string]any{"runId": "run_fresh", "nodeId": flowtest.PerformerNode, "attempt": 1, "outcome": "succeeded"})
	assert.Equal(t, http.StatusConflict, late.Code, late.Body.String())
	assert.Contains(t, late.Body.String(), "process_report_stale")

	notYours := flowtest.ReportAs(t, f, first, map[string]any{"runId": "run_fresh", "nodeId": flowtest.PerformerNode, "attempt": 2, "outcome": "succeeded"})
	assert.Equal(t, http.StatusForbidden, notYours.Code, notYours.Body.String())

	ok := flowtest.ReportAs(t, f, second, map[string]any{"runId": "run_fresh", "nodeId": flowtest.PerformerNode, "attempt": 2, "outcome": "succeeded"})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	done := flowtest.ShowPerformerRun(t, f, "run_fresh")
	assert.Equal(t, engine.RunCompleted, done.Status)
	require.Len(t, done.Performers, 2, "one performer per attempt")
	assert.Equal(t, []string{alice, bob}, []string{done.Performers[0].AgentID, done.Performers[1].AgentID})
	assert.Equal(t, []string{"failed", "succeeded"}, []string{done.Performers[0].Outcome, done.Performers[1].Outcome})
}

// Scenario: feedback-same-session hands the next attempt back to the same live
// performer, together with what its failed report said.
func TestProcessPerformer_FeedbackSameSessionReturnsToPerformer(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const first, second = "fbak-1111-2222-3333-4444", "fbot-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "crew", first, "alice", "dev", "idle")
	flowtest.HavePerformerAgent(t, f, "crew", second, "bob", "dev", "idle")
	retry := &model.RetryPolicy{MaxAttempts: 2, OnFail: model.RetryModeFeedbackSameSession}
	flowtest.StartPerformerRun(t, f, root, "run_feedback", flowtest.PerformerTemplate("feedback", flowtest.DevPerformer(), retry),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})

	failed := flowtest.ReportAs(t, f, first, map[string]any{"outcome": "failed", "note": "tests are red on CI"})
	require.Equal(t, http.StatusOK, failed.Code, failed.Body.String())

	retried := flowtest.ShowPerformerRun(t, f, "run_feedback")
	require.NotNil(t, retried.Commands[0].Performer)
	assert.Equal(t, alice, retried.Commands[0].Performer.AgentID)
	assert.Equal(t, "same_session", retried.Commands[0].Performer.Resolution)
	inbox := flowtest.ProcessInbox(t, first)
	require.Len(t, inbox, 2)
	assert.Contains(t, inbox[1].Body, "Attempt: 2")
	assert.Contains(t, inbox[1].Body, "tests are red on CI", "the failure is handed back as feedback")
	assert.Empty(t, flowtest.ProcessInbox(t, second))
}

// Scenario: the daemon restarts while a performer works. The in-flight
// dispatch is rediscovered without being re-delivered, and the report still
// lands. A command whose dispatch row was never written (a crash between the
// planning commit and the row insert) is rediscovered and delivered.
func TestProcessPerformer_RestartRediscovery(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const performer = "rstr-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", performer, "alice", "dev", "idle")
	flowtest.StartPerformerRun(t, f, root, "run_restart", flowtest.PerformerTemplate("restart", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	require.Len(t, flowtest.ProcessInbox(t, performer), 1)

	t.Cleanup(processes.ResetProcessRunRuntimeForTest())
	processes.SweepProcessAgentDispatchesForTest()
	assert.Len(t, flowtest.ProcessInbox(t, performer), 1, "a delivered dispatch is not re-sent after a restart")
	assert.Equal(t, db.ProcessDispatchDelivered, flowtest.ShowPerformerRun(t, f, "run_restart").Commands[0].State)

	ok := flowtest.ReportAs(t, f, performer, map[string]any{"outcome": "succeeded"})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	assert.Equal(t, engine.RunCompleted, flowtest.ShowPerformerRun(t, f, "run_restart").Status)

	// A planned agent command with no dispatch row at all.
	tmpl := flowtest.PerformerTemplate("restart-lost", flowtest.DevPerformer(), nil)
	record := flowtest.PutProcessRuntimeTemplate(t, root, tmpl)
	definition, err := engine.Prepare(tmpl, map[string]string{})
	require.NoError(t, err)
	checkpoint, err := engine.Initialize("run_lost_row", definition)
	require.NoError(t, err)
	checkpoint, command, _, err := engine.AdvanceAndPlan(checkpoint, definition)
	require.NoError(t, err)
	require.NotNil(t, command)
	createProcessRunFixtureWithCheckpoint(t, "run_lost_row", record.Ref, tmpl, checkpoint)
	t.Cleanup(processes.SetProcessRunScopeForTest("run_lost_row", processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID}))

	processes.SweepProcessAgentDispatchesForTest()
	lost := flowtest.ShowPerformerRun(t, f, "run_lost_row")
	assert.Equal(t, db.ProcessDispatchDelivered, lost.Commands[0].State)
	assert.Equal(t, "awaiting_performer", lost.Action, "an agent command is never shown as needing reconciliation")
	assert.Len(t, flowtest.ProcessInbox(t, performer), 2)
}

// Scenario: an offline performer still receives the node — its inbox keeps it
// — and the node simply waits. Once that performer is retired, the dispatch is
// re-resolved to another member, and the retired agent can no longer report.
func TestProcessPerformer_OfflineWaitsRetiredIsReplaced(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const offline, replacement = "offl-1111-2222-3333-4444", "rplc-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "crew", offline, "alice", "dev", "offline")
	view := flowtest.StartPerformerRun(t, f, root, "run_offline", flowtest.PerformerTemplate("offline", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	require.NotNil(t, view.Commands[0].Performer)
	assert.Equal(t, alice, view.Commands[0].Performer.AgentID)
	assert.Equal(t, "offline", view.Commands[0].Performer.Status)
	assert.Equal(t, "awaiting_performer", view.Action)
	require.Len(t, flowtest.ProcessInbox(t, offline), 1)

	processes.SweepProcessAgentDispatchesForTest()
	assert.Equal(t, alice, flowtest.ShowPerformerRun(t, f, "run_offline").Commands[0].Performer.AgentID,
		"an offline performer is not replaced")

	f.HaveRetiredAgent(offline)
	bob := flowtest.HavePerformerAgent(t, f, "crew", replacement, "bob", "dev", "idle")
	processes.SweepProcessAgentDispatchesForTest()
	moved := flowtest.ShowPerformerRun(t, f, "run_offline")
	require.NotNil(t, moved.Commands[0].Performer)
	assert.Equal(t, bob, moved.Commands[0].Performer.AgentID, "a retired performer's node is re-resolved")
	assert.Equal(t, 1, moved.Commands[0].Attempt, "re-resolution keeps the attempt")
	require.Len(t, flowtest.ProcessInbox(t, replacement), 1)

	ok := flowtest.ReportAs(t, f, replacement, map[string]any{"outcome": "succeeded"})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	assert.Equal(t, engine.RunCompleted, flowtest.ShowPerformerRun(t, f, "run_offline").Status)
}

// Scenario: nobody in the group can take the node and the template does not
// allow spawning, so the node visibly waits for a performer. When a matching
// member joins, the next sweep delivers to it.
func TestProcessPerformer_NeedsPerformerUntilMemberJoins(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	flowtest.HavePerformerAgent(t, f, "crew", "rvwr-1111-2222-3333-4444", "carol", "reviewer", "idle")
	view := flowtest.StartPerformerRun(t, f, root, "run_needs", flowtest.PerformerTemplate("needs", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	assert.Equal(t, "needs_performer", view.Action)
	assert.Equal(t, db.ProcessDispatchNeedsPerformer, view.Commands[0].State)
	require.NotNil(t, view.Commands[0].Performer)
	assert.Contains(t, view.Commands[0].Performer.WaitReason, `no group member has role "dev"`)

	const joiner = "join-1111-2222-3333-4444"
	dave := flowtest.HavePerformerAgent(t, f, "crew", joiner, "dave", "dev", "idle")
	processes.SweepProcessAgentDispatchesForTest()
	joined := flowtest.ShowPerformerRun(t, f, "run_needs")
	assert.Equal(t, db.ProcessDispatchDelivered, joined.Commands[0].State)
	assert.Equal(t, dave, joined.Commands[0].Performer.AgentID)
	assert.Empty(t, joined.Commands[0].Performer.WaitReason)
}

// Scenario: when the template allows it and nobody in the group can take the
// node, a fresh performer is spawned into the group with the node's profile,
// and its startup brief is the node prompt.
func TestProcessPerformer_SpawnsWhenTemplateAllows(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	_, err := db.SetAgentGroupDefaultCwd("crew", t.TempDir())
	require.NoError(t, err)
	_, err = db.CreateSpawnProfile(&db.SpawnProfile{Name: "dev", Harness: "claude"})
	require.NoError(t, err)
	performer := flowtest.DevPerformer()
	performer.Spawn = model.SpawnAllowed
	view := flowtest.StartPerformerRun(t, f, root, "run_spawn", flowtest.PerformerTemplate("spawn", performer, nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})
	require.NotNil(t, view.Commands[0].Performer, "%+v", view)
	assert.Equal(t, db.ProcessDispatchDelivered, view.Commands[0].State, "%+v", view.Commands[0].Performer)
	assert.Equal(t, "spawned", view.Commands[0].Performer.Resolution)
	spawned := view.Commands[0].Performer.AgentID
	require.NotEmpty(t, spawned)

	conv, err := db.CurrentConvForAgent(spawned)
	require.NoError(t, err)
	require.NotEmpty(t, conv)
	member, err := db.FindMemberInGroup(g.ID, conv)
	require.NoError(t, err)
	require.NotNil(t, member, "the spawned performer joins the run's group")

	ok := flowtest.ReportAs(t, f, conv, map[string]any{"outcome": "succeeded"})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	assert.Equal(t, engine.RunCompleted, flowtest.ShowPerformerRun(t, f, "run_spawn").Status)
}

// Scenario: an agent-scoped run is performed by its bound agent regardless of
// group roles. An assignee naming anyone else is refused as a wait, and a
// retired bound agent is not silently replaced (the run's scope owns that).
func TestProcessPerformer_AgentScopeUsesBoundAgent(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	f.HaveGroup("crew")
	const bound, member = "bond-1111-2222-3333-4444", "mmbr-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "", bound, "alice", "", "working")
	flowtest.HavePerformerAgent(t, f, "crew", member, "bob", "dev", "idle")

	view := flowtest.StartPerformerRun(t, f, root, "run_bound", flowtest.PerformerTemplate("bound", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "agent", AgentID: alice})
	require.NotNil(t, view.Commands[0].Performer)
	assert.Equal(t, alice, view.Commands[0].Performer.AgentID)
	assert.Equal(t, "bound", view.Commands[0].Performer.Resolution)
	assert.Empty(t, flowtest.ProcessInbox(t, member))

	f.HaveRetiredAgent(bound)
	processes.SweepProcessAgentDispatchesForTest()
	assert.Equal(t, alice, flowtest.ShowPerformerRun(t, f, "run_bound").Commands[0].Performer.AgentID,
		"an agent-scoped run is never re-resolved to another agent")

	mismatch := flowtest.DevPerformer()
	mismatch.Assignee = "bob"
	other := flowtest.StartPerformerRun(t, f, root, "run_bound_mismatch", flowtest.PerformerTemplate("bound-mismatch", mismatch, nil),
		processes.ProcessRunScopeForTest{Kind: "agent", AgentID: peerAgent(t, member)})
	assert.Equal(t, db.ProcessDispatchDelivered, other.Commands[0].State, "assignee names the bound agent")
	wrong := flowtest.DevPerformer()
	wrong.Assignee = "carol"
	refused := flowtest.StartPerformerRun(t, f, root, "run_bound_wrong", flowtest.PerformerTemplate("bound-wrong", wrong, nil),
		processes.ProcessRunScopeForTest{Kind: "agent", AgentID: peerAgent(t, member)})
	assert.Equal(t, "needs_performer", refused.Action)
	assert.Contains(t, refused.Commands[0].Performer.WaitReason, "not the agent this run is bound to")
}

func peerAgent(t *testing.T, conv string) string {
	t.Helper()
	agentID, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	return agentID
}

// Scenario: an unscoped run has no members, so only an explicit assignee can
// take an agent node; without one the node waits with an actionable reason.
func TestProcessPerformer_UnscopedRunNeedsAssignee(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	const conv = "unsc-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "", conv, "alice", "", "idle")

	plain := flowtest.StartPerformerRun(t, f, root, "run_unscoped", flowtest.PerformerTemplate("unscoped", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "none"})
	assert.Equal(t, "needs_performer", plain.Action)
	assert.Contains(t, plain.Commands[0].Performer.WaitReason, "name an assignee")

	assigned := flowtest.DevPerformer()
	assigned.Assignee = "alice"
	view := flowtest.StartPerformerRun(t, f, root, "run_assigned", flowtest.PerformerTemplate("assigned", assigned, nil),
		processes.ProcessRunScopeForTest{Kind: "none"})
	require.NotNil(t, view.Commands[0].Performer)
	assert.Equal(t, alice, view.Commands[0].Performer.AgentID)
	assert.Equal(t, "assignee", view.Commands[0].Performer.Resolution)

	// An agent-owned run reaches only agents its owner shares a group with:
	// the daemon delivers on the owner's behalf.
	f.HaveGroup("elsewhere")
	owner := flowtest.HavePerformerAgent(t, f, "elsewhere", "ownr-1111-2222-3333-4444", "owen", "lead", "idle")
	foreign := flowtest.StartPerformerRun(t, f, root, "run_foreign", flowtest.PerformerTemplate("foreign", assigned, nil),
		processes.ProcessRunScopeForTest{Kind: "none", Owner: "agent:" + owner})
	assert.Equal(t, "needs_performer", foreign.Action)
	assert.Contains(t, foreign.Commands[0].Performer.WaitReason, "shares no group with the run owner")
	assert.Len(t, flowtest.ProcessInbox(t, conv), 1, "only the operator-owned run reached alice")

	// An assignee that is gone (retired, deleted, or never there) waits by
	// default, and fails the step when its fallback says fail: there is no
	// member to fall back to.
	gone := flowtest.DevPerformer()
	gone.Assignee = "nobody-by-that-name"
	waiting := flowtest.StartPerformerRun(t, f, root, "run_gone_wait", flowtest.PerformerTemplate("gone-wait", gone, nil),
		processes.ProcessRunScopeForTest{Kind: "none"})
	assert.Equal(t, "needs_performer", waiting.Action)
	assert.Contains(t, waiting.Commands[0].Performer.WaitReason, "is not an active agent")

	gone.Fallback = &model.PerformerFallback{Action: model.FallbackFail}
	failed := flowtest.StartPerformerRun(t, f, root, "run_gone_fail", flowtest.PerformerTemplate("gone-fail", gone, nil),
		processes.ProcessRunScopeForTest{Kind: "none"})
	assert.Equal(t, engine.RunFailed, failed.Status, "%+v", failed)
	require.Len(t, failed.Performers, 1)
	assert.Equal(t, "failed", failed.Performers[0].Outcome)
	assert.Contains(t, failed.Performers[0].Note, `assignee "nobody-by-that-name" is not an active agent; the step's fallback fails it`)
}

// Scenario: a person settles an agent's node in its place (human
// preemption). The run moves on, the performer is told the attempt no longer
// needs it, and its late report is refused as stale.
func TestProcessPerformer_HumanPreemption(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const performer = "prmt-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", performer, "alice", "dev", "idle")
	flowtest.StartPerformerRun(t, f, root, "run_preempt", flowtest.PerformerTemplate("preempt", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})

	rec := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/run_preempt/record-outcome", map[string]any{
		"nodeId": flowtest.PerformerNode, "outcome": "succeeded", "note": "done by hand",
	})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	processes.SweepProcessAgentDispatchesForTest()

	view := flowtest.ShowPerformerRun(t, f, "run_preempt")
	assert.Equal(t, engine.RunCompleted, view.Status)
	require.Len(t, view.Performers, 1)
	assert.Equal(t, db.ProcessDispatchClosed, view.Performers[0].State)
	assert.Empty(t, view.Performers[0].Outcome, "the performer never reported")

	inbox := flowtest.ProcessInbox(t, performer)
	require.Len(t, inbox, 2, "the performer is told the attempt was settled without it")
	assert.Contains(t, inbox[1].Subject, "withdrawn")

	late := flowtest.ReportAs(t, f, performer, map[string]any{"runId": "run_preempt", "nodeId": flowtest.PerformerNode, "outcome": "succeeded"})
	assert.Equal(t, http.StatusConflict, late.Code, late.Body.String())
	assert.Contains(t, late.Body.String(), "process_report_stale")
}

// Scenario: a sibling program fails outright while an agent holds its node.
// The doomed run cannot finish around an outstanding attempt, so the agent's
// attempt is withdrawn, the agent is told to stop, and the run fails.
func TestProcessPerformer_DoomedRunWithdrawsAgentAttempt(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const performer = "wdrw-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", performer, "alice", "dev", "idle")
	agentNode := flowtest.DevPerformer()
	tmpl := &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: "withdraw", Start: "start",
		Nodes: map[string]model.Node{
			"start":                {Type: model.NodeTypeStart, Next: model.Next{"next": "fork"}},
			"fork":                 {Type: model.NodeTypeParallel, Next: model.Next{"agent": flowtest.PerformerNode, "program": "check"}},
			flowtest.PerformerNode: {Type: model.NodeTypeTask, Performer: &agentNode, Next: model.Next{"next": "join"}},
			"check": {Type: model.NodeTypeTask, Next: model.Next{"next": "join"},
				Performer: &model.Performer{Kind: model.PerformerProgram, Profile: "safe", Run: "false"}},
			"join": {Type: model.NodeTypeEnd, Join: model.JoinAll, Result: "success"},
		},
	}
	flowtest.PutProcessRuntimeTemplate(t, root, tmpl)
	// The sibling program fails only once the agent holds its node, so the
	// withdrawal is what this test observes rather than a planning race.
	release := make(chan struct{})
	var releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(processes.SetProcessProgramPerformForTest(func(ctx context.Context, dispatch *executor.Dispatch) (executor.Result, error) {
		<-release
		return processObservation(dispatch.Command(), engine.ProgramFailed, 1), nil
	}))
	t.Cleanup(letGo) // before restoring the hook, which waits for the runtime
	t.Cleanup(processes.SetProcessRunScopeForTest("run_withdraw", processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID}))
	created := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs", map[string]any{
		"id": "run_withdraw", "templateId": "withdraw", "authorizeProgramProfiles": []string{"safe"},
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	require.Eventually(t, func() bool {
		return len(flowtest.PeekPerformerRun(t, f, "run_withdraw").Performers) == 1
	}, 5*time.Second, 10*time.Millisecond, "the agent node is delivered before the program fails")
	letGo()
	processes.WaitForProcessRunRuntimeForTest()
	processes.SweepProcessAgentDispatchesForTest()

	view := flowtest.ShowPerformerRun(t, f, "run_withdraw")
	assert.Equal(t, engine.RunFailed, view.Status, "%+v", view)
	assert.Empty(t, view.Commands)
	require.Len(t, view.Performers, 1)
	assert.Equal(t, db.ProcessDispatchClosed, view.Performers[0].State)
	inbox := flowtest.ProcessInbox(t, performer)
	require.Len(t, inbox, 2)
	assert.Contains(t, inbox[1].Subject, "withdrawn")
	assert.Contains(t, inbox[1].Body, "Stop working")

	late := flowtest.ReportAs(t, f, performer, map[string]any{"runId": "run_withdraw", "nodeId": flowtest.PerformerNode, "outcome": "succeeded"})
	assert.Equal(t, http.StatusConflict, late.Code, late.Body.String())
}

// Scenario: a person settles an agent's node while a sibling program branch is
// still running. The run is claimed by its live owner, so the outcome is
// routed through that owner instead of being refused as claimed.
func TestProcessPerformer_HumanPreemptionWhileSiblingProgramRuns(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const performer = "pclm-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", performer, "alice", "dev", "idle")
	agentNode := flowtest.DevPerformer()
	tmpl := &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: "preempt-claimed", Start: "start",
		Nodes: map[string]model.Node{
			"start":                {Type: model.NodeTypeStart, Next: model.Next{"next": "fork"}},
			"fork":                 {Type: model.NodeTypeParallel, Next: model.Next{"agent": flowtest.PerformerNode, "program": "slow"}},
			flowtest.PerformerNode: {Type: model.NodeTypeTask, Performer: &agentNode, Next: model.Next{"next": "join"}},
			"slow": {Type: model.NodeTypeTask, Next: model.Next{"next": "join"},
				Performer: &model.Performer{Kind: model.PerformerProgram, Profile: "safe", Run: "true"}},
			"join": {Type: model.NodeTypeEnd, Join: model.JoinAll, Result: "success"},
		},
	}
	flowtest.PutProcessRuntimeTemplate(t, root, tmpl)
	// The sibling program holds the run's live owner until the test lets go.
	release := make(chan struct{})
	var releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(processes.SetProcessProgramPerformForTest(func(ctx context.Context, dispatch *executor.Dispatch) (executor.Result, error) {
		<-release
		return processObservation(dispatch.Command(), engine.ProgramSucceeded, 0), nil
	}))
	t.Cleanup(letGo) // before restoring the hook, which waits for the runtime
	t.Cleanup(processes.SetProcessRunScopeForTest("run_preempt_claimed", processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID}))
	created := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs", map[string]any{
		"id": "run_preempt_claimed", "templateId": "preempt-claimed", "authorizeProgramProfiles": []string{"safe"},
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	require.Eventually(t, func() bool {
		return len(flowtest.PeekPerformerRun(t, f, "run_preempt_claimed").Performers) == 1
	}, 5*time.Second, 10*time.Millisecond, "the agent node is delivered while the program runs: %+v",
		flowtest.PeekPerformerRun(t, f, "run_preempt_claimed"))

	rec := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/run_preempt_claimed/record-outcome", map[string]any{
		"nodeId": flowtest.PerformerNode, "outcome": "succeeded", "note": "done by hand",
	})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, engine.RunRunning, flowtest.PeekPerformerRun(t, f, "run_preempt_claimed").Status, "the program is still running")

	letGo()
	processes.WaitForProcessRunRuntimeForTest()
	processes.SweepProcessAgentDispatchesForTest()
	view := flowtest.ShowPerformerRun(t, f, "run_preempt_claimed")
	assert.Equal(t, engine.RunCompleted, view.Status, "%+v", view)
	require.Len(t, view.Performers, 1)
	assert.Equal(t, db.ProcessDispatchClosed, view.Performers[0].State)
}

// Scenario: `runs ls --performer` finds a run through a node attempt
// dispatched to the agent, not only through an agent-scope binding.
func TestProcessPerformer_PerformerFilterFindsDispatchedRuns(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	alice := flowtest.HavePerformerAgent(t, f, "crew", "pfil-1111-2222-3333-4444", "alice", "dev", "idle")
	bob := flowtest.HavePerformerAgent(t, f, "crew", "pfil-5555-2222-3333-4444", "bob", "reviewer", "idle")
	flowtest.StartPerformerRun(t, f, root, "run_filtered", flowtest.PerformerTemplate("filtered", flowtest.DevPerformer(), nil),
		processes.ProcessRunScopeForTest{Kind: "group", GroupID: g.ID})

	assert.Equal(t, []string{"run_filtered"}, listScopedRuns(t, f, url.Values{"performer": {alice}}))
	assert.Empty(t, listScopedRuns(t, f, url.Values{"performer": {bob}}))
}

// Scenario: a run started scoped to a group through the real API (no scope
// test hook) dispatches by the persisted scope, and the in-context read model
// shows the node's dispatch: who has it, the attempt, and when the turn was
// injected. The performer reference names the dispatched agent.
func TestProcessPerformer_PersistedGroupScopeAndContextDispatch(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	f.HaveGroup("crew")
	alice := flowtest.HavePerformerAgent(t, f, "crew", "pctx-1111-2222-3333-4444", "alice", "dev", "idle")
	flowtest.PutProcessRuntimeTemplate(t, root, flowtest.PerformerTemplate("in-context", flowtest.DevPerformer(), nil))
	created := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs", map[string]any{
		"id": "run_ctx", "templateId": "in-context", "group": "crew", "authorizeProgramProfiles": []string{},
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	processes.WaitForProcessDispatchForTest()

	rec := flowtest.ProcessRuntimeRequest(t, f, http.MethodGet, "/v1/process/context", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var context struct {
		Runs map[string]struct {
			Nodes []struct {
				ID        string `json:"id"`
				Performer struct {
					Ref string `json:"ref"`
				} `json:"performer"`
				Dispatch *struct {
					AgentID     string     `json:"agentId"`
					Name        string     `json:"name"`
					Attempt     int        `json:"attempt"`
					State       string     `json:"state"`
					DeliveredAt *time.Time `json:"deliveredAt"`
				} `json:"dispatch"`
			} `json:"nodes"`
		} `json:"runs"`
	}
	testharness.DecodeJSON(t, rec, &context)
	run, ok := context.Runs["run_ctx"]
	require.True(t, ok, rec.Body.String())
	var found bool
	for _, node := range run.Nodes {
		if node.ID != flowtest.PerformerNode {
			assert.Nil(t, node.Dispatch, node.ID)
			continue
		}
		found = true
		require.NotNil(t, node.Dispatch)
		assert.Equal(t, alice, node.Dispatch.AgentID)
		assert.Equal(t, "alice", node.Dispatch.Name)
		assert.Equal(t, 1, node.Dispatch.Attempt)
		assert.Equal(t, db.ProcessDispatchDelivered, node.Dispatch.State)
		assert.NotNil(t, node.Dispatch.DeliveredAt)
		assert.Equal(t, alice, node.Performer.Ref)
	}
	assert.True(t, found)
}
