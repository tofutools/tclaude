package taskboard_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: an agent that cannot read a board uses one task of it with --ask-human. The
// operator is asked once and lets that one call through; without a yes the answer is the
// same as for an id that is not there.
func TestTaskboardAskHuman_ForATaskItCannotRead(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	const outsider = "tb-outsider-4444"
	h.agent(t, outsider)
	task := h.add("ship it", "next")
	call := func(ask bool, method, path string, body any) *httptest.ResponseRecorder {
		req := testharness.JSONRequest(t, method, "/v1/taskboard/tasks/"+path, body)
		if ask {
			req.Header.Set("X-Tclaude-Ask-Human", "30s")
		}
		return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, outsider))
	}
	comments := func() int {
		got, err := db.ListGroupTaskComments(task.ID)
		require.NoError(t, err)
		return len(got)
	}
	const missing = "tk_00000000"
	comment := map[string]any{"body": "from outside"}
	absent := call(false, http.MethodPost, missing+"/comments", comment)
	require.Equal(t, http.StatusNotFound, absent.Code)

	asked, restore := agentd.StubCountingApprovalForTest(false)
	assert.Equal(t, http.StatusNotFound, call(false, http.MethodPost, task.ID+"/comments", comment).Code)
	assert.Zero(t, asked(), "nobody is asked who did not ask for it")
	for _, id := range []string{missing, task.ID} {
		rec := call(true, http.MethodPost, id+"/comments", comment)
		assert.Equal(t, http.StatusNotFound, rec.Code, id)
		assert.JSONEq(t, `{"code":"not_found","error":"no such task `+id+`"}`, rec.Body.String())
	}
	assert.EqualValues(t, 1, asked(), "only for the one that is there")
	assert.Zero(t, comments())
	restore()

	asked, restore = agentd.StubCountingApprovalForTest(true)
	defer restore()
	rec := call(true, http.MethodPost, task.ID+"/comments", comment)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.EqualValues(t, 1, asked(), "asked once")
	assert.Equal(t, 1, comments())
	rec = call(true, http.MethodPatch, task.ID, map[string]any{"title": "ship it today"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.EqualValues(t, 2, asked())
	assert.Equal(t, http.StatusOK, call(true, http.MethodGet, task.ID, nil).Code)
	assert.EqualValues(t, 3, asked())
	assert.Equal(t, http.StatusNotFound, call(false, http.MethodGet, task.ID, nil).Code, "it held for that call alone")
}

// Scenario: an owner of the group writes its board, but was denied reading it. Asking does
// not get around that: only the operator's yes does.
func TestTaskboardAskHuman_NotAroundADeny(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	task := h.add("ship it", "next")
	require.NoError(t, db.SetAgentPermissionOverride(h.lead, agentd.PermTaskboardRead, db.PermEffectDeny, "test"))
	edit := func() int {
		req := testharness.JSONRequest(t, http.MethodPatch, "/v1/taskboard/tasks/"+task.ID, map[string]any{"title": "mine"})
		req.Header.Set("X-Tclaude-Ask-Human", "30s")
		return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, h.lead)).Code
	}
	for yes, want := range map[bool]int{false: http.StatusNotFound, true: http.StatusOK} {
		asked, restore := agentd.StubCountingApprovalForTest(yes)
		assert.Equal(t, want, edit())
		assert.EqualValues(t, 1, asked())
		restore()
	}
}

// Scenario: assigning asks for just that, and nobody is asked for what cannot work.
func TestTaskboardAskHuman_AsksForWhatIsNeeded(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	const outsider = "tb-outsider-4444"
	h.agent(t, outsider)
	task := h.add("ship it", "next")
	call := func(method, path string, body any) int {
		req := testharness.JSONRequest(t, method, "/v1/taskboard/tasks/"+task.ID+path, body)
		req.Header.Set("X-Tclaude-Ask-Human", "30s")
		return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, outsider)).Code
	}
	asked, restore := agentd.StubCountingApprovalForTest(true)
	defer restore()
	assert.Equal(t, http.StatusOK, call(http.MethodPost, "/assign", map[string]any{"to": tbAgentID(t, h.worker)}))
	assert.EqualValues(t, 1, asked(), "asked once")
	require.NoError(t, db.ArchiveAgentGroup("crew"))
	assert.Equal(t, http.StatusNotFound, call(http.MethodPatch, "", map[string]any{"title": "late"}))
	assert.EqualValues(t, 1, asked())
}
