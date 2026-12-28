package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// These tests exercise the audit-capture middleware (audit.go, JOH-268):
// every daemon-proxied command run through the /v1 (CLI) mux must leave a
// symbolic audit_log row naming WHO ran WHAT against WHICH target — and
// denials/errors are recorded too, not only successes.

// auditRowByVerb returns the newest audit row with the given verb, or
// fails the test if none exists.
func auditRowByVerb(t *testing.T, verb string) db.AuditLogEntry {
	t.Helper()
	rows, err := db.ListAuditLog(db.AuditLogFilter{Verb: verb})
	require.NoError(t, err)
	require.NotEmpty(t, rows, "expected an audit row with verb %q", verb)
	return rows[0]
}

// Scenario: a human spawns a worker. The audit trail must record
// "operator | spawn | crew/worker", success.
func TestAudit_SpawnRecordsHumanActor(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	spawn := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, spawn.Code, "spawn should succeed; body=%s", spawn.Raw)

	row := auditRowByVerb(t, "spawn")
	assert.Equal(t, db.AuditActorHuman, row.ActorKind)
	assert.Equal(t, "operator", row.ActorLabel)
	assert.Equal(t, "crew", row.GroupName)
	assert.Equal(t, "worker", row.TargetLabel)
	assert.Equal(t, http.StatusOK, row.Status)
	assert.Equal(t, db.AuditSourceCLI, row.Source)
	assert.Equal(t, http.MethodPost, row.Method)
}

func TestAudit_SpawnSnapshotIncludesResolutionAndFailureResponse(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name":            "worker",
		"role":            "reviewer",
		"initial_message": "private spawn briefing",
	})
	require.Equal(t, http.StatusOK, spawn.Code, "spawn should succeed; body=%s", spawn.Raw)

	type snapshot struct {
		Kind     string         `json:"kind"`
		Input    map[string]any `json:"input"`
		Resolved map[string]any `json:"resolved"`
		Response map[string]any `json:"response"`
	}
	var success snapshot
	row := auditRowByVerb(t, "spawn")
	require.NoError(t, json.Unmarshal([]byte(row.Detail), &success))
	assert.Equal(t, "tclaude.spawn.audit.v1", success.Kind)
	assert.Equal(t, "worker", success.Input["name"])
	assert.Equal(t, map[string]any{"redacted": true, "byte_count": float64(len("private spawn briefing"))}, success.Input["initial_message"])
	assert.NotContains(t, row.Detail, "private spawn briefing")
	assert.Equal(t, "worker", success.Resolved["params"].(map[string]any)["name"])
	assert.Equal(t, "crew", success.Response["group"])

	failed := f.AsHuman().SpawnWith("crew", map[string]any{
		"name":            "failed-worker",
		"profile":         "does-not-exist",
		"initial_message": "private failed briefing",
	})
	require.Equal(t, http.StatusBadRequest, failed.Code, "spawn should fail; body=%s", failed.Raw)

	var failure snapshot
	row = auditRowByVerb(t, "spawn")
	require.NoError(t, json.Unmarshal([]byte(row.Detail), &failure))
	assert.Equal(t, http.StatusBadRequest, row.Status)
	assert.Equal(t, "does-not-exist", failure.Input["profile"])
	assert.Equal(t, "invalid_profile", failure.Response["code"])
	assert.NotContains(t, row.Detail, "private failed briefing")
}

// A spawn row says which environment variables were set and never what to, on a
// spawn that landed and on one the daemon refused.
func TestAudit_SpawnSnapshotKeepsEnvironmentNamesOnly(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	const secret = "s3cret-environment-value"
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name":        "worker",
		"environment": []map[string]string{{"name": "API_TOKEN", "value": secret}},
	})
	require.Equal(t, http.StatusOK, spawn.Code, "spawn should succeed; body=%s", spawn.Raw)
	row := auditRowByVerb(t, "spawn")
	assert.NotContains(t, row.Detail, secret)
	assert.Contains(t, row.Detail, `{"name":"API_TOKEN","value":"[redacted]"}`)

	refused := f.AsHuman().SpawnWith("crew", map[string]any{
		"name":        "worker",
		"environment": []map[string]string{{"name": "API_TOKEN", "value": secret}, {"name": "API_TOKEN", "value": secret + "-conflict"}},
	})
	require.Equal(t, http.StatusBadRequest, refused.Code, "spawn should be refused; body=%s", refused.Raw)
	row = auditRowByVerb(t, "spawn")
	assert.Equal(t, http.StatusBadRequest, row.Status)
	assert.NotContains(t, row.Detail, secret)

	misplaced := f.AsHuman().SpawnWith("crew", map[string]any{
		"name":        "worker",
		"environment": []map[string]string{{"name": "API_TOKEN=" + secret, "value": "x"}},
	})
	require.Equal(t, http.StatusBadRequest, misplaced.Code, "spawn should be refused; body=%s", misplaced.Raw)
	assert.Contains(t, string(misplaced.Raw), "environment[0].name is invalid")
	assert.NotContains(t, auditRowByVerb(t, "spawn").Detail, secret, "a value typed as a name")
}

