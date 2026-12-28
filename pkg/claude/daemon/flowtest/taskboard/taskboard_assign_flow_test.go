package taskboard_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

type tbAssignHarness struct {
	*taskboardHarness
	lead, worker, peer string
	crew               *db.AgentGroup
}

// newTaskboardAssignFlow: group crew with an owner (lead, not a member) and
// two members, who hold taskboard.own through membership alone.
func newTaskboardAssignFlow(t *testing.T) *tbAssignHarness {
	h := &tbAssignHarness{taskboardHarness: newTaskboardFlow(t),
		lead: "tb-lead-1111", worker: "tb-worker-2222", peer: "tb-peer-3333"}
	for _, c := range []string{h.lead, h.worker, h.peer} {
		h.agent(t, c)
	}
	h.crew = h.f.HaveGroup("crew")
	h.f.HaveMember("crew", h.worker)
	h.f.HaveMember("crew", h.peer)
	require.NoError(t, db.AddAgentGroupOwner(h.crew.ID, h.lead, "test"))
	return h
}

func (h *tbAssignHarness) add(title, stage string) tbTask {
	return h.task(h.call("", http.MethodPost, "/v1/groups/crew/taskboard/tasks",
		map[string]any{"title": title, "stage": stage, "body": "the brief for " + title}), http.StatusCreated)
}

func (h *tbAssignHarness) post(conv, id, verb string, body any) (int, string) {
	rec := h.call(conv, http.MethodPost, "/v1/taskboard/tasks/"+id+"/"+verb, body)
	return rec.Code, rec.Body.String()
}

func tbAgentID(t *testing.T, conv string) string {
	id, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	return id
}

func tbInboxSubjects(t *testing.T, conv string) []string {
	msgs, err := db.ListInboxForActor(conv, tbAgentID(t, conv), 50)
	require.NoError(t, err)
	out := []string{}
	for _, m := range msgs {
		out = append(out, m.Subject)
	}
	return out
}

// The owner assigns a member, who gets the brief from the owner, reports done
// and stays a member; a reassigned agent's late report is refused.
func TestTaskboardAssignBriefAndReport(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	idea := h.add("ship the lanes", "")

	// A member may not assign another agent.
	code, body := h.post(h.peer, idea.ID, "assign", map[string]any{"to": h.worker})
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, body, agentd.PermTaskboardAssign)

	// The owner assigns; the idea is promoted on assign.
	code, body = h.post(h.lead, idea.ID, "assign", map[string]any{"to": h.worker})
	require.Equal(t, http.StatusOK, code, body)
	var got tbAssignTask
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	assert.Equal(t, "next", got.Stage)
	require.NotNil(t, got.Assignee)
	assert.Equal(t, tbAgentID(t, h.worker), got.Assignee.AgentID)
	assert.Equal(t, "agent:"+tbAgentID(t, h.lead), got.AssignedBy)

	msgs, err := db.ListInboxForActor(h.worker, tbAgentID(t, h.worker), 10)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, h.lead, msgs[0].FromConv, "the brief is from the assigner")
	assert.True(t, strings.HasPrefix(msgs[0].Subject, "[taskboard] assigned to you by "), "the verb leads: %s", msgs[0].Subject)
	assert.Contains(t, msgs[0].Subject, ": crew · "+idea.ID)
	assert.Contains(t, msgs[0].Body, "the brief for ship the lanes")
	assert.Contains(t, msgs[0].Body, "tclaude agent taskboard report done --task "+idea.ID)

	row := flowtest.AuditRowByVerb(t, "taskboard.assign")
	assert.Equal(t, "crew", row.GroupName)
	assert.Equal(t, h.worker, row.TargetConv)
	assert.Contains(t, row.Detail, idea.ID)

	// The worker sees it as its own.
	rec := h.call(h.worker, http.MethodGet, "/v1/taskboard/mine", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), idea.ID)

	// Reassign to the peer: the worker is told, and its late report refused.
	code, body = h.post(h.lead, idea.ID, "assign", map[string]any{"to": h.peer})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, strings.Join(tbInboxSubjects(t, h.worker), "\n"), "reassigned by")
	code, body = h.post(h.worker, idea.ID, "report", map[string]any{"outcome": "done", "note": "late"})
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "not_assignee")
	assert.Contains(t, body, h.peer+" has it now")
	assert.Contains(t, body, "taskboard comment add "+idea.ID)
	assert.Equal(t, http.StatusConflict, flowtest.AuditRowByVerb(t, "taskboard.report").Status, "the refusal is audited")

	// The peer reports done; it stays a member, the task is closed, the lead told.
	code, body = h.post(h.peer, idea.ID, "report", map[string]any{"outcome": "done", "note": "merged #1"})
	require.Equal(t, http.StatusOK, code, body)
	var rep struct {
		Task     tbAssignTask `json:"task"`
		Repeated bool         `json:"repeated"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &rep))
	assert.Equal(t, "done", rep.Task.Status)
	assert.Equal(t, "succeeded", rep.Task.Outcome)
	assert.False(t, rep.Repeated)
	state, err := db.AgentState(h.peer)
	require.NoError(t, err)
	assert.NotEqual(t, db.AgentStateRetired, state, "done leaves the agent where it is")
	members, err := db.ListAgentGroupMembers(h.crew.ID)
	require.NoError(t, err)
	assert.Len(t, members, 2)
	assert.Contains(t, strings.Join(tbInboxSubjects(t, h.lead), "\n"), "reported done")

	// The same report again is acknowledged.
	code, body = h.post(h.peer, idea.ID, "report", map[string]any{"outcome": "done", "note": "merged #1"})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"repeated":true`)
}

