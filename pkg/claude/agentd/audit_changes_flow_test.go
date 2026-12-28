package agentd_test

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

// Each action below is recorded once, with who did it and on what, whether it
// was done or refused, and without what was written in it.

func auditRows(t *testing.T, verb string) []db.AuditLogEntry {
	t.Helper()
	rows, err := db.ListAuditLog(db.AuditLogFilter{Verb: verb})
	require.NoError(t, err)
	return rows
}

// requireOneAuditRow is the only row of verb, with the given status.
func requireOneAuditRow(t *testing.T, verb string, status int) db.AuditLogEntry {
	t.Helper()
	rows := auditRows(t, verb)
	require.Len(t, rows, 1, "rows with verb %q", verb)
	assert.Equal(t, status, rows[0].Status, verb)
	return rows[0]
}

func TestAudit_GitLabProxyActions(t *testing.T) {
	const secret = "NOT-FOR-THE-AUDIT-TRAIL"
	f, _, _ := glWorld(t, []string{"gitlab.contoso.test/*"})
	res := gitProxyPost(t, f, "/v1/gitlab/mr/create", map[string]any{"title": secret, "body": secret, "base": "main"})
	require.Equal(t, http.StatusForbidden, res.Code, res.Body.String())
	row := requireOneAuditRow(t, "gitlab.mr.create", http.StatusForbidden)
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, gitProxyTestConv, row.ActorConv)
	assert.NotContains(t, row.Detail+row.TargetLabel+row.Path, secret)

	require.NoError(t, db.GrantAgentPermission(gitProxyTestConv, agentd.PermGitLabRead, "test"))
	res = gitProxyPost(t, f, "/v1/gitlab/mr/list", map[string]any{})
	row = requireOneAuditRow(t, "gitlab.mr.list", res.Code)
	assert.Equal(t, gitProxyTestConv, row.ActorConv)
}

func TestAudit_PeerReach(t *testing.T) {
	fh := newFedHarness(t)
	f := fh.F
	const conv = "019fe740-43a4-7023-b8ae-1ee64459f3b1"
	f.HaveGroup("ops")
	f.HaveConvWithTitle(conv, "reach-agent")
	f.HaveMember("ops", conv)
	body := map[string]any{"target": conv, "slugs": []string{"message.direct"}, "peer": "bob/builders"}
	code, _, raw := peerReach(t, fh, body)
	require.Equal(t, http.StatusOK, code, raw)
	row := requireOneAuditRow(t, "permissions.peer-reach", http.StatusOK)
	assert.Equal(t, db.AuditActorHuman, row.ActorKind)
	assert.Equal(t, conv, row.TargetConv)
	assert.Equal(t, "add peer=bob/builders: message.direct", row.Detail)

	require.Equal(t, http.StatusForbidden, agentReq(t, f, conv, http.MethodPost, "/v1/permissions/peer-reach", body).Code)
	rows := auditRows(t, "permissions.peer-reach")
	require.Len(t, rows, 2, "a refusal is recorded too")
	assert.Equal(t, http.StatusForbidden, rows[0].Status)
	assert.Equal(t, conv, rows[0].ActorConv)
}

func TestAudit_ResourceLocksAndProcessRuns(t *testing.T) {
	f := scopedRunFlow(t)
	f.HaveGroup("team")
	const member = "audit-run-member-1111"
	f.HaveConvWithTitle(member, "member")
	f.HaveMember("team", member)
	human := func(path string, body any) *httptest.ResponseRecorder {
		return processRuntimeRequest(t, f, http.MethodPost, path, body)
	}
	agent := func(path string, body any) *httptest.ResponseRecorder {
		return testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, path, body), member))
	}

	require.Equal(t, http.StatusForbidden, agent("/v1/resource-locks", map[string]any{"kind": "process", "id": "gate", "locked": true}).Code)
	row := requireOneAuditRow(t, "resource.lock", http.StatusForbidden)
	assert.Equal(t, member, row.ActorConv)
	assert.Equal(t, "process gate", row.TargetLabel)
	require.Equal(t, http.StatusOK, setResourceLock(t, "process", "gate", false).Code)
	requireOneAuditRow(t, "resource.unlock", http.StatusOK)

	rec := human("/v1/process/runs", map[string]any{"id": "run_team", "templateId": "gate", "group": "team", "authorizeProgramProfiles": []string{}})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	const run = "/v1/process/runs/run_team"
	require.Equal(t, http.StatusForbidden, agent(run+"/pause", map[string]any{}).Code)
	row = requireOneAuditRow(t, "process.run.pause", http.StatusForbidden)
	assert.Equal(t, member, row.ActorConv)
	assert.Contains(t, row.Path, "run_team")

	require.Equal(t, http.StatusOK, human(run+"/pause", map[string]any{}).Code)
	require.Len(t, auditRows(t, "process.run.pause"), 2)
	const note = "NOT-FOR-THE-AUDIT-TRAIL"
	rec = human(run+"/decide", map[string]any{"nodeId": "choose", "verdict": "approve", "comment": note})
	row = requireOneAuditRow(t, "process.run.decide", rec.Code)
	assert.NotContains(t, row.Detail+row.TargetLabel+row.Path, note)
	rec = human(run+"/concerns", map[string]any{"reason": note})
	row = requireOneAuditRow(t, "process.run.concern", rec.Code)
	assert.NotContains(t, row.Detail+row.TargetLabel+row.Path, note)
	rec = human(run+"/cancel", map[string]any{"reason": note})
	row = requireOneAuditRow(t, "process.run.cancel", rec.Code)
	assert.NotContains(t, row.Detail+row.TargetLabel+row.Path, note)
}