func TestAudit_ForceStopCorrelatesSystemExitObservation(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)

	stopped := testharness.Serve(f.Mux, agentd.AsHumanPeer(
		testharness.JSONRequest(t, http.MethodPost,
			"/v1/agent/"+worker.ConvID+"/stop?force=1", nil)))
	require.Equal(t, http.StatusOK, stopped.Code, "force stop; body=%s", stopped.Body.String())
	command := auditRowByVerb(t, "stop")
	require.NotEmpty(t, command.EventID)
	assert.Equal(t, db.AuditActorHuman, command.ActorKind)

	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE sessions SET created_at = ? WHERE conv_id = ?`,
		time.Now().Add(-2*time.Minute).UTC().UnixNano(), worker.ConvID)
	require.NoError(t, err)
	require.Equal(t, 1, agentd.RunReaperTickForTest(time.Now()))

	exit := auditRowByVerb(t, db.AuditVerbAgentExit)
	assert.Equal(t, db.AuditActorSystem, exit.ActorKind)
	assert.Equal(t, db.AgentExitObserverReconcile, exit.Observer)
	assert.Equal(t, db.AgentExitActionForceStop, exit.LifecycleAction)
	assert.Equal(t, command.EventID, exit.RelatedEventID)
}

func TestAudit_FailedStopRecordsFailureAndBoundedDiagnostic(t *testing.T) {
	f := newFlow(t)
	const (
		conv = "failed-stop-1111-2222-3333-444444444444"
		tmux = "failed-stop-tmux"
	)
	f.HaveConvWithTitle(conv, "failed-stop-worker")
	f.HaveAliveSession(conv, "spwn-failed-stop", tmux, f.TestCwd("failed-stop"))
	f.World.Tmux.FailNextCommand("send-keys")

	stopped := testharness.Serve(f.Mux, agentd.AsHumanPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/agent/"+conv+"/stop", nil)))
	require.Equal(t, http.StatusInternalServerError, stopped.Code, "body=%s", stopped.Body.String())

	// The failure body carries the standard {"error": ...} envelope on top of
	// the lifecycle result fields: DaemonError.Msg is decoded from "error",
	// so without it the CLI could only print "agentd returned 500".
	var body struct {
		Action string `json:"action"`
		Detail string `json:"detail"`
		Error  string `json:"error"`
		Code   string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(stopped.Body.Bytes(), &body))
	assert.Equal(t, "error", body.Action)
	assert.Equal(t, "stop failed: managed claude signal exit dispatch failed", body.Error)
	assert.Equal(t, "stop_failed", body.Code)

	row := auditRowByVerb(t, "stop")
	assert.Equal(t, http.StatusInternalServerError, row.Status)
	assert.Equal(t, "managed claude signal exit dispatch failed", row.Detail)
	assert.LessOrEqual(t, len(row.Detail), 240)
}

// Scenario: the dashboard's per-agent Off action fails the same way. The
// cookie-auth twin must mirror the v1 route's semantics — non-2xx with the
// standard error envelope, and a command-audit row recording the failure
// status plus the bounded diagnostic — so a failed stop is neither shown as
// success to the operator nor recorded as one in the Logs tab.
func TestAudit_DashboardFailedStopRecordsFailureAndEnvelope(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	const (
		conv = "failed-dstop-1111-2222-3333-444444444444"
		tmux = "failed-dstop-tmux"
	)
	f.HaveConvWithTitle(conv, "failed-dstop-worker")
	f.HaveAliveSession(conv, "spwn-failed-dstop", tmux, f.TestCwd("failed-dstop"))
	f.World.Tmux.FailNextCommand("send-keys")

	dash := agentd.BuildDashboardHandlerForTest()
	stopped := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodPost,
		"/api/agents/"+conv+"/stop", map[string]any{"force": false}))
	require.Equal(t, http.StatusInternalServerError, stopped.Code, "body=%s", stopped.Body.String())

	var body struct {
		Action string `json:"action"`
		Detail string `json:"detail"`
		Error  string `json:"error"`
		Code   string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(stopped.Body.Bytes(), &body))
	assert.Equal(t, "error", body.Action)
	assert.Equal(t, "managed claude signal exit dispatch failed", body.Detail)
	assert.Equal(t, "stop failed: managed claude signal exit dispatch failed", body.Error)
	assert.Equal(t, "stop_failed", body.Code)

	row := auditRowByVerb(t, "stop")
	assert.Equal(t, http.StatusInternalServerError, row.Status)
	assert.Equal(t, "managed claude signal exit dispatch failed", row.Detail)
	assert.Equal(t, db.AuditSourceDashboard, row.Source)
}

// Scenario: an agent sends an intra-group message. The trail records
// "<sender> | message | <recipient> | <preview>", with the agent as the
// actor.
func TestAudit_MessageRecordsAgentActorAndPreview(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	// Spawn two real agents so they carry resolvable conv titles (a real
	// agent always does); the audit middleware snapshots those titles.
	po := f.AsHuman().Spawn("crew", "po")
	require.Equal(t, http.StatusOK, po.Code, "spawn po; body=%s", po.Raw)
	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)
	// Wait until both titles resolve at the contact surface.
	f.AssertGroupMember("crew", po.ConvID, "po", 10*time.Second)
	f.AssertGroupMember("crew", worker.ConvID, "worker", 10*time.Second)

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/messages", map[string]any{
			"to":   worker.ConvID,
			"body": "rebasing now, hold the merge",
		}), po.ConvID))
	require.Equal(t, http.StatusOK, rec.Code, "intra-group message should succeed; body=%s", rec.Body.String())

	row := auditRowByVerb(t, "message")
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, po.ConvID, row.ActorConv)
	assert.Equal(t, "po", row.ActorLabel, "actor label is the sender's display title")
	assert.Equal(t, worker.ConvID, row.TargetConv)
	assert.Equal(t, "worker", row.TargetLabel, "target label is the recipient's display title")
	assert.Contains(t, row.Detail, "rebasing now", "message preview is captured in detail")
	assert.Equal(t, http.StatusOK, row.Status)
}

// Scenario: a worker replies to a message from the PO via `tclaude agent
// reply` (POST /v1/messages/{id}/reply). The reply must leave its own
// audit row — verb "reply", actor the worker, target the original sender
// (the PO) — even though the reply path is three segments and the body
// carries no `to`. Regression: the single-segment "messages" audit route
// never matched the reply path, so replies were silently unaudited.
func TestAudit_ReplyRecordsAgentActorAndTarget(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	po := f.AsHuman().Spawn("crew", "po")
	require.Equal(t, http.StatusOK, po.Code, "spawn po; body=%s", po.Raw)
	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)
	f.AssertGroupMember("crew", po.ConvID, "po", 10*time.Second)
	f.AssertGroupMember("crew", worker.ConvID, "worker", 10*time.Second)

	// PO messages the worker; capture the message id to reply to.
	sent := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/messages", map[string]any{
			"to":      worker.ConvID,
			"subject": "status?",
			"body":    "where are we on the rebase",
		}), po.ConvID))
	require.Equal(t, http.StatusOK, sent.Code, "message should succeed; body=%s", sent.Body.String())
	var sentBody struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(sent.Body.Bytes(), &sentBody))
	require.NotZero(t, sentBody.ID, "message id should be returned")

	// Worker replies — the reply target is derived server-side from the
	// original (the PO), not carried in the body.
	reply := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost,
			fmt.Sprintf("/v1/messages/%d/reply", sentBody.ID),
			map[string]any{"body": "rebase done, merging now"}), worker.ConvID))
	require.Equal(t, http.StatusOK, reply.Code, "reply should succeed; body=%s", reply.Body.String())

	row := auditRowByVerb(t, "reply")
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, worker.ConvID, row.ActorConv)
	assert.Equal(t, "worker", row.ActorLabel, "actor label is the replier's display title")
	assert.Equal(t, po.ConvID, row.TargetConv, "reply target is the original sender")
	assert.Equal(t, "po", row.TargetLabel)
	assert.Equal(t, "crew", row.GroupName, "reply stays on the original's routing group")
	assert.Contains(t, row.Detail, "rebase done", "reply body is captured in detail")
	assert.Equal(t, http.StatusOK, row.Status)
	assert.Equal(t, db.AuditSourceCLI, row.Source)
}