type tbAssignTask struct {
	tbTask
	Assignee *struct {
		AgentID string `json:"agent_id"`
	} `json:"assignee"`
	AssignedBy string `json:"assigned_by"`
	Outcome    string `json:"outcome"`
	Failures   int    `json:"failures"`
}

// Members take and release queued tasks; a take of an idea promotes it, and
// a take of someone else's task is refused; three failed reports block a
// task; retiring an assignee unassigns.
func TestTaskboardTakeFailAndRetire(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	idea := h.add("an idea", "")
	code, body := h.post(h.worker, idea.ID, "assign", map[string]any{"to": ""})
	require.Equal(t, http.StatusOK, code, body)
	var took tbAssignTask
	require.NoError(t, json.Unmarshal([]byte(body), &took))
	assert.Equal(t, "next", took.Stage, "a taken idea is promoted")
	code, body = h.post(h.peer, idea.ID, "assign", map[string]any{"to": ""})
	assert.Equal(t, http.StatusConflict, code, "no stealing: %s", body)
	assert.Contains(t, body, `"assigned"`)

	next := h.add("queued", "next")
	for i := 1; i <= 3; i++ {
		code, body = h.post(h.worker, next.ID, "assign", map[string]any{"to": ""})
		require.Equal(t, http.StatusOK, code, "take %d: %s", i, body)
		code, body = h.post(h.worker, next.ID, "report", map[string]any{"outcome": "failed", "note": "try " + string(rune('0'+i))})
		require.Equal(t, http.StatusOK, code, body)
	}
	assert.Contains(t, body, `"blocked":true`)
	shown := h.task(h.call(h.worker, http.MethodGet, "/v1/taskboard/tasks/"+next.ID, nil), http.StatusOK)
	assert.Equal(t, "blocked", shown.Status)
	assert.Equal(t, "3 failed attempts", shown.BlockReason)

	// Take, then release.
	other := h.add("another", "next")
	code, _ = h.post(h.peer, other.ID, "assign", map[string]any{"to": ""})
	require.Equal(t, http.StatusOK, code)
	code, body = h.post(h.worker, other.ID, "assign", map[string]any{"to": ""})
	assert.Equal(t, http.StatusConflict, code, "someone else holds it: %s", body)
	code, body = h.post(h.worker, other.ID, "unassign", nil)
	assert.Equal(t, http.StatusForbidden, code, "a member does not take back a peer's task: %s", body)
	code, body = h.post(h.peer, other.ID, "unassign", nil)
	require.Equal(t, http.StatusOK, code, body)

	// Retiring the assignee unassigns its live task.
	code, _ = h.post(h.peer, other.ID, "assign", map[string]any{"to": ""})
	require.Equal(t, http.StatusOK, code)
	_, err := db.RetireAgent(h.peer, "human", "test")
	require.NoError(t, err)
	var after tbAssignTask
	rec := h.call("", http.MethodGet, "/v1/taskboard/tasks/"+other.ID, nil)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &after))
	assert.Nil(t, after.Assignee)
}

