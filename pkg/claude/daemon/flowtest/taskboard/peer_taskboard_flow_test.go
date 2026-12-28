package taskboard_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

const peerBoardPRTitle, peerBoardReviewer = "the title of it", "rita-reviews"

// seedPeerBoardPR gives the address of a pull request whose title and reviewer were read.
func seedPeerBoardPR() string {
	const pr = "https://github.com/acme/shop/pull/7"
	agentd.SeedPRCachesForTest(pr, "open", peerBoardPRTitle, 3, 3, "approved")
	agentd.SeedPRReviewerForTest(pr, peerBoardReviewer)
	return pr
}

// A linked node (bob) reaches a group's task board on this node through its
// peer view, under the taskboard.read / taskboard.write grants this node
// gave it, scoped per group; nothing without them.
func TestPeerTaskboardReadAndWriteUnderGroupGrants(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Features = &config.FeaturesConfig{Taskboard: new(true)}
	require.NoError(t, config.Save(cfg))
	fh.F.HaveGroup("crew")
	fh.F.HaveGroup("other")
	h := &flowtest.PeerProcessHarness{FedHarness: fh}
	view := agentd.PeerViewHandler(fh.Peer.Id.ID())
	call := func(method, path string, body any) (int, string) {
		t.Helper()
		rec := testharness.Serve(view, testharness.JSONRequest(t, method, path, body))
		return rec.Code, rec.Body.String()
	}
	local := func(path string, body any) tbTask {
		t.Helper()
		rec := flowtest.FedHuman(t, fh.F, http.MethodPost, path, body)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var out tbTask
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	crewTask := local("/v1/groups/crew/taskboard/tasks", map[string]any{"title": "crew plan", "stage": "next", "ref": seedPeerBoardPR()})
	otherTask := local("/v1/groups/other/taskboard/tasks", map[string]any{"title": "other secret"})

	// No grant: nothing is reachable, and a task id answers as missing.
	code, body := call("GET", "/v1/groups/crew/taskboard", nil)
	assert.NotEqual(t, http.StatusOK, code, body)
	code, body = call("GET", "/v1/taskboard/tasks/"+crewTask.ID, nil)
	assert.Equal(t, http.StatusNotFound, code, body)
	assert.NotContains(t, body, "crew plan")

	// Read on crew: the list, one task, its history and the context, crew
	// only; no write.
	h.Grant(t, agentd.PermTaskboardRead, "group=crew")
	code, body = call("GET", "/v1/groups/crew/taskboard", nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "crew plan")
	code, body = call("GET", "/v1/taskboard/tasks/"+crewTask.ID, nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"decision":"approved"`)
	assert.NotContains(t, body, peerBoardPRTitle, "a pull request's title is for the operator")
	assert.NotContains(t, body, peerBoardReviewer)
	code, _ = call("GET", "/v1/taskboard/tasks/"+crewTask.ID+"/events", nil)
	require.Equal(t, http.StatusOK, code)
	code, body = call("GET", "/v1/taskboard/context", nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, peerBoardPRTitle)
	assert.NotContains(t, body, peerBoardReviewer)
	assert.Contains(t, body, "crew plan")
	assert.NotContains(t, body, "other secret", "the context lists only the boards the peer reads")
	code, body = call("GET", "/v1/taskboard/tasks/"+otherTask.ID, nil)
	assert.Equal(t, http.StatusNotFound, code, "a task outside the peer's groups is not found: %s", body)
	code, body = call("POST", "/v1/taskboard/tasks/"+crewTask.ID+"/status", map[string]any{"status": "done"})
	assert.Equal(t, http.StatusForbidden, code, "read does not write: %s", body)
	code, body = call("POST", "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "from bob"})
	assert.Equal(t, http.StatusForbidden, code, body)
	code, body = call("POST", "/v1/groups/crew/taskboard/ask", map[string]any{"to": "nobody", "prompt": "tasks please"})
	assert.Equal(t, http.StatusForbidden, code, "asking for tasks takes write: %s", body)

	// The node summary carries the counts of the boards the peer reads.
	code, body = call("GET", "/api/node-summary", nil)
	require.Equal(t, http.StatusOK, code, body)
	var summary struct {
		Taskboard *struct {
			Live int `json:"live"`
			Next int `json:"next"`
		} `json:"taskboard"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &summary))
	require.NotNil(t, summary.Taskboard, body)
	assert.Equal(t, 1, summary.Taskboard.Live, "crew's one task, not other's")

	// Write on crew: capture, change and close, recorded as the peer's.
	h.Grant(t, agentd.PermTaskboardWrite, "group=crew")
	code, body = call("POST", "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "from bob"})
	require.Equal(t, http.StatusCreated, code, body)
	var added tbTask
	require.NoError(t, json.Unmarshal([]byte(body), &added))
	assert.Equal(t, "idea", added.Stage)
	assert.Contains(t, added.CreatedBy, "peer: the operator of")
	code, body = call("POST", "/v1/taskboard/tasks/"+added.ID+"/stage", map[string]any{"stage": "next"})
	require.Equal(t, http.StatusOK, code, body)
	// Ask a member of crew here for tasks: inbox mail named as the peer's.
	const asked = "tb-peer-asked-1111"
	fh.F.HaveConvWithTitle(asked, asked)
	_, _, err = db.EnsureAgentForConv(asked, "test")
	require.NoError(t, err)
	fh.F.HaveMember("crew", asked)
	// The member asked must write the board, not only track its own work
	// there (taskboard.own): an owner does.
	crewGroup, err := db.GetAgentGroupByName("crew")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(crewGroup.ID, asked, "test"))
	code, body = call("POST", "/v1/groups/crew/taskboard/ask", map[string]any{"to": asked, "prompt": "tasks please"})
	require.Equal(t, http.StatusOK, code, body)
	askedID, err := db.AgentIDForConv(asked)
	require.NoError(t, err)
	inbox, err := db.ListInboxForActor(asked, askedID, 10)
	require.NoError(t, err)
	require.Len(t, inbox, 1)
	assert.Contains(t, inbox[0].Subject, "task request from the operator of")
	assert.False(t, inbox[0].OperatorAuthored, "a linked node's request is never this node's operator's")
	code, body = call("POST", "/v1/taskboard/tasks/"+crewTask.ID+"/status", map[string]any{"status": "done"})
	require.Equal(t, http.StatusOK, code, body)
	// An import works too; the title lookups run as the peer, which holds no
	// proxy grant here, so each id is its title.
	code, body = call("POST", "/v1/groups/crew/taskboard/tasks", map[string]any{"refs": []string{"LIN-5"}})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"created":1`)
	// Still nothing on other.
	code, _ = call("POST", "/v1/taskboard/tasks/"+otherTask.ID+"/status", map[string]any{"status": "dropped"})
	assert.Equal(t, http.StatusNotFound, code)

	// Write alone implies read.
	h.Grant(t, agentd.PermTaskboardWrite, "group=other")
	code, body = call("GET", "/v1/groups/other/taskboard", nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "other secret")
	code, _ = call("GET", "/v1/taskboard/tasks/"+otherTask.ID, nil)
	assert.Equal(t, http.StatusOK, code)

	// Assign: a member of the task's group, under taskboard.assign there.
	const member = "tb-peer-member-1111"
	fh.F.HaveConvWithTitle(member, "builder")
	_, _, err = db.EnsureAgentForConv(member, "test")
	require.NoError(t, err)
	fh.F.HaveMember("crew", member)
	code, body = call("POST", "/v1/taskboard/tasks/"+added.ID+"/assign", map[string]any{"to": member})
	assert.Equal(t, http.StatusForbidden, code, "write does not assign: %s", body)
	h.Grant(t, agentd.PermTaskboardAssign, "group=crew")
	code, body = call("POST", "/v1/taskboard/tasks/"+added.ID+"/assign", map[string]any{"to": member})
	require.Equal(t, http.StatusOK, code, body)
	code, body = call("POST", "/v1/taskboard/tasks/"+added.ID+"/unassign", map[string]any{})
	require.Equal(t, http.StatusOK, code, body)

	// The writer lock: read by a reader, set under taskboard.manage.
	code, body = call("GET", "/v1/groups/crew/taskboard/writers", nil)
	require.Equal(t, http.StatusOK, code, body)
	code, body = call("POST", "/v1/groups/crew/taskboard/writers", map[string]any{"agents": []string{member}})
	assert.Equal(t, http.StatusForbidden, code, body)
	h.Grant(t, agentd.PermTaskboardManage, "group=crew")
	code, body = call("POST", "/v1/groups/crew/taskboard/writers", map[string]any{"agents": []string{member}})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"locked":true`)

	// The peer's writes are audited on this node as the peer's.
	rows, err := db.ListAuditLog(db.AuditLogFilter{Verb: "federation.peer_view"})
	require.NoError(t, err)
	var labels []string
	for _, row := range rows {
		labels = append(labels, row.Detail)
	}
	assert.Contains(t, labels, "POST POST /v1/taskboard/tasks/{id}/status task="+crewTask.ID)
}