// Scenario: an agent renames ITSELF (`tclaude agent rename "<title>"` →
// POST /v1/whoami/rename). Self-lifecycle used to be invisible to the trail
// (only the --target peer path /v1/agent/{conv}/… was audited). With the
// self.rename slug granted, the action succeeds and the new title must land
// in the audit detail, same as the manager-path rename.
func TestAudit_SelfRenameCapturesTitle(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)
	f.AssertGroupMember("crew", worker.ConvID, "worker", 10*time.Second)
	require.NoError(t, db.SetAgentPermissionOverride(
		worker.ConvID, agentd.PermSelfRename, db.PermEffectGrant, "operator"))

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/whoami/rename",
			map[string]any{"title": "audit-fixer"}), worker.ConvID))
	require.Equal(t, http.StatusOK, rec.Code, "self-rename should succeed; body=%s", rec.Body.String())
	indexRow, err := db.GetConvIndex(worker.ConvID)
	require.NoError(t, err)
	require.NotNil(t, indexRow)
	assert.Equal(t, "audit-fixer", indexRow.CustomTitle,
		"accepted in-pane rename is cache-visible before transcript debounce")

	row := auditRowByVerb(t, "rename")
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, worker.ConvID, row.ActorConv)
	assert.Equal(t, db.AuditSourceCLI, row.Source)
	assert.Contains(t, row.Detail, "audit-fixer", "the new title is captured in detail")
}