// A scoped taskboard.assign grant reaches only its group and target agents;
// the writer lock narrows members but not owners, writers or reports.
func TestTaskboardAssignScopeAndLock(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	const steward = "tb-steward-4444"
	h.agent(t, steward)
	task := h.add("scoped", "next")

	require.NoError(t, db.GrantAgentPermissionWithScope(steward, agentd.PermTaskboardRead, `{"group":["crew"]}`, "test"))
	require.NoError(t, db.GrantAgentPermissionWithScope(steward, agentd.PermTaskboardAssign,
		`{"group":["crew"],"target_agent":["`+tbAgentID(t, h.peer)+`"]}`, "test"))
	code, body := h.post(steward, task.ID, "assign", map[string]any{"to": h.worker})
	assert.Equal(t, http.StatusForbidden, code, "the scope names only the peer: %s", body)
	code, body = h.post(steward, task.ID, "assign", map[string]any{"to": h.peer})
	require.Equal(t, http.StatusOK, code, body)
	// Assignees must be members.
	code, body = h.post(h.lead, task.ID, "assign", map[string]any{"to": steward})
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Contains(t, body, "not an active member")

	// A member may not lock; the owner locks to the worker.
	rec := h.call(h.peer, http.MethodPost, "/v1/groups/crew/taskboard/writers", map[string]any{"agents": []string{h.peer}})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = h.call(h.lead, http.MethodPost, "/v1/groups/crew/taskboard/writers", map[string]any{"agents": []string{h.worker}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"locked":true`)

	// The locked-out peer cannot add or take, but still reports its own task.
	rec = h.call(h.peer, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "x"})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "taskboard_locked")
	free := h.add("free", "next")
	code, body = h.post(h.peer, free.ID, "assign", map[string]any{"to": ""})
	assert.Equal(t, http.StatusForbidden, code, body)
	code, body = h.post(h.peer, task.ID, "report", map[string]any{"outcome": "done"})
	require.Equal(t, http.StatusOK, code, "reports are never locked: %s", body)

	// The listed writer and the owner still change the board; the list says it is locked.
	rec = h.call(h.worker, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "by writer"})
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = h.call(h.lead, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "by owner"})
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = h.call(h.worker, http.MethodGet, "/v1/groups/crew/taskboard", nil)
	assert.Contains(t, rec.Body.String(), `"locked":true`)

	// Unlock: every member writes again.
	rec = h.call(h.lead, http.MethodPost, "/v1/groups/crew/taskboard/writers", map[string]any{"members": true})
	require.Equal(t, http.StatusOK, rec.Code)
	rec = h.call(h.peer, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "y"})
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// done on someone else's task needs assign; on your own, self.taskboard.
	mine := h.add("mine", "next")
	code, _ = h.post(h.worker, mine.ID, "assign", map[string]any{"to": ""})
	require.Equal(t, http.StatusOK, code)
	code, body = h.post(h.peer, mine.ID, "status", map[string]any{"status": "done"})
	assert.Equal(t, http.StatusForbidden, code, body)
	assert.Contains(t, body, agentd.PermTaskboardAssign)
	code, body = h.post(h.worker, mine.ID, "status", map[string]any{"status": "done"})
	assert.Equal(t, http.StatusOK, code, body)
}

// Review regressions: a reassign needs the right over the current holder too;
// another member cannot drop a held task; release never takes a task from
// someone else; /mine hides groups the agent has left.
func TestTaskboardHolderProtections(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	const steward = "tb-steward-5555"
	h.agent(t, steward)
	task := h.add("held", "next")
	code, _ := h.post(h.worker, task.ID, "assign", map[string]any{"to": ""})
	require.Equal(t, http.StatusOK, code)

	require.NoError(t, db.GrantAgentPermissionWithScope(steward, agentd.PermTaskboardRead, `{"group":["crew"]}`, "test"))
	require.NoError(t, db.GrantAgentPermissionWithScope(steward, agentd.PermTaskboardAssign,
		`{"group":["crew"],"target_agent":["`+tbAgentID(t, h.peer)+`"]}`, "test"))
	code, body := h.post(steward, task.ID, "assign", map[string]any{"to": h.peer})
	assert.Equal(t, http.StatusForbidden, code, "the worker is outside the steward's scope: %s", body)

	code, body = h.post(h.peer, task.ID, "status", map[string]any{"status": "dropped"})
	assert.Equal(t, http.StatusForbidden, code, "dropping someone's task needs assign: %s", body)

	code, body = h.post(h.lead, task.ID, "unassign", map[string]any{"self": true})
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "not_assignee")
	// A member releasing a task it does not hold is told so, not asked for
	// taskboard.assign.
	code, body = h.post(h.peer, task.ID, "unassign", map[string]any{"self": true})
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "not_assignee")
	code, body = h.post(h.lead, task.ID, "unassign", nil)
	require.Equal(t, http.StatusOK, code, "the owner takes it back: %s", body)

	code, _ = h.post(h.peer, task.ID, "assign", map[string]any{"to": ""})
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, db.RemoveAgentGroupMember(h.crew.ID, h.peer))
	rec := h.call(h.peer, http.MethodGet, "/v1/taskboard/mine", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), task.ID)
}

// Scenario (reported): a lead spawns a worker "codec" after an earlier
// "codec" was retired. The retired one's conversation still carries the
// title, which made the name ambiguous: assign said "not an active member"
// and send said "matches multiple conversations". The name means the live
// worker, for both. A live namesake in another group leaves send ambiguous
// (only an agent id tells two live agents apart), but assign picks the
// group's own member.
func TestTaskboardAssignAndSendByAReusedName(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	const oldCodec, newCodec, otherCodec = "codec-old-0001", "codec-new-0002", "codec-else-0003"
	codec := func(c string) {
		h.f.HaveConvWithTitle(c, "codec")
		_, _, err := db.EnsureAgentForConv(c, "spawn")
		require.NoError(t, err)
	}
	codec(oldCodec)
	codec(newCodec)
	h.f.HaveMember("crew", oldCodec)
	_, err := db.RetireAgent(oldCodec, "operator", "done")
	require.NoError(t, err)
	h.f.HaveMember("crew", newCodec)
	task := h.add("snapshot codec", "")

	send := func() (int, string) {
		rec := h.call(h.lead, http.MethodPost, "/v1/messages", map[string]any{"to": "codec", "subject": "hi", "body": "start"})
		return rec.Code, rec.Body.String()
	}
	code, body := send()
	require.Equal(t, http.StatusOK, code, "send by name reaches the live worker: %s", body)
	assert.Equal(t, []string{"hi"}, tbInboxSubjects(t, newCodec))

	code, body = h.post(h.lead, task.ID, "assign", map[string]any{"to": "codec"})
	require.Equal(t, http.StatusOK, code, "assign by name: %s", body)
	var got tbAssignTask
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	require.NotNil(t, got.Assignee)
	assert.Equal(t, tbAgentID(t, newCodec), got.Assignee.AgentID)

	// A second live "codec", in another group.
	codec(otherCodec)
	h.f.HaveGroup("elsewhere")
	h.f.HaveMember("elsewhere", otherCodec)
	code, body = send()
	assert.Equal(t, http.StatusConflict, code, "two live agents share the name: %s", body)
	again := h.add("codec follow-up", "")
	code, body = h.post(h.lead, again.ID, "assign", map[string]any{"to": "codec"})
	require.Equal(t, http.StatusOK, code, "assign takes crew's own codec: %s", body)
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	assert.Equal(t, tbAgentID(t, newCodec), got.Assignee.AgentID)
}

// Whoever assigns a task puts their own words into the one message that the board sends. They
// stand first in it, and stay as a comment.
func TestTaskboardAssignNote(t *testing.T) {
	const words = "This one first, it blocks the release."
	h := newTaskboardAssignFlow(t)
	inbox := func(conv string) []*db.AgentMessage {
		msgs, err := db.ListInboxForActor(conv, tbAgentID(t, conv), 50)
		require.NoError(t, err)
		return msgs
	}
	comments := func(id string) (out []string) {
		all, err := db.ListGroupTaskComments(id)
		require.NoError(t, err)
		for _, c := range all {
			assert.Equal(t, "agent:"+tbAgentID(t, h.lead), c.Actor)
			out = append(out, c.Body)
		}
		return out
	}
	noted := func(conv, id string) {
		t.Helper()
		msgs := inbox(conv)
		require.NotEmpty(t, msgs)
		m := msgs[0]
		before, after, ok := strings.Cut(m.Body, words)
		require.True(t, ok, m.Body)
		assert.Equal(t, h.lead+" writes:\n\n", before)
		assert.Contains(t, after, id)
		assert.Equal(t, []string{words}, comments(id))
	}

	one := h.add("one", "")
	code, body := h.post(h.lead, one.ID, "assign", map[string]any{"to": h.worker, "note": "  " + words + "\n"})
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, inbox(h.worker), 1, "one message, not two")
	noted(h.worker, one.ID)
	assert.Contains(t, inbox(h.worker)[0].Body, "the brief for one")

	// Held, it is a short note about the task that follows the words.
	two := h.add("two", "")
	code, body = h.post(h.lead, two.ID, "assign", map[string]any{"to": h.peer, "start": false, "note": words})
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, inbox(h.peer), 1)
	noted(h.peer, two.ID)

	// The same in the call that makes the task.
	require.NoError(t, db.GrantAgentPermission(h.lead, agentd.PermTaskboardWrite, "test"))
	three := h.task(h.call(h.lead, http.MethodPost, "/v1/groups/crew/taskboard/tasks",
		map[string]any{"title": "three", "to": h.worker, "note": words}), http.StatusCreated)
	require.Len(t, inbox(h.worker), 2)
	noted(h.worker, three.ID)

	// Assigned to its holder again, nothing about the task is new: the words come as a comment does.
	code, body = h.post(h.lead, one.ID, "assign", map[string]any{"to": h.worker, "note": "And tell the others."})
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, inbox(h.worker), 3)
	assert.Contains(t, inbox(h.worker)[0].Subject, "comment by")
	assert.Contains(t, inbox(h.worker)[0].Body, "And tell the others.")

	// Without an assignee it is for nobody, and too long it changes nothing.
	rec := h.call(h.lead, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "four", "note": words})
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	four := h.add("four", "")
	code, _ = h.post(h.lead, four.ID, "assign", map[string]any{"to": h.worker, "note": strings.Repeat("x", 17<<10)})
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Len(t, inbox(h.worker), 3)

	// Who may only assign, and not comment, assigns without words of their own.
	h.agent(t, "tb-assigner-4444")
	for _, slug := range []string{agentd.PermTaskboardRead, agentd.PermTaskboardAssign} {
		require.NoError(t, db.GrantAgentPermission("tb-assigner-4444", slug, "test"))
	}
	code, body = h.post("tb-assigner-4444", four.ID, "assign", map[string]any{"to": h.peer, "note": words})
	assert.Equal(t, http.StatusForbidden, code, body)
	assert.Empty(t, comments(four.ID))
	require.Len(t, inbox(h.peer), 1, "nothing was assigned")

	// A report on a task that nobody has says how to get it.
	code, body = h.post(h.worker, four.ID, "report", map[string]any{"outcome": "done", "note": "did it"})
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "nobody has it now")
	assert.Contains(t, body, "taskboard take "+four.ID)
}
