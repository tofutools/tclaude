package chat_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type chatDoneState struct {
	Thread   string `json:"thread"`
	Done     bool   `json:"done"`
	Version  int64  `json:"version"`
	Proposed *struct {
		By, To struct{ ID, Name string }
		Post   string `json:"post"`
	} `json:"proposed"`
	Posted *struct {
		ID      string `json:"id"`
		Address string `json:"address"`
	} `json:"posted"`
}

func chatDoneOf(t *testing.T, rec *httptest.ResponseRecorder) (out chatDoneState) {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// set changes a thread from Bob's machine.
func (h *peerChatFlow) set(as http.Handler, body map[string]any) *httptest.ResponseRecorder {
	return testharness.Serve(as, testharness.JSONRequest(h.t, http.MethodPost, "/v1/groups/"+h.id+"/chat/threads", body))
}

// Whoever comes by a link marks done what they began or are asked in, and proposes the rest. That
// holds for the operator there as for its agents.
func TestChatDoneThere_WhoMay(t *testing.T) {
	h := newPeerChatFlow(t)
	machine := h.fh.Peer.Id.ID()
	ours := h.post(h.plans, "", "of the operator here")
	for who, as := range map[string]http.Handler{"operator": h.operator, "agent": h.agent} {
		chat.ResetChatPeerLimitsForTest()
		for _, body := range []map[string]any{{"done": true}, {"done": true, "body": "done"}, {"done": false, "body": "no"}} {
			body["thread"] = ours.ID
			rec := h.set(as, body)
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s %v: %s", who, body, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "by a link", who)
		}
		rec := h.send(as, map[string]any{"channel": "plans", "body": "of theirs"})
		require.Equal(t, http.StatusOK, rec.Code)
		var own struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &own))
		assert.True(t, chatDoneOf(t, h.set(as, map[string]any{"thread": own.ID, "done": true})).Done, who)
		assert.False(t, chatDoneOf(t, h.set(as, map[string]any{"thread": own.ID, "done": false})).Done, who)

		state := chatDoneOf(t, h.set(as, map[string]any{"thread": ours.ID, "propose": true, "key": "k-" + who}))
		require.NotNil(t, state.Proposed, who)
		assert.Equal(t, db.ChatOperator, state.Proposed.To.ID, "whoever began it confirms")
		assert.True(t, strings.HasPrefix(state.Proposed.By.ID, "peer:"+machine), state.Proposed.By.ID)
		assert.False(t, state.Done)
		rec = h.set(as, map[string]any{"thread": ours.ID, "done": true, "confirm": true})
		assert.Equal(t, http.StatusForbidden, rec.Code, "nobody confirms their own: %s", rec.Body.String())
	}
	chat.ResetChatPeerLimitsForTest()
	asked, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: ours.ID, Author: db.ChatOperator, AuthorName: db.ChatOperator, Body: "ann?",
		WaitsFor: db.ChatElsewhere{Machine: machine, Agent: "agt_ann"}.String()})
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, h.set(h.operator, map[string]any{"thread": asked.ID, "done": true}).Code, "another one is asked")
	assert.True(t, chatDoneOf(t, h.set(h.agent, map[string]any{"thread": asked.ID, "done": true})).Done, "who is asked settles it")

	for _, body := range []map[string]any{{}, {"done": true, "propose": true}, {"done": true, "name": "x"}, {"propose": true, "seen": 3}} {
		body["thread"] = ours.ID
		assert.Equal(t, http.StatusBadRequest, h.set(h.agent, body).Code, "%v", body)
	}
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, h.set(h.agent, map[string]any{"thread": h.post(hush, "", "x").ID, "propose": true}).Code)
}

func (h *chatNoticeFlow) hereDone(conv string, body map[string]any) *httptest.ResponseRecorder {
	req := testharness.JSONRequest(h.t, http.MethodPatch, "/v1/chat/threads", body)
	if conv == "" {
		return testharness.Serve(h.fh.F.Mux, agentd.AsHumanPeer(req))
	}
	return testharness.Serve(h.fh.F.Mux, agentd.AsAgentPeer(req, conv))
}

func (h *chatNoticeFlow) state(root string) db.ChatThread {
	h.t.Helper()
	threads, err := db.ChatThreadsOf([]*db.ChatPost{{ID: root}})
	require.NoError(h.t, err)
	return threads[root]
}

