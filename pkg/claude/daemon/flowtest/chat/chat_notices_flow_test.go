package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// chatNoticeFlow is a group here, web, with Carl in it, and Bob's machine with a link each way and
// the agents Ann and Zoe there.
type chatNoticeFlow struct {
	*peerChatFlow
	carl string
	// old: Bob's machine can't confirm.
	old bool
}

func newChatNoticeFlow(t *testing.T, takes bool) *chatNoticeFlow {
	t.Helper()
	h := &chatNoticeFlow{peerChatFlow: newPeerChatFlow(t), carl: "chat-peer-carl"}
	h.member("carl")
	h.catalog(takes)
	return h
}

// catalog has Bob's machine say whom it shares, and whether it takes notices.
func (h *chatNoticeFlow) catalog(takes bool) {
	h.t.Helper()
	flowtest.SendProposalControl(h.fh.Peer, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, PeerViewAgents: true, ChatNotices: takes, ChatConfirms: takes && !h.old, Groups: []proto.CatalogGroup{{
		ID: flowtest.LinkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapRoster, proto.CapMail},
		Members: []proto.CatalogMember{{Agent: "agt_ann", Name: "ann"}, {Agent: "agt_zoe", Name: "zoe"}}}}})
	flowtest.FedEventually(h.t, "Bob's catalog", func() bool {
		raw, _, _ := db.GetFederationCatalog(h.fh.Peer.Id.ID())
		return strings.Contains(raw, "agt_zoe") && strings.Contains(raw, "chat_notices") == takes && strings.Contains(raw, "chat_confirms") == (takes && !h.old)
	})
}

type chatNoticePost struct {
	ID         string   `json:"id"`
	Unresolved []string `json:"unresolved"`
	ToldThere  []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Why    string `json:"why"`
		Untold string `json:"untold"`
	} `json:"told_there"`
}