// Scenario: self-reincarnation is intrinsic lifecycle authority, so an active
// agent needs no self.reincarnate slug. The successful self-path still leaves
// the same audit trail as other lifecycle operations.
func TestAudit_SelfReincarnateWithoutSlugIsRecorded(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)
	f.AssertGroupMember("crew", worker.ConvID, "worker", 10*time.Second)

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/whoami/reincarnate",
			map[string]any{"follow_up": "carry on"}), worker.ConvID))
	require.Equal(t, http.StatusOK, rec.Code, "self-reincarnate should be intrinsic; body=%s", rec.Body.String())

	row := auditRowByVerb(t, "reincarnate")
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, worker.ConvID, row.ActorConv)
	assert.Equal(t, http.StatusOK, row.Status)
	assert.Equal(t, db.AuditSourceCLI, row.Source)
}

// Scenario: the operator grants, denies and revokes a permission. Each row must
// say whose permission changed, and a change to the defaults must name no agent.
func TestAudit_PermissionChangesNameTheirTarget(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)
	f.AssertGroupMember("crew", worker.ConvID, "worker", 10*time.Second)

	change := func(path, target string) {
		t.Helper()
		rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, path,
			map[string]any{"target": target, "slug": agentd.PermUsageRead})))
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	}
	for verb, path := range map[string]string{
		"permissions.grant":  "/v1/permissions/grant",
		"permissions.deny":   "/v1/permissions/deny",
		"permissions.revoke": "/v1/permissions/revoke",
	} {
		change(path, worker.ConvID)
		row := auditRowByVerb(t, verb)
		assert.Equal(t, worker.ConvID, row.TargetConv, verb)
		assert.Equal(t, "worker", row.TargetLabel, verb)
		assert.Equal(t, agentd.PermUsageRead, row.Detail, verb)
	}

	change("/v1/permissions/revoke", "default")
	row := auditRowByVerb(t, "permissions.revoke")
	assert.Empty(t, row.TargetConv)
	assert.Equal(t, "default", row.TargetLabel)
}