// Scenario: Ann, on Bob's machine, began a thread. Carl proposes it as done, her machine is told
// that she confirms, and she does, unless something changed that she did not see.
func TestChatDoneThere_SomebodyThereConfirms(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "paint it"})
	state := chatDoneOf(t, h.hereDone(h.carl, map[string]any{"thread": root, "propose": true, "body": "painted", "key": "k"}))
	require.NotNil(t, state.Proposed)
	assert.Equal(t, "ann@bob", state.Proposed.To.Name)
	got := h.got(1)[0]
	assert.Equal(t, [2]string{"agt_ann", "asked"}, [2]string{got.To, got.Why})
	assert.True(t, got.Confirm)

	rec := h.set(h.agent, map[string]any{"thread": root, "done": true, "confirm": true, "seen": 1})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "changed_meanwhile")
	var page struct {
		First struct {
			State   chatDoneState `json:"state"`
			Version int64         `json:"version"`
		} `json:"first"`
		Replies []struct {
			Version int64 `json:"version"`
		} `json:"replies"`
		Can []string `json:"can"`
	}
	require.NoError(t, json.Unmarshal(h.get(h.agent, "/v1/groups/"+h.id+"/chat/thread?post="+root).Body.Bytes(), &page))
	assert.Contains(t, page.Can, "done")
	seen := max(page.First.State.Version, page.First.Version, page.Replies[0].Version)
	assert.True(t, chatDoneOf(t, h.set(h.agent, map[string]any{"thread": root, "done": true, "confirm": true, "seen": seen})).Done)
	settled := h.got(2)[1]
	assert.True(t, settled.Settled && settled.Confirm, "%+v", settled)
}

// Scenario: the link goes after the proposal, or Ann's machine does not take it. The thread doesn't
// wait for her: it falls to the next one, and in the end to the operator.
func TestChatDoneThere_ANextOneConfirms(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	h.member("dave")
	root := h.there(map[string]any{"channel": "plans", "body": "paint it"})
	h.here("chat-peer-dave", map[string]any{"thread": root, "body": "which colour?"})
	proposed := chatDoneOf(t, h.hereDone(h.carl, map[string]any{"thread": root, "propose": true, "key": "k"})).Posted.ID
	h.got(2)
	h.refuse(proposed)
	dave, err := db.AgentIDForConv("chat-peer-dave")
	require.NoError(t, err)
	flowtest.FedEventually(t, "Dave is to confirm", func() bool {
		agentd.FlushFederationOutboxForTest()
		return h.state(root).ProposedTo == dave
	})
	msgs, err := db.ListAgentMessagesForConv("chat-peer-dave", 100)
	require.NoError(t, err)
	told := 0
	for _, m := range msgs {
		if strings.Contains(m.Subject, "You confirm that a thread is done") {
			told++
			assert.Contains(t, m.Body, "chat confirm "+root)
		}
	}
	assert.Equal(t, 1, told)
	assert.True(t, chatDoneOf(t, h.hereDone("chat-peer-dave", map[string]any{"thread": root, "done": true, "confirm": true})).Done)

	alone := h.there(map[string]any{"channel": "plans", "body": "and this"})
	chatDoneOf(t, h.hereDone(h.carl, map[string]any{"thread": alone, "propose": true, "key": "k2"}))
	assert.NotEqual(t, db.ChatOperator, h.state(alone).ProposedTo)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = 'in'`)
	require.NoError(t, err)
	flowtest.FedEventually(t, "the operator is to confirm", func() bool {
		agentd.FlushFederationOutboxForTest()
		return h.state(alone).ProposedTo == db.ChatOperator
	})
	assert.True(t, chatDoneOf(t, h.hereDone("", map[string]any{"thread": alone, "done": true, "confirm": true})).Done)
}

// An older machine would take it for a question. It gets none, and somebody else confirms.
func TestChatDoneThere_AnOlderMachineIsNotAsked(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	h.old = true
	h.catalog(true)
	root := h.there(map[string]any{"channel": "plans", "body": "paint it"})
	rec := h.hereDone(h.carl, map[string]any{"thread": root, "propose": true, "ask": "ann@bob", "key": "k"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "ann@bob can't confirm it")
	rec = h.hereDone(h.carl, map[string]any{"thread": root, "propose": true, "key": "k"})
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "say who confirms")
	state := chatDoneOf(t, h.hereDone(h.carl, map[string]any{"thread": root, "propose": true, "ask": "operator", "key": "k3"}))
	assert.Equal(t, db.ChatOperator, state.Proposed.To.ID)
	for _, n := range h.got(1) {
		assert.False(t, n.Confirm, "she is told of the answer alone")
	}
}

// Scenario: a proposal waits for Ann's machine, which comes back with an older tclaude. It would read
// a question, so it gets nothing, and the operator here confirms.
func TestChatDoneThere_AMachineThatIsOlderByThen(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "paint it"})
	chatDoneOf(t, h.hereDone(h.carl, map[string]any{"thread": root, "propose": true, "key": "k"}))
	h.got(1)
	h.old = true
	h.catalog(true)
	before := len(h.fh.Peer.Envelopes(proto.KindChatNotice))
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_outbox SET next_attempt_at = 0 WHERE kind = 'chat_notice'`)
	require.NoError(t, err)
	flowtest.FedEventually(t, "the operator is to confirm", func() bool {
		agentd.FlushFederationOutboxForTest()
		return h.state(root).ProposedTo == db.ChatOperator
	})
	for _, env := range h.fh.Peer.Envelopes(proto.KindChatNotice)[before:] {
		var n proto.ChatNoticePayload
		require.NoError(t, env.DecodePayload(&n))
		assert.True(t, n.Settled || !n.Confirm, "%+v", n)
	}
}

