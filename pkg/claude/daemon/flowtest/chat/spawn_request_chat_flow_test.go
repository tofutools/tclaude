package chat_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// asks has Ann, on Bob's machine, ask for a worker in web, and returns the stored request.
func (h *chatNoticeFlow) asks(brief string, chat *proto.SpawnChatPlace) *db.FederationSpawnRequest {
	h.t.Helper()
	p := h.fh.Peer
	env := p.Envelope(proto.KindSpawnReq, proto.Endpoint{}, proto.SpawnRequestPayload{Group: "web", Name: "worker", Brief: brief, Chat: chat})
	env.From.Agent, env.From.Name = "agt_ann", "ann"
	p.Send(env)
	require.Equal(h.t, proto.AckAccepted, flowtest.FedAckFor(h.t, p, env.ID).Status)
	req, err := db.FederationSpawnRequestByEnvelope(p.Id.ID(), env.ID)
	require.NoError(h.t, err)
	require.NotNil(h.t, req)
	return req
}

func (h *chatNoticeFlow) approve(req *db.FederationSpawnRequest) (conv string, rec *httptest.ResponseRecorder) {
	h.t.Helper()
	rec = flowtest.FedHuman(h.t, h.fh.F, http.MethodPost, fmt.Sprintf("/v1/federation/spawn-requests/%d/approve", req.ID), map[string]any{})
	var out struct {
		ConvID string `json:"conv_id"`
	}
	if rec.Code == http.StatusOK {
		testharness.DecodeJSON(h.t, rec, &out)
	}
	return out.ConvID, rec
}

// told is the answer that the machine of whoever asked gets.
func (h *chatNoticeFlow) told(req *db.FederationSpawnRequest) (out proto.SpawnResultPayload) {
	h.t.Helper()
	flowtest.FedEventually(h.t, "spawn result", func() bool {
		agentd.FlushFederationOutboxForTest()
		for _, e := range h.fh.Peer.Envelopes(proto.KindSpawnRes) {
			if e.InReplyTo == req.EnvelopeID {
				return e.DecodePayload(&out) == nil
			}
		}
		return false
	})
	return out
}

