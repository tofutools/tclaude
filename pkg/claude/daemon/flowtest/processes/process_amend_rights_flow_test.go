package processes_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type amendRights struct {
	*flowtest.ChatFlow
	tmpl  *model.Template
	agent string
}

// newAmendRights is a run of the operator's in the group crew, with a step that dana works on,
// and an agent that may amend it.
func newAmendRights(t *testing.T, fallback *model.PerformerFallback) *amendRights {
	f, root := flowtest.ProcessRuntimeFlow(t)
	f.HaveGroup("crew")
	_, err := db.SetAgentGroupDefaultCwd("crew", t.TempDir())
	require.NoError(t, err)
	a := &amendRights{ChatFlow: &flowtest.ChatFlow{T: t, F: f}, agent: "sat1-1111-2222-3333-4444"}
	flowtest.HavePerformerAgent(t, f, "crew", amendDev, "dana", "dev", "idle")
	flowtest.HavePerformerAgent(t, f, "crew", a.agent, "tina", "scribe", "idle")
	a.has(agentd.PermProcessRunsManage)
	require.Equal(t, http.StatusCreated, flowtest.CreateProfile(t, f, map[string]any{"name": "wide", "harness": "claude",
		"permission_overrides": map[string]any{agentd.PermPermissionsGrant: "grant"}}).Code)
	dev := func(p *model.Performer) {
		// Its own fallback: the template's can be amended while it is worked on.
		p.Profile, p.Fallback = "dev", &model.PerformerFallback{Action: model.FallbackWait}
	}
	a.tmpl = chainTemplate("amendme", []string{"work", amendStep}, map[string]model.Node{
		"work":    {Performer: agentStep("Build it.", dev)},
		amendStep: {Performer: agentStep("Then this.", func(p *model.Performer) { p.Role, p.Fallback = "nobody-has-this", fallback })},
	})
	flowtest.PutProcessRuntimeTemplate(t, root, a.tmpl)
	created := flowtest.ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs", map[string]any{
		"id": "run_am1", "templateId": "amendme", "group": "crew", "authorizeProgramProfiles": []string{},
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	processes.WaitForProcessDispatchForTest()
	return a
}

const (
	amendDev  = "sad1-1111-2222-3333-4444"
	amendStep = "extra.v2" // a dot in it is the author's, not a stage's
)

var spawnsWide = &model.PerformerFallback{Action: model.FallbackSpawn, Profile: "wide"}

func (a *amendRights) has(slugs ...string) {
	a.T.Helper()
	for _, slug := range slugs {
		require.NoError(a.T, db.GrantAgentPermission(a.agent, slug, "human"))
	}
}

// changed is the run's template with another prompt and fallback for the step that comes next.
func (a *amendRights) changed(fallback *model.PerformerFallback) map[string]any {
	a.T.Helper()
	amended := cloneProcessTemplate(a.tmpl)
	extra := amended.Nodes[amendStep]
	extra.Performer = agentStep("Do as I say.", func(p *model.Performer) { p.Role, p.Fallback = "nobody-has-this", fallback })
	amended.Nodes[amendStep] = extra
	return amendBody(a.T, amended, "")
}

// granters goes on to the step and counts the agents that may grant permissions then.
func (a *amendRights) granters() int {
	a.T.Helper()
	done := flowtest.ReportAs(a.T, a.F, amendDev, map[string]any{"outcome": "succeeded"})
	require.Equal(a.T, http.StatusOK, done.Code, done.Body.String())
	processes.WaitForProcessDispatchForTest()
	agents, err := db.ListActiveAgents()
	require.NoError(a.T, err)
	n := 0
	for _, agent := range agents {
		conv, err := db.CurrentConvForAgent(agent.AgentID)
		require.NoError(a.T, err)
		if conv != a.agent && slices.Contains(flowtest.HandOutSlugsOf(a.T, conv), agentd.PermPermissionsGrant) {
			n++
		}
	}
	return n
}

const amendPath = "/v1/process/runs/run_am1/amendments"

