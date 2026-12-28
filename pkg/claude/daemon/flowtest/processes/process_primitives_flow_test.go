package processes_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// tk_e46af423: the primitives a "way of working" needs. A step can be
// performed by the group's lead; it can be bound to the agent that performed
// another step (sameAs) or kept from every agent that performed others
// (differentFrom); and a step can declare outputs its performer reports,
// which later steps' prompts read as {{ outputs.name }}.

func agentStep(prompt string, edit func(*model.Performer)) *model.Performer {
	performer := &model.Performer{Kind: model.PerformerAgent, Prompt: prompt}
	if edit != nil {
		edit(performer)
	}
	return performer
}

// chainTemplate is start → steps[0] → … → end, each step an agent task.
func chainTemplate(id string, steps []string, nodes map[string]model.Node) *model.Template {
	tmpl := &model.Template{APIVersion: model.APIVersion, Kind: model.Kind, ID: id, Start: "start",
		Nodes: map[string]model.Node{"start": {Type: model.NodeTypeStart, Next: model.Next{"next": steps[0]}},
			"end": {Type: model.NodeTypeEnd, Result: "success"}}}
	for i, step := range steps {
		node := nodes[step]
		node.Type = model.NodeTypeTask
		next := "end"
		if i+1 < len(steps) {
			next = steps[i+1]
		}
		node.Next = model.Next{"next": next}
		tmpl.Nodes[step] = node
	}
	return tmpl
}

// commandFor is the run's outstanding command for node, or fails.
func commandFor(t *testing.T, view flowtest.PerformerRunView, node string) (agentID string, attempt int, state string) {
	t.Helper()
	for _, command := range view.Commands {
		if command.NodeID == node {
			require.NotNil(t, command.Performer, "%+v", view)
			return command.Performer.AgentID, command.Attempt, command.State
		}
	}
	t.Fatalf("no command for %s: %+v", node, view.Commands)
	return "", 0, ""
}

func resolutionOf(t *testing.T, view flowtest.PerformerRunView, node string) string {
	t.Helper()
	for _, command := range view.Commands {
		if command.NodeID == node && command.Performer != nil {
			return command.Performer.Resolution
		}
	}
	t.Fatalf("no command for %s", node)
	return ""
}