// here posts as Carl, or with "" as the operator.
func (h *chatNoticeFlow) here(conv string, body map[string]any) (out chatNoticePost) {
	h.t.Helper()
	req := testharness.JSONRequest(h.t, http.MethodPost, "/v1/chat/posts", body)
	if conv != "" {
		req = agentd.AsAgentPeer(req, conv)
	} else {
		req = agentd.AsHumanPeer(req)
	}
	rec := testharness.Serve(h.fh.F.Mux, req)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// there posts as Ann, on Bob's machine.
func (h *chatNoticeFlow) there(body map[string]any) string {
	h.t.Helper()
	rec := h.send(h.agent, body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		ID string `json:"id"`
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.ID
}

type chatNoticeGot struct {
	To string
	proto.ChatNoticePayload
}

// got waits until Bob's machine has n notices, and returns them.
func (h *chatNoticeFlow) got(n int) (out []chatNoticeGot) {
	h.t.Helper()
	flowtest.FedEventually(h.t, "notices", func() bool {
		agentd.FlushFederationOutboxForTest()
		return len(h.fh.Peer.Envelopes(proto.KindChatNotice)) >= n
	})
	agentd.FlushFederationOutboxForTest()
	seen := map[string]bool{}
	for _, env := range h.fh.Peer.Envelopes(proto.KindChatNotice) {
		if seen[env.ID] {
			continue // sent again, as nobody there says that it came
		}
		seen[env.ID] = true
		one := chatNoticeGot{To: env.To.Agent}
		require.NoError(h.t, env.DecodePayload(&one.ChatNoticePayload))
		assert.NotContains(h.t, string(env.Payload), "secret", "ids, and no text")
		out = append(out, one)
	}
	require.Len(h.t, out, n)
	return out
}

// Scenario: Ann, on Bob's machine, begins a thread. Carl answers and later asks her, and the
// operator here names her and Bob. Their machine is told of each, with ids alone, and when Ann
// has answered that the question is settled.
func TestChatNotices_WhoIsTold(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	answer := h.here(h.carl, map[string]any{"thread": root, "body": "a secret yes"})
	require.Len(t, answer.ToldThere, 1)
	assert.Equal(t, "ann@bob", answer.ToldThere[0].Name)
	assert.Empty(t, answer.ToldThere[0].Untold)
	want := func(to, post, why string, settled bool) chatNoticeGot {
		return chatNoticeGot{To: to, ChatNoticePayload: proto.ChatNoticePayload{Group: h.id, Channel: h.plans.ID, Thread: root, Post: post, Why: why, Settled: settled}}
	}
	expect := []chatNoticeGot{want("agt_ann", answer.ID, "thread", false)}
	assert.Equal(t, expect, h.got(1))

	asked := h.here(h.carl, map[string]any{"thread": root, "body": "a secret when?", "ask": "ann@bob"})
	expect = append(expect, want("agt_ann", asked.ID, "asked", false))
	assert.Equal(t, expect, h.got(2))
	first, err := db.GetChatPost(root)
	require.NoError(t, err)
	threads, err := db.ChatThreadsOf([]*db.ChatPost{first})
	require.NoError(t, err)
	assert.Equal(t, db.ChatElsewhere{Machine: h.fh.Peer.Id.ID(), Agent: "agt_ann"}.String(), threads[root].WaitsFor)

	h.there(map[string]any{"thread": root, "body": "tomorrow"})
	expect = append(expect, want("agt_ann", asked.ID, "asked", true))
	assert.Equal(t, expect, h.got(3), "she is not told of her own answer")

	rec := h.send(h.operator, map[string]any{"thread": root, "body": "I am here too"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := h.got(4) // Ann hears of that
	assert.Equal(t, "agt_ann", got[3].To)
	named := h.here("", map[string]any{"thread": root, "body": "@ann@bob and @operator@bob, a secret"})
	assert.Empty(t, named.Unresolved)
	got = h.got(6)
	assert.ElementsMatch(t, []chatNoticeGot{want("agt_ann", named.ID, "named", false), want("", named.ID, "named", false)}, got[4:])
}

// Who is not in the thread is named only by a link that leads there, and never from there.
func TestChatNotices_WhoCanBeNamed(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	first := h.here(h.carl, map[string]any{"channel": "ch:web/plans", "body": "hello @zoe@bob, @agt_zoe@bob and @nobody@bob"})
	require.Len(t, first.ToldThere, 1)
	assert.Equal(t, "zoe@bob", first.ToldThere[0].Name)
	assert.Equal(t, []string{"@nobody@bob"}, first.Unresolved)
	assert.Equal(t, "agt_zoe", h.got(1)[0].To)

	rec := h.send(h.agent, map[string]any{"channel": "plans", "body": "hello", "ask": "zoe@bob"})
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET messaging_off = 1 WHERE direction = 'out'`)
	require.NoError(t, err)
	again := h.here(h.carl, map[string]any{"channel": "ch:web/plans", "body": "hello @zoe@bob"})
	assert.Empty(t, again.ToldThere)
	assert.Equal(t, []string{"@zoe@bob"}, again.Unresolved)

	// An edit keeps whom the post named, and tells nobody.
	req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": first.ID, "body": "hi @zoe@bob"}), h.carl)
	rec = testharness.Serve(h.fh.F.Mux, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "agt_zoe")
	h.got(1)

	// Nor is anybody in a private channel.
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET messaging_off = 0`)
	require.NoError(t, err)
	assert.Empty(t, h.here("", map[string]any{"channel": hush.ID, "body": "@zoe@bob"}).ToldThere)
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: hush.ID, Author: db.ChatOperator, Body: "x", WaitsFor: db.ChatElsewhere{Machine: h.fh.Peer.Id.ID()}.String()})
	assert.Error(t, err)
}

// The operator of a linked machine can be asked and named before they wrote anything, while links in
// both directions open the channels. It is that machine's operator alone.
func TestChatNotices_TheOperatorThere(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	bob := db.ChatElsewhere{Machine: h.fh.Peer.Id.ID()}.String()
	asked := h.here(h.carl, map[string]any{"channel": "ch:web/plans", "body": "a secret question", "ask": "operator@bob"})
	require.Len(t, asked.ToldThere, 1)
	assert.Equal(t, bob, asked.ToldThere[0].ID)
	named := h.here("", map[string]any{"channel": "ch:web/plans", "body": "a secret for @operator@bob"})
	require.Len(t, named.ToldThere, 1)
	assert.Equal(t, bob, named.ToldThere[0].ID)
	for _, got := range h.got(2) {
		assert.Empty(t, got.To, "to the operator there")
	}
	mine := h.here(h.carl, map[string]any{"channel": "ch:web/plans", "body": "@operator, and nobody else"})
	assert.Empty(t, mine.ToldThere, "the plain word is the operator here")

	refused := func(why string) {
		t.Helper()
		for _, conv := range []string{h.carl, ""} {
			req := testharness.JSONRequest(t, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:web/plans", "body": "x", "ask": "operator@bob"})
			if conv == "" {
				req = agentd.AsHumanPeer(req)
			} else {
				req = agentd.AsAgentPeer(req, conv)
			}
			rec := testharness.Serve(h.fh.F.Mux, req)
			assert.Equal(t, http.StatusNotFound, rec.Code, why+": "+rec.Body.String())
			assert.Contains(t, rec.Body.String(), "both links have to open the chat channels", why)
			assert.Empty(t, h.here(conv, map[string]any{"channel": "ch:web/plans", "body": "look, @operator@bob"}).ToldThere, why)
		}
	}
	d, err := db.Open()
	require.NoError(t, err)
	for _, way := range []string{"in", "out"} {
		_, err = d.Exec(`UPDATE federation_group_links SET channels_off = 1 WHERE direction = ?`, way)
		require.NoError(t, err)
		refused("messages only, " + way)
		_, err = d.Exec(`UPDATE federation_group_links SET channels_off = 0`)
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = ?`, way)
		require.NoError(t, err)
		refused("no link, " + way)
		_, err = d.Exec(`UPDATE federation_group_links SET local_state = 'active'`)
		require.NoError(t, err)
	}
	h.got(2)
	// They can read there also by a link for owners alone, and while their agents can't.
	require.NoError(t, db.SetFederationPeerAgentViews(h.fh.Peer.Id.ID(), db.FederationPeerAgentViewsDeny))
	_, err = d.Exec(`UPDATE federation_group_links SET mode = 'owners->members' WHERE direction = 'in'`)
	require.NoError(t, err)
	assert.Len(t, h.here(h.carl, map[string]any{"channel": "ch:web/plans", "body": "@operator@bob again"}).ToldThere, 1, "open again")
	// Over a link from here for owners alone, only an owner can.
	_, err = d.Exec(`UPDATE federation_group_links SET mode = 'owners->members' WHERE direction = 'out'`)
	require.NoError(t, err)
	byCarl := map[string]any{"channel": "ch:web/plans", "body": "look, @operator@bob"}
	assert.Empty(t, h.here(h.carl, byCarl).ToldThere, "a member")
	require.NoError(t, db.AddAgentGroupOwner(h.group.ID, h.carl, "test"))
	assert.Len(t, h.here(h.carl, byCarl).ToldThere, 1, "an owner")
}

// A machine that doesn't say that it takes notices gets none, and whoever names somebody there is
// told so. What it was not told of doesn't come later.
func TestChatNotices_AMachineThatTakesNone(t *testing.T) {
	h := newChatNoticeFlow(t, false)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	answer := h.here(h.carl, map[string]any{"thread": root, "body": "yes?", "ask": "ann@bob"})
	require.Len(t, answer.ToldThere, 1)
	assert.Contains(t, answer.ToldThere[0].Untold, "can't tell them")
	agentd.FlushFederationOutboxForTest()
	h.catalog(true)
	h.got(0)
	open, err := db.OpenChatNotices(0, 10)
	require.NoError(t, err)
	assert.Empty(t, open)
}

// Scenario: the link goes. Nobody there is told of anything new, but a question that they were
// asked before is settled there too.
func TestChatNotices_TheLinkGoes(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	asked := h.here(h.carl, map[string]any{"thread": root, "body": "when?", "ask": "ann@bob"})
	h.got(1)
	// One that waits to go out when the link goes.
	agentd.HoldFederationOutboxForTest(func() {
		h.here(h.carl, map[string]any{"thread": root, "body": "or not?"})
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = 'in'`)
		require.NoError(t, err)
	})
	h.here(h.carl, map[string]any{"thread": root, "body": "never mind"})
	h.got(1)
	_, err := db.SetChatThreadDone(root, db.ChatOperator, true)
	require.NoError(t, err)
	got := h.got(2)
	assert.Equal(t, asked.ID, got[1].Post)
	assert.True(t, got[1].Settled)
}