// Scenario: an agent deletes a message from its inbox (DELETE
// /v1/messages/{id}). We audit sends, so we audit deletions too — verb
// "message.delete", actor the deleter.
func TestAudit_MessageDeleteRecorded(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	po := f.AsHuman().Spawn("crew", "po")
	require.Equal(t, http.StatusOK, po.Code, "spawn po; body=%s", po.Raw)
	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)
	f.AssertGroupMember("crew", po.ConvID, "po", 10*time.Second)
	f.AssertGroupMember("crew", worker.ConvID, "worker", 10*time.Second)

	sent := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/messages", map[string]any{
			"to":   worker.ConvID,
			"body": "please delete me",
		}), po.ConvID))
	require.Equal(t, http.StatusOK, sent.Code, "message should send; body=%s", sent.Body.String())
	var sentBody struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(sent.Body.Bytes(), &sentBody))
	require.NotZero(t, sentBody.ID)

	// The recipient deletes the message it received.
	del := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodDelete,
			fmt.Sprintf("/v1/messages/%d", sentBody.ID), nil), worker.ConvID))
	require.Equal(t, http.StatusOK, del.Code, "delete should succeed; body=%s", del.Body.String())

	row := auditRowByVerb(t, "message.delete")
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, worker.ConvID, row.ActorConv)
	assert.Contains(t, row.Detail, fmt.Sprintf("#%d", sentBody.ID), "the deleted message id is captured")
}

// Scenario: an agent prunes its inbox (POST /v1/inbox/prune). The bulk
// delete leaves a "inbox.prune" row summarising the cutoff.
func TestAudit_InboxPruneRecorded(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	worker := f.AsHuman().Spawn("crew", "worker")
	require.Equal(t, http.StatusOK, worker.Code, "spawn worker; body=%s", worker.Raw)
	f.AssertGroupMember("crew", worker.ConvID, "worker", 10*time.Second)

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/inbox/prune",
			map[string]any{"older_than_seconds": 3600}), worker.ConvID))
	require.Equal(t, http.StatusOK, rec.Code, "prune should succeed; body=%s", rec.Body.String())

	row := auditRowByVerb(t, "inbox.prune")
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, worker.ConvID, row.ActorConv)
	assert.Equal(t, http.StatusOK, row.Status)
}

// Scenario: an agent tries to retire another agent it neither owns nor
// has the slug for. The command is denied (403) — and that DENIAL must
// still leave an audit row, so the trail answers "who tried what".
func TestAudit_DeniedAttemptIsRecorded(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	const target = "019ec010-3333-3333-3333-333333333333"
	const attacker = "019ec010-4444-4444-4444-444444444444"
	f.HaveAliveSession(target, "victim", "tmux-victim", "/work")
	f.HaveMember("crew", target)
	// attacker is a solo agent: not a member of crew, no agent.retire slug,
	// owns no group containing the target → the retire must be refused.

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/agent/"+target+"/retire", nil), attacker))
	require.GreaterOrEqual(t, rec.Code, 400, "retire by an unauthorised agent should be refused; got %d", rec.Code)

	row := auditRowByVerb(t, "retire")
	assert.Equal(t, db.AuditActorAgent, row.ActorKind)
	assert.Equal(t, attacker, row.ActorConv)
	assert.GreaterOrEqual(t, row.Status, 400, "the denial status is recorded")

	// The failure surfaces under the "failure" outcome filter and is
	// excluded from "success".
	fails, err := db.ListAuditLog(db.AuditLogFilter{Outcome: "failure"})
	require.NoError(t, err)
	require.NotEmpty(t, fails)
	oks, err := db.ListAuditLog(db.AuditLogFilter{Outcome: "success", Verb: "retire"})
	require.NoError(t, err)
	assert.Empty(t, oks, "a denied retire must not appear as a success")
}

// Scenario: a group rename. The new name lives under the `new_name` body
// key (not `name`/`title`), so the trail must still capture it in detail.
func TestAudit_GroupRenameCapturesNewName(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/groups/crew/rename",
			map[string]any{"new_name": "newcrew"})))
	require.Equal(t, http.StatusOK, rec.Code, "rename should succeed; body=%s", rec.Body.String())

	row := auditRowByVerb(t, "group.rename")
	assert.Equal(t, "crew", row.GroupName)
	assert.Contains(t, row.Detail, "newcrew", "the new group name is captured in detail")
}

// Read-only / non-command requests (a GET, the snapshot poll) must NOT
// be audited — the trail is commands only.
func TestAudit_ReadsAreNotRecorded(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")

	// A GET of the group's members is a read — no row.
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(
		testharness.JSONRequest(t, http.MethodGet, "/v1/groups/crew/members", nil)))
	require.Equal(t, http.StatusOK, rec.Code)

	n, err := db.CountAuditLog(db.AuditLogFilter{})
	require.NoError(t, err)
	assert.Equal(t, 0, n, "a read-only GET must not create an audit row")
}
