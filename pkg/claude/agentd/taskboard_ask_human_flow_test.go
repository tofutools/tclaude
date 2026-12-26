package agentd_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// Scenario: an agent that cannot read a board uses one task of it with --ask-human. The
// operator is asked once and lets that one call through; without a yes the answer is the
// same as for an id that is not there.
func TestTaskboardAskHuman_ForATaskItCannotRead(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	const outsider = "tb-outsider-4444"
	h.agent(t, outsider)
	task := h.add("ship it", "now")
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