// Which end of a question their machine hears of: a newer one to the same person replaces it, and
// an archived or deleted group takes its questions along. A machine whose agents are let in
// nowhere has nobody who could be asked.
func TestChatNotices_TheQuestionEnds(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	first := h.here(h.carl, map[string]any{"thread": root, "body": "when?", "ask": "ann@bob"})
	h.got(1)
	second := h.here(h.carl, map[string]any{"thread": root, "body": "and where?", "ask": "ann@bob"})
	settled := func(got []chatNoticeGot) (out []string) {
		for _, n := range got {
			if n.Settled {
				out = append(out, n.Post)
			}
		}
		return out
	}
	assert.Equal(t, []string{first.ID}, settled(h.got(3)))

	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO federation_peer_agent_views (peer, policy, updated_at) VALUES (?, 'deny', 1) ON CONFLICT(peer) DO UPDATE SET policy = 'deny'`, h.fh.Peer.Id.ID())
	require.NoError(t, err)
	none := h.here(h.carl, map[string]any{"channel": "ch:web/plans", "body": "hello @zoe@bob"})
	assert.Empty(t, none.ToldThere)
	assert.Equal(t, []string{"@zoe@bob"}, none.Unresolved)

	// The posts go with the group, and which question it was is still known.
	_, _, err = db.DeleteAgentGroupAndChat("web")
	require.NoError(t, err)
	got := h.got(4)
	assert.Equal(t, []string{first.ID, second.ID}, settled(got))
	assert.Equal(t, h.id, got[3].Group)
	assert.Equal(t, root, got[3].Thread)
}

// By a link for the owners of the group there alone, nobody can be named whom no catalog tells for
// an owner. Who wrote in the thread was one, as their own machine asked. Who was only named in it,
// by a link for all that is no more, is not told of it any longer.
func TestChatNotices_ALinkForOwners(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	require.Len(t, h.here(h.carl, map[string]any{"thread": root, "body": "what does @zoe@bob say?"}).ToldThere, 2)
	h.got(2)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET mode = ? WHERE direction = 'in'`, db.LinkModeOwnersToMembers)
	require.NoError(t, err)
	post := h.here(h.carl, map[string]any{"thread": root, "body": "@ann@bob and @zoe@bob"})
	require.Len(t, post.ToldThere, 1)
	assert.Equal(t, "ann@bob", post.ToldThere[0].Name)
	assert.Equal(t, []string{"@zoe@bob"}, post.Unresolved)
	assert.Equal(t, "agt_ann", h.got(3)[2].To)
}