func TestAudit_GrantsToALinkedMachine(t *testing.T) {
	fh := newFedHarness(t)
	fh.F.HaveGroup("team")
	body := map[string]any{"peer": "bob", "slug": agentd.PermSessionsWatch, "scope": "group=team"}
	require.Equal(t, http.StatusOK, fedHuman(t, fh.F, http.MethodPost, "/v1/federation/grants", body).Code)
	row := requireOneAuditRow(t, "federation.grant", http.StatusOK)
	assert.Contains(t, row.TargetLabel, fh.Peer.Id.ID()+" "+agentd.PermSessionsWatch)
	require.Equal(t, http.StatusOK, fedHuman(t, fh.F, http.MethodDelete, "/v1/federation/grants", body).Code)
	requireOneAuditRow(t, "federation.grant.revoke", http.StatusOK)
}

// A handler that writes its own row gets no second one, and a request that
// only asks what would happen gets none.
func TestAudit_OneRowForAnActionAndNoneForAPreview(t *testing.T) {
	fh := newFedHarness(t)
	fh.F.HaveGroup("team")
	const conv = "019fe740-43a4-7023-b8ae-1ee64459f3b2"
	fh.F.HaveConvWithTitle(conv, "asker")
	fh.F.HaveMember("team", conv)

	require.Equal(t, http.StatusOK, fedHuman(t, fh.F, http.MethodPost, "/v1/federation/return", map[string]any{}).Code)
	requireOneAuditRow(t, "federation.return", http.StatusOK)
	require.Equal(t, http.StatusForbidden, agentReq(t, fh.F, conv, http.MethodPost, "/v1/federation/return", map[string]any{}).Code)
	require.Len(t, auditRows(t, "federation.return"), 2, "the handler's own row, and the refusal")

	require.Equal(t, http.StatusOK, fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/rotate", map[string]any{}).Code)
	assert.Empty(t, auditRows(t, "federation.identity.rotate"), "a preview changes nothing")

	require.Equal(t, http.StatusNotFound, testharness.Serve(agentd.BuildDashboardHandlerForTest(),
		drawingBoardDashReq(t, http.MethodPost, "/api/access-requests/no-such-request/decision", map[string]any{"decision": "approve"})).Code)
	requireOneAuditRow(t, "access-request.decide", http.StatusNotFound)
}

func TestAudit_SandboxProfilesAndRoles(t *testing.T) {
	f := newFlow(t)
	const secret = "NOT-FOR-THE-AUDIT-TRAIL"
	rec := fedHuman(t, f, http.MethodPost, "/v1/sandbox-profiles", map[string]any{"name": "tight", "filesystem": []any{}, "environment": []map[string]any{{"name": "TOKEN", "value": secret}}})
	row := requireOneAuditRow(t, "sandbox-profile.create", rec.Code)
	assert.Equal(t, "sandbox-profile tight", row.TargetLabel)
	assert.NotContains(t, row.Detail+row.TargetLabel+row.Path, secret)

	rec = fedHuman(t, f, http.MethodPost, "/v1/sandbox-profiles?dry_run=1", map[string]any{"name": "other", "filesystem": []any{}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, auditRows(t, "sandbox-profile.create"), 1, "a preview saves nothing")

	rec = fedHuman(t, f, http.MethodPost, "/v1/roles", map[string]any{"name": "writer", "brief": secret})
	row = requireOneAuditRow(t, "role.create", rec.Code)
	assert.Equal(t, "role writer", row.TargetLabel)
	rec = fedHuman(t, f, http.MethodDelete, "/v1/roles/writer", nil)
	row = requireOneAuditRow(t, "role.delete", rec.Code)
	assert.Equal(t, "role writer", row.TargetLabel)
	assert.Empty(t, row.GroupName)
}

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
	assert.Empty(t, auditRows(t, "taskboard.comment"))
	rec := h.call(outsider, http.MethodPost, comments, map[string]any{"body": text})
	require.GreaterOrEqual(t, rec.Code, 400)
	row := requireOneAuditRow(t, "taskboard.comment", rec.Code)
	assert.Equal(t, outsider, row.ActorConv)
	assert.Contains(t, row.Path, task.ID)
	assert.NotContains(t, row.Detail+row.TargetLabel+row.Path, text)
}

func TestAudit_ConfigIsRecordedWhenSavedNotWhenPreviewed(t *testing.T) {
	newFlow(t)
	dash := agentd.BuildDashboardHandlerForTest()
	change := func(path string) int {
		return testharness.Serve(dash, drawingBoardDashReq(t, http.MethodPost, path, map[string]any{"config": map[string]any{"log_level": "debug"}})).Code
	}
	require.Equal(t, http.StatusOK, change("/api/config?dry_run=1"))
	assert.Empty(t, auditRows(t, "config.save"))
	requireOneAuditRow(t, "config.save", change("/api/config"))
}
