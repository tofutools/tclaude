package agentd

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
)

// An entry that nobody handed in is named, and serve doesn't start.
func TestForProcesses_WhatIsMissingIsNamed(t *testing.T) {
	require.NoError(t, checkProcesses(), "a test program hands both lists in")
	was := theProcesses
	t.Cleanup(func() { theProcesses = was })
	theProcesses.Machine.CanSpawn = nil
	theProcesses.Missing = func() []string {
		lacks := ForProcesses()
		lacks.Rights.MayAmend = nil
		return processseam.Missing(lacks)
	}
	err := CheckFiles()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Machine.CanSpawn")
	assert.Contains(t, err.Error(), "for the processes: Rights.MayAmend")

	theProcesses.Missing = nil
	assert.ErrorContains(t, CheckFiles(), "Missing")
	assert.Greater(t, len(append(processseam.Missing(processseam.Processes{}), processseam.Missing(processseam.Agentd{})...)), 70)
}

// Only who is confirmed is the operator or an agent; everybody else is nobody, as is a caller that
// was never filled in.
func TestForProcesses_WhoAsks(t *testing.T) {
	assert.Equal(t, processseam.Nobody, processseam.Caller{}.Kind)
	for name, c := range map[string]struct {
		peer peer
		want processseam.Caller
	}{
		"no peer":                {peer{}, processseam.Caller{}},
		"not confirmed":          {peer{PID: 9}, processseam.Caller{}},
		"an agent not known":     {peer{PID: 9, HasClaudeAncestor: true}, processseam.Caller{}},
		"an agent":               {peer{PID: 9, HasClaudeAncestor: true, ConvID: "c"}, processseam.Caller{Kind: processseam.Agent, Conv: "c"}},
		"an agent with a token":  {peer{PID: 9, HasClaudeAncestor: true, ConvID: "c", HumanTokenValid: true}, processseam.Caller{Kind: processseam.Agent, Conv: "c"}},
		"the operator":           {peer{PID: 9, HumanTokenValid: true}, processseam.Caller{Kind: processseam.Operator}},
		"the operator's browser": {peer{DashboardHuman: true}, processseam.Caller{Kind: processseam.Operator}},
	} {
		assert.Equal(t, c.want, processCallerOf(requestWithPeer(&c.peer)), name)
	}
	assert.Equal(t, processseam.Caller{}, processCallerOf(httptest.NewRequest(http.MethodGet, "/", nil)), "a request that nobody marked")
}

// Whose word a change is recorded as is set in three places, each for a linked machine whose rights
// were checked just before. A new one is a decision.
func TestForProcesses_ActorIsSetOnlyForLinkedMachines(t *testing.T) {
	got := map[string]int{}
	for _, path := range daemonSourceFiles(t) {
		a, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		require.NoError(t, err)
		ast.Inspect(a, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && (s.Sel.Name == "WithActor" || s.Sel.Name == "ActorOf") {
				got[s.Sel.Name+" "+filepath.Base(path)]++
			}
			return true
		})
	}
	assert.Equal(t, map[string]int{
		"WithActor peer_import.go": 1, "WithActor peer_library.go": 1, "WithActor peer_process_manage.go": 1,
		"ActorOf process_request_actor.go": 1,
	}, got)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	assert.Empty(t, processseam.ActorOf(r), "none was set: nobody, not the operator")
	assert.Equal(t, "peer:x", processseam.ActorOf(r.WithContext(processseam.WithActor(context.Background(), "peer:x"))))
}

// A planned worker starts for the step that it was planned for, and once.
func TestForProcesses_PlannedWorker(t *testing.T) {
	setupTestDB(t)
	worker, status, _ := planProcessWorker(processseam.Plan{Run: "run_1", Node: "build", Group: &db.AgentGroup{ID: 1, Name: "crew"}, Profile: "none such", Name: "w"})
	assert.Equal(t, "profile_not_found", status)
	assert.True(t, worker == nil, "a plain nil, or the step would launch it")

	// The plan is empty: a launch that got past the two checks would panic.
	w := &plannedWorker{run: "run_1", node: "build"}
	for _, at := range [][2]string{{"run_2", "build"}, {"run_1", "test"}, {"", ""}} {
		out, fail := w.Launch(at[0], at[1], "agt_1")
		assert.Nil(t, out)
		require.NotNil(t, fail, at)
		assert.Contains(t, fail.Msg, "another step")
	}
	assert.False(t, w.launched.Load(), "a wrong step doesn't use it up")
	w.launched.Store(true)
	_, fail := w.Launch("run_1", "build", "agt_1")
	require.NotNil(t, fail)
	assert.Contains(t, fail.Msg, "launched already")
}

// What a linked machine may do with a run hangs on what the processes say of it: what can't be read
// counts as a run that spawns, and a view that isn't known is left out.
func TestForProcesses_LinkedMachineGetsTheStrictAnswer(t *testing.T) {
	m := theProcesses.Machine
	for _, snapshot := range []string{``, `{`, `{"nodes":3}`, `{"someFutureField":1}`} {
		assert.True(t, m.CanSpawn(&db.ProcessRun{TemplateSnapshotJSON: []byte(snapshot)}), "%q", snapshot)
	}
	doc := map[string]any{"future": "secret", "commands": "not a list"}
	m.Redact(doc)
	assert.NotContains(t, doc, "future")
	assert.NotEqual(t, "not a list", doc["commands"])
	events := map[string]any{"events": "not a list", "future": "secret"}
	m.RedactEvents(events)
	assert.NotEqual(t, "not a list", events["events"])
}