// While a channel is archived nobody can confirm, and Ann's machine is told so. When it is open again
// the thread doesn't wait for her.
func TestChatDoneThere_AfterAnArchive(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "paint it"})
	chatDoneOf(t, h.hereDone(h.carl, map[string]any{"thread": root, "propose": true, "key": "k"}))
	h.got(1)
	_, err := db.SetChatChannelArchived(h.plans.ID, true, 100, nil)
	require.NoError(t, err)
	assert.True(t, h.got(2)[1].Settled)
	assert.NotEqual(t, db.ChatOperator, h.state(root).ProposedTo, "in the archive it stays as it was")
	_, err = db.SetChatChannelArchived(h.plans.ID, false, 100, nil)
	require.NoError(t, err)
	flowtest.FedEventually(t, "the operator is to confirm", func() bool {
		agentd.FlushFederationOutboxForTest()
		return h.state(root).ProposedTo == db.ChatOperator
	})
}

// Scenario: Bob, on the laptop, proposes Ann's thread as done, and she confirms from here. Later
// she proposes one of his.
func TestChatDoneThere_TheCommands(t *testing.T) {
	h := newChatTwoMachines(t)
	const plans = "ch:web/plans@laptop"
	h.onLaptop(func() { h.MustPost(chatBobThere, "ch:web/plans", "paint it") })
	h.MustPost(flowtest.ChatAnn, plans, "clean it")
	page, _ := h.page(flowtest.ChatAnn, "/v1/chat/history?channel="+plans)
	bobs, anns := page.Posts[0]["id"].(string), page.Posts[1]["id"].(string)

	out, errs, rc := h.Cli(flowtest.ChatAnn, "done", bobs)
	assert.NotZero(t, rc, out)
	assert.Contains(t, errs, "by a link")
	out, errs, rc = h.Cli(flowtest.ChatAnn, "done", bobs, "--propose", "I painted it", "--key", "painted")
	require.Zero(t, rc, errs)
	again, errs, rc := h.Cli(flowtest.ChatAnn, "done", bobs, "--propose", "I painted it", "--key", "painted")
	require.Zero(t, rc, errs)
	assert.Equal(t, out, again, "the same key posts once")
	assert.Contains(t, out, "Posted in ch:web/plans@laptop")
	assert.Contains(t, out, "is proposed as done; bob@laptop confirms")
	h.onLaptop(func() {
		out, errs, rc := h.Cli(chatBobThere, "confirm", strings.TrimSuffix(bobs, "@laptop"))
		require.Zero(t, rc, errs)
		assert.Contains(t, out, "is done")
	})
	out, errs, rc = h.Cli(flowtest.ChatAnn, "done", anns)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "The thread "+anns+" is done")
	out, errs, rc = h.Cli(flowtest.ChatAnn, "reopen", anns, "not yet, @bob@laptop")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "is open")
	for _, body := range []map[string]any{{"name": "x"}, {"follow": true}, {"link_task": "tk_12345678"}} {
		body["thread"] = anns
		rec := h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "%v: %s", body, rec.Body.String())
	}
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": anns, "done": true}).Code)
}
