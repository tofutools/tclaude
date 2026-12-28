package taskboard_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// A task board keeps its own history, so the trail has only what was refused.
func TestAudit_TaskBoardRecordsRefusals(t *testing.T) {
	h := newTaskboardFlow(t)
	const member, outsider = "tb-audit-member", "tb-audit-outsider"
	const text = "NOT-FOR-THE-AUDIT-TRAIL"
	h.agent(t, member)
	h.agent(t, outsider)
	h.f.HaveGroup("crew")
	h.f.HaveMember("crew", member)
	h.groupWrites("crew")
	task := h.task(h.call(member, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "a task"}), http.StatusCreated)
	comments := "/v1/taskboard/tasks/" + task.ID + "/comments"
	require.Less(t, h.call(member, http.MethodPost, comments, map[string]any{"body": text}).Code, 300)
	assert.Empty(t, flowtest.AuditRows(t, "taskboard.comment"))
	rec := h.call(outsider, http.MethodPost, comments, map[string]any{"body": text})
	require.GreaterOrEqual(t, rec.Code, 400)
	row := flowtest.RequireOneAuditRow(t, "taskboard.comment", rec.Code)
	assert.Equal(t, outsider, row.ActorConv)
	assert.Contains(t, row.Path, task.ID)
	assert.NotContains(t, row.Detail+row.TargetLabel+row.Path, text)
}