func reportStep(t *testing.T, f *testharness.Flow, conv, runID, node string, attempt int, extra map[string]any) {
	t.Helper()
	body := map[string]any{"runId": runID, "nodeId": node, "attempt": attempt, "outcome": "succeeded", "note": "done"}
	for k, v := range extra {
		body[k] = v
	}
	rec := flowtest.ReportAs(t, f, conv, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Scenario: "the group lead" is the member with the role lead; with none, a
// member that owns the group; with neither, the step waits and says why.
func TestProcessLeadSelector_RoleLeadThenOwnerThenWaits(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	flowtest.HavePerformerAgent(t, f, "crew", "ldev-1111-2222-3333-4444", "alice", "dev", "idle")
	const ownerConv = "lown-1111-2222-3333-4444"
	owner := flowtest.HavePerformerAgent(t, f, "crew", ownerConv, "olga", "dev", "working")
	merge := chainTemplate("lead-merge", []string{"merge"}, map[string]model.Node{
		"merge": {Performer: agentStep("Check the PR and merge it.", func(p *model.Performer) {
			p.Lead = true
			p.Fallback = &model.PerformerFallback{Action: model.FallbackWait}
		})},
	})

	waiting := flowtest.StartPerformerRun(t, f, root, "run_lead_none", merge, groupScope(g))
	_, _, state := commandFor(t, waiting, "merge")
	assert.Equal(t, db.ProcessDispatchNeedsPerformer, state)
	assert.Contains(t, waiting.Commands[0].Performer.WaitReason, "the group has no lead")

	require.NoError(t, db.AddAgentGroupOwner(g.ID, ownerConv, ""))
	byOwner := flowtest.StartPerformerRun(t, f, root, "run_lead_owner", merge, groupScope(g))
	agentID, _, _ := commandFor(t, byOwner, "merge")
	assert.Equal(t, owner, agentID, "with no lead role, the member that owns the group leads it")
	assert.Equal(t, "lead", resolutionOf(t, byOwner, "merge"))

	lena := flowtest.HavePerformerAgent(t, f, "crew", "lead-1111-2222-3333-4444", "lena", "lead", "working")
	byRole := flowtest.StartPerformerRun(t, f, root, "run_lead_role", merge, groupScope(g))
	agentID, _, _ = commandFor(t, byRole, "merge")
	assert.Equal(t, lena, agentID, "the member with the role lead comes first, busy or not")
}

// Scenario: a reviewer must differ from the implementor, and a fix-up goes
// back to the implementor (sameAs) even though "anyone" would prefer the idle
// reviewer. With only one dev, the independent review falls back to a
// spawn-free wait that says why.
func TestProcessPerformerConstraints_SameAsAndDifferentFrom(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const aliceConv, bobConv = "cdev-1111-2222-3333-4444", "cdvb-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "crew", aliceConv, "alice", "dev", "idle")
	tmpl := chainTemplate("constraints", []string{"implement", "review", "fixup"}, map[string]model.Node{
		"implement": {Performer: agentStep("Implement it.", func(p *model.Performer) { p.Role = "dev" })},
		"review": {Performer: agentStep("Review it independently.", func(p *model.Performer) {
			p.Role = "dev"
			p.DifferentFrom = []string{"implement"}
			p.Fallback = &model.PerformerFallback{Action: model.FallbackWait}
		})},
		"fixup": {Performer: agentStep("Apply the review.", func(p *model.Performer) {
			p.Anyone = true
			p.SameAs = "implement"
		})},
	})

	const runID = "run_constraints"
	view := flowtest.StartPerformerRun(t, f, root, runID, tmpl, groupScope(g))
	agentID, attempt, _ := commandFor(t, view, "implement")
	require.Equal(t, alice, agentID)
	reportStep(t, f, aliceConv, runID, "implement", attempt, nil)

	view = flowtest.ShowPerformerRun(t, f, runID)
	_, _, state := commandFor(t, view, "review")
	assert.Equal(t, db.ProcessDispatchNeedsPerformer, state, "alice implemented it, so she cannot review it")
	assert.Contains(t, view.Commands[0].Performer.WaitReason, "without having performed implement")

	bob := flowtest.HavePerformerAgent(t, f, "crew", bobConv, "bob", "dev", "idle")
	flowtest.SetConvStatus(t, aliceConv, "working")
	processes.SweepProcessAgentDispatchesForTest()
	view = flowtest.ShowPerformerRun(t, f, runID)
	agentID, attempt, _ = commandFor(t, view, "review")
	require.Equal(t, bob, agentID, "a new dev who did not implement it takes the review")
	reportStep(t, f, bobConv, runID, "review", attempt, nil)

	view = flowtest.ShowPerformerRun(t, f, runID)
	agentID, attempt, _ = commandFor(t, view, "fixup")
	assert.Equal(t, alice, agentID, "the fix-up goes back to the implementor, busy as she is, not to idle bob")
	assert.Equal(t, "same_as", resolutionOf(t, view, "fixup"))
	reportStep(t, f, aliceConv, runID, "fixup", attempt, nil)
	assert.Equal(t, engine.RunCompleted, flowtest.ShowPerformerRun(t, f, runID).Status)
}

// Scenario: a run bound to one agent cannot hand a differentFrom step to
// anyone else, so the step waits and says why instead of ignoring the rule.
func TestProcessPerformerConstraints_AgentScopedRunWaitsOnDifferentFrom(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	f.HaveGroup("crew")
	const aliceConv = "cdsa-1111-2222-3333-4444"
	alice := flowtest.HavePerformerAgent(t, f, "crew", aliceConv, "alice", "dev", "idle")
	tmpl := chainTemplate("constraints-bound", []string{"implement", "review"}, map[string]model.Node{
		"implement": {Performer: agentStep("Implement it.", nil)},
		"review": {Performer: agentStep("Review it independently.", func(p *model.Performer) {
			p.DifferentFrom = []string{"implement"}
		})},
	})

	const runID = "run_constraints_bound"
	view := flowtest.StartPerformerRun(t, f, root, runID, tmpl, processes.ProcessRunScopeForTest{Kind: "agent", AgentID: alice})
	agentID, attempt, _ := commandFor(t, view, "implement")
	require.Equal(t, alice, agentID)
	reportStep(t, f, aliceConv, runID, "implement", attempt, nil)

	view = flowtest.ShowPerformerRun(t, f, runID)
	_, _, state := commandFor(t, view, "review")
	assert.Equal(t, db.ProcessDispatchNeedsPerformer, state)
	assert.Contains(t, view.Commands[0].Performer.WaitReason, "the run is bound to that agent")
	assert.Len(t, flowtest.ProcessInbox(t, aliceConv), 1, "alice is not handed the review of her own work")
}

// Scenario: two reviewers alongside each other, the first one declared
// different from the second. They are dispatched together, the first one
// first; both would take the one idle reviewer, but differentFrom holds both
// ways, so the second goes to the busy one.
func TestProcessPerformerConstraints_ParallelReviewersAreDistinct(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	rita := flowtest.HavePerformerAgent(t, f, "crew", "prva-1111-2222-3333-4444", "rita", "reviewer", "idle")
	ravi := flowtest.HavePerformerAgent(t, f, "crew", "prvb-1111-2222-3333-4444", "ravi", "reviewer", "working")
	reviewer := func(prompt string, edit func(*model.Performer)) model.Node {
		return model.Node{Type: model.NodeTypeTask, Next: model.Next{"next": "join"},
			Performer: agentStep(prompt, func(p *model.Performer) {
				p.Role = "reviewer"
				if edit != nil {
					edit(p)
				}
			})}
	}
	tmpl := &model.Template{APIVersion: model.APIVersion, Kind: model.Kind, ID: "two-reviewers", Start: "fork",
		Nodes: map[string]model.Node{
			"fork":     {Type: model.NodeTypeParallel, Next: model.Next{"a": "review-a", "b": "review-b"}},
			"review-a": reviewer("Review it.", func(p *model.Performer) { p.DifferentFrom = []string{"review-b"} }),
			"review-b": reviewer("Review it too.", nil),
			"join":     {Type: model.NodeTypeEnd, Join: model.JoinAll, Result: "success"},
		}}
	view := flowtest.StartPerformerRun(t, f, root, "run_distinct", tmpl, groupScope(g))
	a, _, _ := commandFor(t, view, "review-a")
	b, _, _ := commandFor(t, view, "review-b")
	assert.Equal(t, rita, a, "the idle reviewer takes the first review")
	assert.Equal(t, ravi, b, "the second review may not go to the first one's reviewer, though it names no constraint")
}

// Scenario: a plan step's output reaches the build step's prompt, and the
// build step's PR reaches the check step with the plan. A success that leaves
// an output out is refused at its own step; a name the step does not declare
// is refused too. With one output, the note is it.
func TestProcessStepOutputs_PassOnToLaterPrompts(t *testing.T) {
	f, root := flowtest.ProcessRuntimeFlow(t)
	g := f.HaveGroup("crew")
	const devConv = "odev-1111-2222-3333-4444"
	flowtest.HavePerformerAgent(t, f, "crew", devConv, "alice", "dev", "idle")
	dev := func(prompt string) *model.Performer {
		return agentStep(prompt, func(p *model.Performer) { p.Role = "dev" })
	}
	tmpl := chainTemplate("outputs", []string{"plan", "build", "check"}, map[string]model.Node{
		"plan":  {Performer: dev("Plan the change."), Captures: []string{"plan"}},
		"build": {Performer: dev("Build this plan:\n{{ outputs.plan }}"), Captures: []string{"pr", "branch"}},
		"check": {Performer: dev("Check {{outputs.pr}} on {{ outputs.branch }} against the plan:\n{{outputs.plan}}")},
	})

	const runID = "run_outputs"
	view := flowtest.StartPerformerRun(t, f, root, runID, tmpl, groupScope(g))
	_, attempt, _ := commandFor(t, view, "plan")
	inbox := flowtest.ProcessInbox(t, devConv)
	require.Len(t, inbox, 1)
	assert.Contains(t, inbox[0].Body, "--output plan=")
	assert.Contains(t, inbox[0].Body, "This step's output, plan, goes to later steps")

	missing := flowtest.ReportAs(t, f, devConv, map[string]any{"runId": runID, "nodeId": "plan", "attempt": attempt, "outcome": "succeeded"})
	assert.Equal(t, http.StatusUnprocessableEntity, missing.Code)
	assert.Contains(t, missing.Body.String(), `this step must report its output \"plan\"`)
	unknown := flowtest.ReportAs(t, f, devConv, map[string]any{"runId": runID, "nodeId": "plan", "attempt": attempt,
		"outcome": "succeeded", "note": "x", "outputs": map[string]any{"pr": "#1"}})
	assert.Equal(t, http.StatusUnprocessableEntity, unknown.Code)
	assert.Contains(t, unknown.Body.String(), `\"pr\" is not one`)
	reportStep(t, f, devConv, runID, "plan", attempt, map[string]any{"note": "1. add a filter field\n2. save it per user"})

	view = flowtest.ShowPerformerRun(t, f, runID)
	_, attempt, _ = commandFor(t, view, "build")
	inbox = flowtest.ProcessInbox(t, devConv)
	require.Len(t, inbox, 2)
	assert.Contains(t, inbox[1].Body,
		"Build this plan:\n[output plan, reported by an earlier step:]\n1. add a filter field\n2. save it per user\n[end of output plan]",
		"the value is marked as another step's report, not the template's own words")
	assert.Contains(t, inbox[1].Body, `--output pr="<value>" --output branch="<value>"`)
	onlyOne := flowtest.ReportAs(t, f, devConv, map[string]any{"runId": runID, "nodeId": "build", "attempt": attempt,
		"outcome": "succeeded", "note": "PR is up", "outputs": map[string]any{"pr": "PR #51"}})
	assert.Equal(t, http.StatusUnprocessableEntity, onlyOne.Code, "with two outputs the note stands in for neither")
	assert.Contains(t, onlyOne.Body.String(), `\"branch\"`)
	reportStep(t, f, devConv, runID, "build", attempt, map[string]any{"outputs": map[string]any{"pr": "PR #51", "branch": "saved-filters"}})

	view = flowtest.ShowPerformerRun(t, f, runID)
	_, attempt, _ = commandFor(t, view, "check")
	inbox = flowtest.ProcessInbox(t, devConv)
	require.Len(t, inbox, 3)
	assert.Contains(t, inbox[2].Body, "Check [output pr, reported by an earlier step:]\nPR #51\n[end of output pr] on")
	assert.Contains(t, inbox[2].Body, "\nsaved-filters\n[end of output branch] against the plan:")
	assert.Contains(t, inbox[2].Body, "\n1. add a filter field\n2. save it per user\n[end of output plan]")
	reportStep(t, f, devConv, runID, "check", attempt, nil)

	view = flowtest.ShowPerformerRun(t, f, runID)
	assert.Equal(t, engine.RunCompleted, view.Status)
	outputs := map[string]map[string]string{}
	for _, performer := range view.Performers {
		if len(performer.Outputs) > 0 {
			outputs[performer.NodeID] = performer.Outputs
		}
	}
	assert.Equal(t, map[string]map[string]string{
		"plan":  {"plan": "1. add a filter field\n2. save it per user"},
		"build": {"pr": "PR #51", "branch": "saved-filters"},
	}, outputs, "the run view shows what each step reported")
}

// Scenario: between storing a report and applying it, something else settles
// the attempt. When that was a dispatch pass applying this same report, the
// performer is told it was accepted and later steps keep its outputs. When a
// person settled the attempt, the report is refused and its outputs are gone.
func TestProcessReport_SettledBetweenStoringAndApplying(t *testing.T) {
	const devConv = "rdev-1111-2222-3333-4444"
	start := func(t *testing.T, runID string) (*testharness.Flow, int) {
		f, root := flowtest.ProcessRuntimeFlow(t)
		g := f.HaveGroup("crew")
		flowtest.HavePerformerAgent(t, f, "crew", devConv, "alice", "dev", "idle")
		dev := func(prompt string) *model.Performer {
			return agentStep(prompt, func(p *model.Performer) { p.Role = "dev" })
		}
		view := flowtest.StartPerformerRun(t, f, root, runID, chainTemplate("race", []string{"plan", "build"}, map[string]model.Node{
			"plan":  {Performer: dev("Plan the change."), Captures: []string{"plan"}},
			"build": {Performer: dev("Build this plan:\n{{ outputs.plan }}")},
		}), groupScope(g))
		_, attempt, _ := commandFor(t, view, "plan")
		return f, attempt
	}
	report := func(runID string, attempt int) map[string]any {
		return map[string]any{"runId": runID, "nodeId": "plan", "attempt": attempt, "outcome": "succeeded", "note": "add a filter"}
	}
	planOutputs := func(t *testing.T, f *testharness.Flow, runID string) map[string]string {
		for _, performer := range flowtest.ShowPerformerRun(t, f, runID).Performers {
			if performer.NodeID == "plan" {
				return performer.Outputs
			}
		}
		t.Fatal("no performer for plan")
		return nil
	}

	t.Run("by a pass that applied this report", func(t *testing.T) {
		const runID = "run_report_pass"
		f, attempt := start(t, runID)
		processes.SetProcessReportRecordedForTest(t, processes.SweepProcessAgentDispatchesForTest)
		rec := flowtest.ReportAs(t, f, devConv, report(runID, attempt))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"status":"accepted"`)
		processes.WaitForProcessDispatchForTest()

		assert.Equal(t, map[string]string{"plan": "add a filter"}, planOutputs(t, f, runID))
		kinds, _ := performerEventKinds(t, f, runID)
		assert.Equal(t, 1, countKind(kinds, "agent_reported"), "applied once: %v", kinds)
	})

	t.Run("by a person", func(t *testing.T) {
		const runID = "run_report_person"
		f, attempt := start(t, runID)
		processes.SetProcessReportRecordedForTest(t, func() {
			settled := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs/"+runID+"/record-outcome", map[string]any{
				"nodeId": "plan", "outcome": "succeeded", "note": "done by hand",
			})
			require.Less(t, settled.Code, 300, settled.Body.String())
		})
		rec := flowtest.ReportAs(t, f, devConv, report(runID, attempt))
		assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "process_report_stale")
		assert.Empty(t, planOutputs(t, f, runID), "outputs of a report the run did not take")
	})
}

// Scenario: the new fields validate: lead is a selector like the others,
// sameAs and differentFrom name other agent steps and do not contradict,
// an assignee leaves no room for a constraint, outputs are declared once and
// only plain agent tasks can run one, and an output nobody declares is a
// warning.
func TestProcessPrimitives_Validation(t *testing.T) {
	f, _ := flowtest.ProcessRuntimeFlow(t)
	type finding struct{ Code, Severity string }
	validate := func(tmpl *model.Template) []finding {
		t.Helper()
		rec := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/validate", map[string]any{"template": tmpl})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Diagnostics []finding `json:"diagnostics"`
		}
		testharness.DecodeJSON(t, rec, &body)
		return body.Diagnostics
	}
	codes := func(tmpl *model.Template) []string {
		var out []string
		for _, d := range validate(tmpl) {
			out = append(out, d.Code)
		}
		return out
	}
	two := func(first, second *model.Performer, captures ...[]string) *model.Template {
		nodes := map[string]model.Node{"one": {Performer: first}, "two": {Performer: second}}
		if len(captures) > 0 {
			one := nodes["one"]
			one.Captures = captures[0]
			nodes["one"] = one
		}
		if len(captures) > 1 {
			two := nodes["two"]
			two.Captures = captures[1]
			nodes["two"] = two
		}
		return chainTemplate("primitives", []string{"one", "two"}, nodes)
	}
	plain := func() *model.Performer { return agentStep("Do it.", func(p *model.Performer) { p.Role = "dev" }) }
	with := func(edit func(*model.Performer)) *model.Performer {
		return agentStep("Do it.", edit)
	}

	assert.Empty(t, codes(two(plain(), with(func(p *model.Performer) {
		p.Lead, p.SameAs = true, "one"
	}))))
	assert.Contains(t, codes(two(plain(), with(func(p *model.Performer) { p.Lead, p.Role = true, "dev" }))), "conflicting_performer_selector")
	assert.Contains(t, codes(two(plain(), with(func(p *model.Performer) { p.SameAs = "nope" }))), "invalid_performer_constraint")
	assert.Contains(t, codes(two(plain(), with(func(p *model.Performer) { p.DifferentFrom = []string{"two"} }))), "invalid_performer_constraint")
	assert.Contains(t, codes(two(plain(), with(func(p *model.Performer) {
		p.SameAs, p.DifferentFrom = "one", []string{"one"}
	}))), "conflicting_performer_constraint")
	assert.Contains(t, codes(two(plain(), with(func(p *model.Performer) {
		p.Assignee, p.DifferentFrom = "alice", []string{"one"}
	}))), "conflicting_performer_constraint")
	assert.Contains(t, codes(two(plain(), &model.Performer{Kind: model.PerformerProgram, Run: "true", SameAs: "one"})),
		"kind_scoped_field", "a program step has no performer constraints")
	assert.Contains(t, codes(two(plain(), plain(), []string{"pr"}, []string{"pr"})), "duplicate_capture")
	assert.Contains(t, validate(two(plain(), with(func(p *model.Performer) { p.Prompt = "Check {{ outputs.pr }}." }))),
		finding{Code: "unknown_capture_ref", Severity: "warning"})
	assert.NotContains(t, codes(two(plain(), with(func(p *model.Performer) { p.Prompt = "Check {{ outputs.pr }}." }), []string{"pr"})),
		"unknown_capture_ref")
}