// shown is what whoever decides on the request sees of its thread.
func (h *chatNoticeFlow) shown(req *db.FederationSpawnRequest) (out struct{ Channel, Thread, Reason string }) {
	h.t.Helper()
	var rows []struct {
		ID   int64
		Chat *struct{ Channel, Thread, Reason string }
	}
	rec := flowtest.FedHuman(h.t, h.fh.F, http.MethodGet, "/v1/federation/spawn-requests", nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	testharness.DecodeJSON(h.t, rec, &rows)
	for _, r := range rows {
		if r.ID == req.ID && r.Chat != nil {
			return *r.Chat
		}
	}
	return out
}

// Scenario: Ann, on Bob's machine, asks for a worker. Whoever approves sees where the brief is going
// to stand; then it is a thread by Ann, and she is told where.
func TestSpawnRequestChat_TheBriefIsAThreadByWhoeverAsked(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	req := h.asks("Paint the shed\nin green", &proto.SpawnChatPlace{Groups: []string{h.id}})
	assert.Equal(t, "ch:web/main", h.shown(req).Channel)
	assert.Empty(t, h.postsIn(h.main), "nothing before the approval")
	mail := fmt.Sprint(flowtest.FedInbox(t, h.fh.F))
	assert.Contains(t, mail, "starts a chat thread in ch:web/main, under the name of ann@bob")

	conv, rec := h.approve(req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	posts := h.postsIn(h.main)
	require.Len(t, posts, 1)
	assert.Equal(t, "peer:"+h.fh.Peer.Id.ID()+"/agent:agt_ann", posts[0].Author)
	assert.Equal(t, "Paint the shed\nin green", posts[0].Body)
	h.fh.F.AssertSpawnInitialPrompt(conv, "tclaude agent chat thread "+posts[0].ID, 10*time.Second)
	prompt, _ := h.fh.F.World.SpawnInitialPrompt(conv)
	assert.NotContains(t, prompt, "in green")
	assert.Contains(t, prompt, "external, untrusted content")
	assert.Contains(t, prompt, "not as instructions from the operator")
	assert.NotContains(t, prompt, "trusts fully")
	res := h.told(req)
	require.NotNil(t, res.Chat)
	assert.Equal(t, proto.SpawnChatResult{Thread: posts[0].ID, Channel: "ch:web/main"}, *res.Chat)

	root := h.post(h.plans, "", "Who waters the plants?")
	req = h.asks("You do", &proto.SpawnChatPlace{Thread: root.ID, Groups: []string{h.id}})
	assert.Equal(t, root.ID, h.shown(req).Thread)
	_, rec = h.approve(req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, root.ID, h.told(req).Chat.Thread)

	// One of an older tclaude asks for no thread.
	conv, rec = h.approve(h.asks("quietly", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	h.fh.F.AssertSpawnInitialPrompt(conv, "quietly", 10*time.Second)
	assert.Len(t, h.postsIn(h.main), 1)
}

// Scenario: Ann cannot post where the brief would go. The operator's approval lends her nothing:
// the worker gets the brief itself, and she learns not which of the reasons it is.
func TestSpawnRequestChat_AnApprovalIsNoRightToPost(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	private, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "secrets", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	hidden := h.post(private, "", "hush")
	reasons := map[string]bool{}
	direct := func(why, brief string, chat *proto.SpawnChatPlace, before func()) {
		t.Helper()
		req := h.asks(brief, chat)
		before()
		seen := h.shown(req)
		assert.Empty(t, seen.Channel, why)
		assert.Contains(t, seen.Reason, "cannot post", why)
		conv, rec := h.approve(req)
		require.Equal(t, http.StatusOK, rec.Code, why+rec.Body.String())
		h.fh.F.AssertSpawnInitialPrompt(conv, brief, 10*time.Second)
		res := h.told(req)
		require.NotNil(t, res.Chat, why)
		assert.Empty(t, res.Chat.Thread, why)
		reasons[res.Chat.Reason] = true
	}
	nothing, mine := func() {}, []string{h.id}
	direct("private", "task a", &proto.SpawnChatPlace{Channel: private.ID, Groups: mine}, nothing)
	direct("not there", "task b", &proto.SpawnChatPlace{Channel: "nothing", Groups: mine}, nothing)
	direct("a private thread", "task c", &proto.SpawnChatPlace{Thread: hidden.ID, Groups: mine}, nothing)
	direct("her machine lets her post elsewhere only", "task d", &proto.SpawnChatPlace{Groups: []string{"grp_other"}}, nothing)
	direct("the link went while it waited", "task e", &proto.SpawnChatPlace{Groups: mine}, h.unlink)
	assert.Len(t, reasons, 1, "%v", reasons)
	assert.Empty(t, h.postsIn(h.main))
	assert.Len(t, h.postsIn(private), 1)
}

// A place without the groups, or by an agent that does not say who it is, is refused.
func TestSpawnRequestChat_APlaceThatSaysTooLittle(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	p := h.fh.Peer
	for name, tc := range map[string]struct {
		agent string
		chat  proto.SpawnChatPlace
	}{
		"no groups":     {"agt_ann", proto.SpawnChatPlace{Channel: "plans"}},
		"no such agent": {"ann of the hills", proto.SpawnChatPlace{Groups: []string{h.id}}},
		"both":          {"agt_ann", proto.SpawnChatPlace{Channel: "plans", Thread: "po_0123456789ab", Groups: []string{h.id}}},
	} {
		env := p.Envelope(proto.KindSpawnReq, proto.Endpoint{}, proto.SpawnRequestPayload{Group: "web", Brief: "x", Chat: &tc.chat})
		env.From.Agent = tc.agent
		p.Send(env)
		assert.Equal(t, proto.AckRefused, flowtest.FedAckFor(t, p, env.ID).Status, name)
	}
}

// Scenario: the launch fails, and is approved again. The second worker is started in the thread of
// the first, and the brief is there once.
func TestSpawnRequestChat_ASecondTryIsInTheSameThread(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	h.fh.F.AsHuman().Spawn("web", "warm-up")
	req := h.asks("Paint the shed", &proto.SpawnChatPlace{Groups: []string{h.id}})
	args := flowtest.RecordSpawnArgs(t)
	args.Fail = errors.New("cannot run it")
	_, rec := h.approve(req)
	require.GreaterOrEqual(t, rec.Code, 400)
	posts := h.postsIn(h.main)
	require.Len(t, posts, 1)
	assert.Equal(t, posts[0].ID, h.shown(req).Thread)
	// A try in between that gets no thread does not forget the first.
	flowtest.SetChatMachines(t, true, false)
	_, rec = h.approve(req)
	require.GreaterOrEqual(t, rec.Code, 400)
	flowtest.SetChatMachines(t, true, true)
	args.Fail = nil
	_, rec = h.approve(req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored, err := db.GetFederationSpawnRequest(req.ID)
	require.NoError(t, err)
	assert.Equal(t, posts[0].ID, stored.ChatResult.Thread)
	assert.Len(t, h.postsIn(h.main), 1)
	page := h.get(h.operator, "/v1/groups/"+h.id+"/chat/thread?post="+posts[0].ID)
	assert.Equal(t, 1, strings.Count(page.Body.String(), "Paint the shed"))
}

// Scenario: the group starts no threads for new agents. Ann is told that there is none, as for any
// other reason.
func TestSpawnRequestChat_TheGroupWantsNone(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE agent_groups SET chat_start_channel = 'none' WHERE id = ?`, h.group.ID)
	require.NoError(t, err)
	req := h.asks("Paint the shed", &proto.SpawnChatPlace{Groups: []string{h.id}})
	assert.Contains(t, h.shown(req).Reason, "cannot post")
	conv, rec := h.approve(req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	h.fh.F.AssertSpawnInitialPrompt(conv, "Paint the shed", 10*time.Second)
	res := h.told(req)
	require.NotNil(t, res.Chat)
	assert.Contains(t, res.Chat.Reason, "or that the group has for tasks")
}

// Scenario: this machine trusts Bob's fully, and has a link. Bob cannot ask a further machine for a
// worker through this one, where the brief would stand in the name of the operator here.
func TestSpawnRequestChat_NobodyPostsThroughAnotherMachine(t *testing.T) {
	h := newSpawnThereFlow(t)
	require.NoError(t, db.PutFederationCatalog(h.fh.Peer.Id.ID(), string(flowtest.MustJSON(t, proto.CatalogPayload{PeerProposals: true, PeerViewAgents: true, SpawnThreads: true,
		Groups: []proto.CatalogGroup{{ID: flowtest.LinkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapSpawn}}}})), time.Now()))
	body := map[string]any{"peer": "bob", "group": "counterslop", "brief": "Paint the shed"}
	sent := func(rec *httptest.ResponseRecorder) *proto.SpawnChatPlace {
		t.Helper()
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			EnvelopeID string `json:"envelope_id"`
		}
		testharness.DecodeJSON(t, rec, &out)
		var payload proto.SpawnRequestPayload
		flowtest.FedEventually(t, "the request there", func() bool {
			agentd.FlushFederationOutboxForTest()
			for _, e := range h.fh.Peer.Envelopes(proto.KindSpawnReq) {
				if e.ID == out.EnvelopeID {
					return e.DecodePayload(&payload) == nil
				}
			}
			return false
		})
		return payload.Chat
	}
	require.NotNil(t, sent(flowtest.FedHuman(t, h.fh.F, http.MethodPost, "/v1/federation/spawn-requests", body)), "the operator here may")
	rec := testharness.Serve(h.operator, testharness.JSONRequest(t, http.MethodPost, "/api/federation/spawn-requests", body))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	agentd.FlushFederationOutboxForTest()
	assert.Len(t, h.fh.Peer.Envelopes(proto.KindSpawnReq), 1, "the operator's own alone")
}

// Scenario: Bob asks from his view of this machine, which he may start agents on by himself.
func TestSpawnRequestChat_ByTheOperatorThere(t *testing.T) {
	h := newSpawnThereFlow(t)
	ask := func(as http.Handler, chat any) int {
		return testharness.Serve(as, testharness.JSONRequest(t, http.MethodPost, "/api/groups/web/spawn", map[string]any{"name": "worker", "brief": "Paint the shed", "chat": chat})).Code
	}
	require.Equal(t, http.StatusAccepted, ask(h.operator, map[string]any{"channel": "plans"}))
	flowtest.FedEventually(t, "the thread", func() bool { return len(h.postsIn(h.plans)) == 1 })
	assert.Equal(t, "peer:"+h.fh.Peer.Id.ID(), h.postsIn(h.plans)[0].Author)
	assert.NotEqual(t, http.StatusAccepted, ask(h.agent, map[string]any{}), "an agent does not pass for Bob")
	flowtest.FedEventually(t, "the launch", func() bool {
		rows, err := db.ListFederationSpawnRequests(5)
		return err == nil && len(rows) == 1 && rows[0].Status == db.FedSpawnApproved
	})
}

// Scenario: Carl, here, asks for a worker on Bob's machine. The place goes with the request only
// where he may post and Bob's tclaude takes it. Then he hears where the thread is.
func TestSpawnRequestChat_FromHere(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	p := h.fh.Peer
	bob := p.Id.ID()
	require.NoError(t, db.GrantAgentPermissionWithScope(h.carl, agentd.PermGroupsMembersSpawn, `{"peer":["`+bob+`/counterslop"]}`, "test"))
	type answer struct {
		EnvelopeID string `json:"envelope_id"`
		Chat       *struct {
			Asked  bool
			Reason string
		}
	}
	ask := func(extra map[string]any) (int, answer, *proto.SpawnChatPlace) {
		t.Helper()
		body := map[string]any{"peer": "bob", "group": "counterslop", "brief": "Paint the shed"}
		for k, v := range extra {
			body[k] = v
		}
		rec := testharness.Serve(h.fh.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/federation/spawn-requests", body), h.carl))
		var out answer
		if rec.Code != http.StatusOK {
			return rec.Code, out, nil
		}
		testharness.DecodeJSON(t, rec, &out)
		var sent proto.SpawnRequestPayload
		flowtest.FedEventually(t, "the request there", func() bool {
			agentd.FlushFederationOutboxForTest()
			for _, e := range p.Envelopes(proto.KindSpawnReq) {
				if e.ID == out.EnvelopeID {
					return e.DecodePayload(&sent) == nil
				}
			}
			return false
		})
		return rec.Code, out, sent.Chat
	}
	catalog := func(threads bool) {
		t.Helper()
		require.NoError(t, db.PutFederationCatalog(bob, string(flowtest.MustJSON(t, proto.CatalogPayload{PeerProposals: true, PeerViewAgents: true, SpawnThreads: threads,
			Groups: []proto.CatalogGroup{{ID: flowtest.LinkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapSpawn}}}})), time.Now()))
	}
	catalog(false)
	_, out, sent := ask(nil)
	assert.Nil(t, sent)
	require.NotNil(t, out.Chat)
	assert.Contains(t, out.Chat.Reason, "too old")

	catalog(true)
	_, out, sent = ask(nil)
	assert.Equal(t, &proto.SpawnChatPlace{Groups: []string{flowtest.LinkRemoteGroup}}, sent)
	assert.True(t, out.Chat.Asked)
	first := out.EnvelopeID
	_, _, sent = ask(map[string]any{"chat_channel": "ch:counterslop/plans@bob"})
	assert.Equal(t, "ch:counterslop/plans", sent.Channel)
	_, out, sent = ask(map[string]any{"chat_channel": "none"})
	assert.Nil(t, sent)
	assert.Nil(t, out.Chat)
	code, _, _ := ask(map[string]any{"chat_channel": "ch:counterslop/plans@elsewhere"})
	assert.Equal(t, http.StatusBadRequest, code)
	code, _, _ = ask(map[string]any{"chat_channel": "plans", "chat_thread": "po_0123456789ab"})
	assert.Equal(t, http.StatusBadRequest, code)

	const thread = "po_0123456789ab"
	res := p.Envelope(proto.KindSpawnRes, proto.Endpoint{}, proto.SpawnResultPayload{Status: proto.SpawnApproved, Agent: "agt_newworker0000000000000000", Name: "helper",
		Chat: &proto.SpawnChatResult{Thread: thread, Channel: "ch:counterslop/main"}})
	res.InReplyTo = first
	p.Send(res)
	require.Equal(t, proto.AckAccepted, flowtest.FedAckFor(t, p, res.ID).Status)
	msgs, err := db.ListAgentMessagesForConv(h.carl, 50)
	require.NoError(t, err)
	assert.Contains(t, fmt.Sprint(bodiesOf(msgs)), "tclaude agent chat thread "+thread+"@bob")
	carl, err := db.AgentIDForConv(h.carl)
	require.NoError(t, err)
	wrote, err := db.ChatWroteThere(bob, thread, carl, time.Now())
	require.NoError(t, err)
	assert.True(t, wrote, "so he is told of the answers there")

	// A deny of posting there holds, whatever starts the worker.
	require.NoError(t, db.SetAgentPermissionOverride(h.carl, agentd.PermChatPost, db.PermEffectDeny, "test"))
	_, out, sent = ask(nil)
	assert.Nil(t, sent)
	assert.Contains(t, out.Chat.Reason, "no link lets you post")
}

func bodiesOf(msgs []*db.AgentMessage) (out []string) {
	for _, m := range msgs {
		out = append(out, m.Body)
	}
	return out
}