// Unrestricted trust reaches every group's board as this node's operator does.
func TestPeerTaskboardUnrestricted(t *testing.T) {
	h := flowtest.NewPeerProcessHarness(t)
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Features = &config.FeaturesConfig{Taskboard: new(true)}
	require.NoError(t, config.Save(cfg))
	rec := flowtest.FedHuman(t, h.F, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "crew plan", "ref": seedPeerBoardPR()})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var task tbTask
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &task))

	code, _ := h.Call("GET", "/v1/taskboard/tasks/"+task.ID, nil)
	assert.Equal(t, http.StatusNotFound, code)
	h.TrustUnrestricted(t)
	code, body := h.Call("GET", "/v1/taskboard/tasks/"+task.ID, nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, peerBoardPRTitle, "it acts as this node's operator")
	assert.Contains(t, body, peerBoardReviewer)
	// The operator's own summary counts the boards for nobody in particular.
	local := flowtest.FedHuman(t, h.F, http.MethodGet, "/v1/federation/node-summary", nil)
	assert.Equal(t, http.StatusOK, local.Code, local.Body.String())
	code, body = h.Call("POST", "/v1/taskboard/tasks/"+task.ID+"/status", map[string]any{"status": "done"})
	require.Equal(t, http.StatusOK, code, body)
	code, body = h.Call("POST", "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "from bob"})
	require.Equal(t, http.StatusCreated, code, body)
	var added tbTask
	require.NoError(t, json.Unmarshal([]byte(body), &added))
	assert.Contains(t, added.CreatedBy, "peer: the operator of", "unrestricted trust still names the peer in history")
	code, body = h.Call("GET", "/v1/taskboard/tasks/"+task.ID+"/events", nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "peer: the operator of")
}