// Scenario: Bob's machine is away while a thread goes on. One notice waits for each who is in it,
// the newest, which says that they were named meanwhile, and one for the open question. If the
// newest post is deleted, the one before it counts again.
func TestChatNotices_AMachineThatIsAway(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	h.fh.Peer.Disconnect()
	flowtest.FedEventually(t, "Bob's machine is away", func() bool {
		for _, p := range flowtest.FedStatus(t, h.fh.F).Peers {
			if p.InstanceID == h.fh.Peer.Id.ID() {
				return !p.Online
			}
		}
		return false
	})
	waits := func() map[string]string {
		agentd.FlushFederationOutboxForTest()
		out := map[string]string{}
		rows, err := db.ListFederationOutbox(100)
		require.NoError(t, err)
		for _, r := range rows {
			if r.Kind == proto.KindChatNotice && (r.State == db.FedOutboxQueued || r.State == db.FedOutboxSent) {
				n, err := db.ChatNoticeOfEnvelope(r.EnvelopeID)
				require.NoError(t, err)
				require.NotNil(t, n, "a question that never left is not settled there")
				out[n.Post] = n.Why
			}
		}
		return out
	}
	h.here(h.carl, map[string]any{"thread": root, "body": "when?", "ask": "ann@bob"})
	waits()
	asked := h.here(h.carl, map[string]any{"thread": root, "body": "and where?", "ask": "ann@bob"})
	assert.Equal(t, map[string]string{asked.ID: "asked"}, waits())
	h.here(h.carl, map[string]any{"thread": root, "body": "@ann@bob, look"})
	before, last := chatNoticePost{}, chatNoticePost{}
	for range 3 {
		waits()
		before, last = last, h.here(h.carl, map[string]any{"thread": root, "body": "and on"})
	}
	assert.Equal(t, map[string]string{asked.ID: "asked", last.ID: "named"}, waits())

	// Not while a pass of the daemon's runs: it could have tried the last one just before, and write
	// down after this when it is due again.
	agentd.HoldFederationOutboxForTest(func() {
		_, err := db.DeleteChatPost(last.ID, db.ChatOperator)
		require.NoError(t, err)
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE federation_outbox SET next_attempt_at = 0`)
		require.NoError(t, err)
	})
	assert.Equal(t, map[string]string{asked.ID: "asked", before.ID: "named"}, waits())
}

// A post is for 30 on other machines at most. A thread that more are in goes on.
func TestChatNotices_SoManyAtMost(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.post(h.plans, "", "who comes?")
	names := []string{}
	for i := range 31 {
		who := db.ChatElsewhere{Machine: h.fh.Peer.Id.ID(), Agent: fmt.Sprintf("agt_n%02d", i)}.String()
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: root.ID, Author: who, AuthorName: fmt.Sprintf("n%02d", i), Body: "me"})
		require.NoError(t, err)
		names = append(names, fmt.Sprintf("@n%02d@bob", i))
	}
	assert.Len(t, h.here(h.carl, map[string]any{"thread": root.ID, "body": "good"}).ToldThere, 30)
	req := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "look, " + strings.Join(names, " ")}), h.carl)
	rec := testharness.Serve(h.fh.F.Mux, req)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "name fewer")
}

// refuse has Bob's machine refuse the notice of the post.
func (h *chatNoticeFlow) refuse(post string) {
	h.t.Helper()
	for _, env := range h.fh.Peer.Envelopes(proto.KindChatNotice) {
		var in proto.ChatNoticePayload
		require.NoError(h.t, env.DecodePayload(&in))
		if in.Post == post {
			ack := h.fh.Peer.Envelope(proto.KindAck, proto.Endpoint{}, proto.AckPayload{Status: proto.AckRefused, Code: "not_exported", Reason: "not for anybody here"})
			ack.InReplyTo = env.ID
			h.fh.Peer.Send(ack)
			return
		}
	}
	h.t.Fatalf("no notice of %s", post)
}

// untold waits until the thread says why nobody will answer it.
func (h *chatNoticeFlow) untold(root, want string) {
	h.t.Helper()
	flowtest.FedEventually(h.t, "the thread says "+want, func() bool {
		agentd.FlushFederationOutboxForTest()
		rec := testharness.Serve(h.fh.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(h.t, http.MethodGet, "/v1/chat/threads?post="+root, nil)))
		require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			First struct {
				State struct {
					Untold string `json:"waits_untold"`
				} `json:"state"`
			} `json:"first"`
		}
		require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.First.State.Untold == want
	})
}

// carlTold are the messages to Carl that no answer will come.
func (h *chatNoticeFlow) carlTold() (out []string) {
	h.t.Helper()
	msgs, err := db.ListAgentMessagesForConv(h.carl, 100)
	require.NoError(h.t, err)
	for _, m := range msgs {
		if strings.Contains(m.Subject, "No answer will come") {
			out = append(out, m.Body)
		}
	}
	return out
}

// Scenario: Carl asks Ann, and her machine does not take the question. The thread says so, and
// Carl is told once. He asks Zoe, who can answer.
func TestChatNotices_AQuestionThatIsRefused(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	asked := h.here(h.carl, map[string]any{"thread": root, "body": "when?", "ask": "ann@bob"})
	h.got(1)
	h.untold(root, "")
	h.refuse(asked.ID)
	h.untold(root, "refused")
	agentd.FlushFederationOutboxForTest()
	told := h.carlTold()
	require.Len(t, told, 1)
	assert.Contains(t, told[0], "ann@bob was not told of your question "+asked.ID)
	assert.Contains(t, told[0], "chat withdraw "+asked.ID)

	h.here(h.carl, map[string]any{"thread": root, "body": "then you?", "ask": "zoe@bob"})
	h.untold(root, "")
	assert.Len(t, h.carlTold(), 1)
}

// Scenario: Ann was told of the question, and then the link is closed. The thread says that she
// can't read it any more, until the link is open again.
func TestChatNotices_AQuestionWhoseLinkGoes(t *testing.T) {
	h := newChatNoticeFlow(t, true)
	root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
	h.here(h.carl, map[string]any{"thread": root, "body": "when?", "ask": "ann@bob"})
	h.got(1)
	link := func(state string) {
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE federation_group_links SET local_state = ? WHERE direction = 'in'`, state)
		require.NoError(t, err)
	}
	link("revoked")
	h.untold(root, "closed")
	told := h.carlTold()
	require.Len(t, told, 1)
	assert.Contains(t, told[0], "ann@bob can't read the channel any more")
	// The notice waits in the outbox, and is held back when it is due: that is no second reason.
	due := func() string {
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE federation_outbox SET next_attempt_at = 0 WHERE kind = 'chat_notice'`)
		require.NoError(t, err)
		agentd.FlushFederationOutboxForTest()
		var state string
		require.NoError(t, d.QueryRow(`SELECT state FROM federation_outbox WHERE kind = 'chat_notice'`).Scan(&state))
		return state
	}
	assert.Equal(t, db.FedOutboxRefused, due())
	h.untold(root, "closed")
	assert.Len(t, h.carlTold(), 1)
	link("active")
	h.untold(root, "")
	assert.NotEqual(t, db.FedOutboxRefused, due(), "it goes out again")
	// An end of the question, and nobody is told any more.
	_, err := db.SetChatThreadDone(root, db.ChatOperator, true)
	require.NoError(t, err)
	link("revoked")
	agentd.FlushFederationOutboxForTest()
	h.untold(root, "")
	assert.Len(t, h.carlTold(), 1)
}