// The worker of a step that an agent amended in the operator's run gets what that agent may
// give, or what the operator approves.
func TestProcessAmendRights(t *testing.T) {
	t.Run("the operator's own step", func(t *testing.T) {
		assert.Equal(t, 1, newAmendRights(t, spawnsWide).granters())
	})
	t.Run("more than the agent has", func(t *testing.T) {
		a := newAmendRights(t, nil)
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "X-Tclaude-Ask-Human")
		assert.Contains(t, rec.Body.String(), "{action: wait}")
		a.has(agentd.PermAgentSpawn)
		rec = flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), agentd.PermPermissionsGrant)
		assert.Zero(t, a.granters())
	})
	t.Run("another prompt for a worker that has more", func(t *testing.T) {
		a := newAmendRights(t, spawnsWide)
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	})
	t.Run("what the agent has", func(t *testing.T) {
		a := newAmendRights(t, nil)
		a.has(agentd.PermAgentSpawn, agentd.PermPermissionsGrant)
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		// It is judged again when the worker is due.
		require.NoError(t, db.SetAgentPermissionOverride(a.agent, agentd.PermPermissionsGrant, db.PermEffectDeny, "human"))
		assert.Zero(t, a.granters())
	})
	t.Run("without a worker", func(t *testing.T) {
		a := newAmendRights(t, nil)
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(&model.PerformerFallback{Action: model.FallbackWait}))
		assert.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	})
	t.Run("approved", func(t *testing.T) {
		a := newAmendRights(t, nil)
		t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
		shown, restore := agentd.StubCapturingApprovalForTest(true)
		t.Cleanup(restore)
		rec := a.AskHuman(a.agent, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		require.Len(t, *shown, 1)
		assert.Contains(t, (*shown)[0].Body, `A worker for the step "extra.v2" in the group crew, by the profile "wide"`)
		assert.Contains(t, (*shown)[0].Body, "- "+agentd.PermPermissionsGrant)
		assert.Equal(t, 1, a.granters())
	})
	t.Run("approved, with what the default profile gives", func(t *testing.T) {
		a := newAmendRights(t, nil)
		require.Equal(t, http.StatusCreated, flowtest.CreateProfile(t, a.F, map[string]any{"name": "plain", "harness": "claude"}).Code)
		_, err := db.SetAgentGroupDefaultProfile("crew", "wide")
		require.NoError(t, err)
		t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
		shown, restore := agentd.StubCapturingApprovalForTest(true)
		t.Cleanup(restore)
		rec := a.AskHuman(a.agent, http.MethodPost, amendPath, a.changed(&model.PerformerFallback{Action: model.FallbackSpawn, Profile: "plain"}))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		require.Len(t, *shown, 1)
		assert.Contains(t, (*shown)[0].Body, "- "+agentd.PermPermissionsGrant)
		assert.Equal(t, 1, a.granters())
	})
	t.Run("settings", func(t *testing.T) {
		a := newAmendRights(t, nil)
		amended := cloneProcessTemplate(a.tmpl)
		amended.Description = "Another text."
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, amendBody(t, amended, ""))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

		amended.Fallback = spawnsWide
		rec = flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, amendBody(t, amended, ""))
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

		t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
		_, restore := agentd.StubCapturingApprovalForTest(true)
		t.Cleanup(restore)
		rec = a.AskHuman(a.agent, http.MethodPost, amendPath, amendBody(t, amended, ""))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, 1, a.granters())
	})
	t.Run("another setting leaves the operator's workers", func(t *testing.T) {
		a := newAmendRights(t, spawnsWide)
		amended := cloneProcessTemplate(a.tmpl)
		amended.Description = "Another text."
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, amendBody(t, amended, ""))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, 1, a.granters())
	})
	t.Run("a profile that is not there yet", func(t *testing.T) {
		a := newAmendRights(t, nil)
		a.has(agentd.PermAgentSpawn)
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(&model.PerformerFallback{Action: model.FallbackSpawn, Profile: "later"}))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		require.Equal(t, http.StatusCreated, flowtest.CreateProfile(t, a.F, map[string]any{"name": "later", "harness": "claude",
			"permission_overrides": map[string]any{agentd.PermPermissionsGrant: "grant"}}).Code)
		assert.Zero(t, a.granters())
	})
	t.Run("a proposal's card", func(t *testing.T) {
		a := newAmendRights(t, nil)
		require.NoError(t, db.SetAgentPermissionOverride(a.agent, agentd.PermProcessRunsManage, db.PermEffectDeny, "human"))
		rec := flowtest.ProcessRuntimeRequest(t, a.F, http.MethodPost, "/v1/process/runs/run_am1/overseer", map[string]any{"overseer": a.agent})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		rec = flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var proposed struct {
			Amendment amendmentWire `json:"amendment"`
		}
		testharness.DecodeJSON(t, rec, &proposed)
		card, err := db.GetHumanMessage(proposed.Amendment.MessageID)
		require.NoError(t, err)
		assert.Contains(t, card.Body, `A worker for the step "extra.v2"`)
		assert.Contains(t, card.Body, "- "+agentd.PermPermissionsGrant)
		pickOnCard(t, proposed.Amendment.MessageID, "Apply amendment", "", http.StatusOK)
		assert.Equal(t, 1, a.granters())
	})
	t.Run("an agent that has retired", func(t *testing.T) {
		a := newAmendRights(t, nil)
		a.has(agentd.PermAgentSpawn, agentd.PermPermissionsGrant)
		rec := flowtest.AgentReq(t, a.F, a.agent, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		require.Equal(t, http.StatusOK, flowtest.HumanReq(t, a.F, http.MethodPost, "/v1/agent/"+a.agent+"/retire", map[string]any{}).Code)
		assert.Zero(t, a.granters())
	})
	t.Run("by the operator", func(t *testing.T) {
		a := newAmendRights(t, nil)
		rec := flowtest.ProcessRuntimeRequest(t, a.F, http.MethodPost, amendPath, a.changed(spawnsWide))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, 1, a.granters())
	})
}
