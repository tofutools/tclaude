package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type humanChatFlow struct {
	*peerChatFlow
	carl string
	hush *db.ChatChannel
	// open is a question in an open channel, secret one in a private one, direct one in the
	// operator's direct messages, done a proposal, and carls a question to somebody else.
	open, secret, direct, done, carls *db.ChatPost
}

type humanChatRow struct {
	Thread  string `json:"thread"`
	Channel struct {
		ID      string `json:"id"`
		Private bool   `json:"private"`
	} `json:"channel"`
	First    map[string]any `json:"first"`
	Proposal map[string]any `json:"proposal"`
	// Version is the thread's.
	Version    int64 `json:"version"`
	Answerable bool  `json:"answerable"`
}

type humanChatList struct {
	Questions []humanChatRow `json:"questions"`
	Total     int            `json:"questions_total"`
	Next      string         `json:"questions_next"`
	Confirm   []humanChatRow `json:"confirm"`
}

func newHumanChatFlow(t *testing.T) *humanChatFlow {
	h := &humanChatFlow{peerChatFlow: newPeerChatFlow(t)}
	h.carl = h.member("carl")
	var err error
	h.hush, err = db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: h.carl})
	require.NoError(t, err)
	dm, err := db.ChatDirectChannel(h.carl, db.ChatOperator, true)
	require.NoError(t, err)
	dora := h.member("dora")
	ask := func(c *db.ChatChannel, whom, body string) *db.ChatPost {
		by, name := h.carl, "carl"
		if whom == by {
			by, name = dora, "dora"
		}
		p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: by, AuthorName: name, Body: body, WaitsFor: whom})
		require.NoError(t, err)
		return p
	}
	h.open = ask(h.plans, db.ChatOperator, "red or blue?")
	h.secret = ask(h.hush, db.ChatOperator, "is it a secret?")
	h.direct = ask(dm, db.ChatOperator, "may I go home?")
	h.done = h.post(h.plans, "", "paint it")
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: h.done.ID, Author: h.carl, AuthorName: "carl", Body: "painted", Propose: true, ProposeTo: db.ChatOperator})
	require.NoError(t, err)
	h.carls = ask(h.plans, h.carl, "are you there?")
	return h
}

func (h *humanChatFlow) trust(level string) {
	h.t.Helper()
	peer, err := db.GetFederationPeer(h.fh.Peer.Id.ID())
	require.NoError(h.t, err)
	peer.TrustLevel = level
	require.NoError(h.t, db.TrustFederationPeer(*peer))
}

func (h *humanChatFlow) grant(slug, scope string) {
	h.t.Helper()
	body := map[string]any{"peer": "bob", "slug": slug}
	if scope != "" {
		body["scope"] = scope
	}
	rec := flowtest.FedHuman(h.t, h.fh.F, "POST", "/v1/federation/grants", body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
}

func (h *humanChatFlow) answer(as http.Handler, body map[string]any) *httptest.ResponseRecorder {
	h.t.Helper()
	return testharness.Serve(as, testharness.JSONRequest(h.t, http.MethodPost, "/api/human-chat/answer", body))
}

func (h *humanChatFlow) list(query string) (out humanChatList) {
	h.t.Helper()
	rec := h.get(h.operator, "/api/human-chat"+query)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *humanChatFlow) newestAnswer() *db.ChatPost {
	h.t.Helper()
	posts, err := db.ListChatReplies(h.secret.ID, db.ChatPostPage{Limit: 1})
	require.NoError(h.t, err)
	require.Len(h.t, posts, 1)
	return posts[0]
}

func threadsOf(rows []humanChatRow) (out []string) {
	for _, row := range rows {
		out = append(out, row.Thread)
	}
	return out
}

// codes are what the three routes answer, for the question in the open channel.
func (h *humanChatFlow) codes(as http.Handler) [3]int {
	h.t.Helper()
	return [3]int{h.get(as, "/api/human-chat").Code, h.get(as, "/api/human-chat/thread?post="+h.open.ID).Code,
		h.answer(as, map[string]any{"thread": h.open.ID, "question": h.open.ID, "body": "from afar"}).Code}
}

const humanChatTold = "can be answered from your other machines"

func (h *humanChatFlow) tell() {
	h.t.Helper()
	require.NoError(h.t, chat.TellOfPeerHumanChatForTest())
}

func (h *humanChatFlow) setOff(off bool) {
	h.t.Helper()
	rec := flowtest.FedHuman(h.t, h.fh.F, "POST", "/v1/federation/peers/human-chat", map[string]any{"instance": "bob", "off": off})
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
}

// Full trust opens it for the operator over there once this one was told, and the switch shuts it
// in spite of the trust. No agent over there ever gets in.
func TestPeerHumanChat_WhoMay(t *testing.T) {
	h := newHumanChatFlow(t)
	shut, all := [3]int{403, 403, 403}, [3]int{200, 200, 200}
	assert.Equal(t, shut, h.codes(h.operator), "a link alone gives nothing")
	h.tell()
	assert.Empty(t, messagesAbout(t, humanChatTold), "and nobody is told without full trust")

	h.trust(db.FederationTrustUnrestricted)
	assert.Equal(t, shut, h.codes(h.operator), "full trust, and not told yet")
	h.tell()
	h.tell()
	told := messagesAbout(t, humanChatTold)
	require.Len(t, told, 1, "once")
	assert.Contains(t, told[0], "- bob")
	assert.Contains(t, told[0], "tclaude federation human-chat bob off")
	assert.Equal(t, shut, h.codes(h.agent), "never an agent there")
	assert.Equal(t, all, h.codes(h.operator))

	h.setOff(true)
	assert.Equal(t, shut, h.codes(h.operator), "shut, with full trust")
	h.setOff(false)
	assert.Equal(t, http.StatusOK, h.get(h.operator, "/api/human-chat").Code)
	h.trust(db.FederationTrustRestricted)
	assert.Equal(t, shut, h.codes(h.operator), "the trust is gone")
	h.trust(db.FederationTrustUnrestricted)
	assert.Equal(t, shut, h.codes(h.operator), "and back: told anew")
	h.tell()
	assert.Len(t, messagesAbout(t, humanChatTold), 2)
	assert.Equal(t, http.StatusOK, h.get(h.operator, "/api/human-chat").Code)
	flowtest.SetChatMachines(t, false, true)
	assert.Equal(t, shut, h.codes(h.operator), "the chat is off")
}

// Each right does what its name says and no more. For a group it covers the group's channels, and
// the direct messages take the right for the whole machine.
func TestPeerHumanChat_TheTwoRights(t *testing.T) {
	h := newHumanChatFlow(t)
	h.grant(agentd.PermHumanInboxRead, "")
	h.grant(agentd.PermHumanInboxAnswer, "")
	assert.Equal(t, [3]int{403, 403, 403}, h.codes(h.operator), "the inbox is something else")
	h.grant(agentd.PermHumanChatAnswer, "group=web")
	assert.Equal(t, [3]int{403, 403, 404}, h.codes(h.operator), "answering brings no reading")
	h.grant(agentd.PermHumanChatRead, "group=web")
	assert.Equal(t, [3]int{403, 403, 403}, h.codes(h.agent), "never an agent there")

	got := h.list("")
	assert.Equal(t, []string{h.open.ID, h.secret.ID}, threadsOf(got.Questions), "private ones too, and no direct message")
	assert.True(t, got.Questions[1].Channel.Private)
	assert.Equal(t, []string{h.done.ID}, threadsOf(got.Confirm))
	assert.True(t, got.Questions[0].Answerable)
	for why, id := range map[string]string{"a direct message": h.direct.ID, "it waits for somebody else": h.carls.ID, "none": "po_000000000000", "no id": "x"} {
		assert.Equal(t, http.StatusNotFound, h.get(h.operator, "/api/human-chat/thread?post="+id).Code, why)
		assert.Equal(t, http.StatusNotFound, h.answer(h.operator, map[string]any{"thread": id, "question": id, "body": "hi"}).Code, why)
	}
	h.setOff(true)
	assert.Equal(t, [3]int{403, 403, 403}, h.codes(h.operator), "shut, whatever is given")
	h.setOff(false)

	h.grant(agentd.PermHumanChatRead, "")
	got = h.list("")
	assert.Equal(t, []string{h.open.ID, h.secret.ID, h.direct.ID}, threadsOf(got.Questions))
	assert.False(t, got.Questions[2].Answerable, "that right is for the group alone")
	assert.Equal(t, http.StatusOK, h.get(h.operator, "/api/human-chat/thread?post="+h.direct.ID).Code)
	assert.Equal(t, http.StatusForbidden, h.answer(h.operator, map[string]any{"thread": h.direct.ID, "question": h.direct.ID, "body": "go"}).Code)
}

// An answer is the operator's, says from which machine it came, and can be read for a while after.
func TestPeerHumanChat_Answers(t *testing.T) {
	h := newHumanChatFlow(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	got := h.list("")
	require.Len(t, got.Confirm, 1)
	seen, proposal := got.Confirm[0].Version, got.Confirm[0].Proposal["id"]

	for why, body := range map[string]map[string]any{
		"nothing": {}, "two at once": {"confirm": true, "seen": seen, "not_yet": true}, "no version": {"confirm": true}, "a pick and not yet": {"pick": []int{1}, "not_yet": true}} {
		body["thread"], body["question"] = h.done.ID, proposal
		assert.Equal(t, http.StatusBadRequest, h.answer(h.operator, body).Code, why)
	}
	rec := h.answer(h.operator, map[string]any{"thread": h.open.ID, "question": h.open.ID, "body": "blue, please", "key": "k"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"created":true`)
	rec = h.answer(h.operator, map[string]any{"thread": h.open.ID, "question": h.open.ID, "body": "blue, please", "key": "k"})
	assert.Contains(t, rec.Body.String(), `"created":false`, "the same key answers once")
	assert.NotContains(t, threadsOf(h.list("").Questions), h.open.ID)
	page := h.get(h.operator, "/api/human-chat/thread?post="+h.open.ID)
	require.Equal(t, http.StatusOK, page.Code, "it was in the list until now")
	assert.Contains(t, page.Body.String(), `"author_name":"operator, from bob"`)
	assert.Contains(t, page.Body.String(), `"from_machine":"bob"`)
	for _, path := range []string{"/thread?post=" + h.open.ID, "/history?channel=plans&q=please"} {
		over := h.get(h.agent, "/v1/groups/"+h.id+"/chat"+path)
		require.Equal(t, http.StatusOK, over.Code, over.Body.String())
		assert.Contains(t, over.Body.String(), "please", path)
		assert.NotContains(t, over.Body.String(), "from bob", "what a machine is called here is nothing for another one: "+path)
		assert.NotContains(t, over.Body.String(), "from_machine", path)
	}
	chat.ForgetHumanChatShownForTest()
	rec = h.answer(h.operator, map[string]any{"thread": h.open.ID, "question": h.open.ID, "body": "blue, please", "key": "k"})
	assert.Contains(t, rec.Body.String(), `"created":false`, "also after a restart")
	assert.Equal(t, http.StatusNotFound, h.answer(h.operator, map[string]any{"thread": h.open.ID, "question": h.open.ID, "body": "green", "key": "l"}).Code)

	// Something was said after it was read.
	_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: h.done.ID, Author: h.carl, AuthorName: "carl", Body: "wait, not the door"})
	require.NoError(t, err)
	confirm := map[string]any{"thread": h.done.ID, "question": proposal, "confirm": true, "seen": seen}
	assert.Equal(t, http.StatusConflict, h.answer(h.operator, confirm).Code)
	got = h.list("?part=confirm")
	require.Len(t, got.Confirm, 1, "it still waits")
	confirm["seen"] = got.Confirm[0].Version
	rec = h.answer(h.operator, confirm)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"done":true`)
	assert.Equal(t, http.StatusConflict, h.answer(h.operator, map[string]any{"thread": h.done.ID, "question": proposal, "not_yet": true}).Code, "it is settled")

	// Another question than the one that was read.
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: h.hush.ID, ReplyTo: h.secret.ID, Author: h.carl, AuthorName: "carl", Body: "and drop the database?", WaitsFor: db.ChatOperator})
	require.NoError(t, err)
	assert.Equal(t, http.StatusConflict, h.answer(h.operator, map[string]any{"thread": h.secret.ID, "question": h.secret.ID, "body": "yes"}).Code)
	h.secret = h.newestAnswer()

	rec = h.answer(h.operator, map[string]any{"thread": h.direct.ID, "question": h.direct.ID, "body": "go home"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	long := strings.Repeat("word ", 7000)
	rec = h.answer(h.operator, map[string]any{"thread": h.secret.RootID, "question": h.secret.ID, "body": long})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.GreaterOrEqual(t, agentd.PeerViewBodyLimitForTest("/api/human-chat/answer"), len(long), "it gets here whole")

	// Carl is told so, of an answer in a channel and in the direct messages, and reads it so.
	const carl = "chat-peer-carl"
	told := map[string]string{}
	for _, m := range flowtest.InboxOf(t, carl) {
		text := agentd.MessageNudgeTextForTest(m.ID)
		for _, words := range []string{"blue", "Confirmed.", "go home"} {
			if strings.Contains(text, words) {
				told[words] = text
			}
		}
	}
	for _, words := range []string{"blue", "Confirmed.", "go home"} {
		assert.Contains(t, told[words], "the human operator, from bob", words)
	}
	read := testharness.Serve(h.fh.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/chat/threads?post="+h.open.ID, nil), carl))
	assert.Contains(t, read.Body.String(), `"author_name":"operator, from bob"`)
}

// A question there is dismissed from here, also after an answer in words, and the thread says who
// did and whether an explanation follows.
func TestPeerHumanChat_Dismisses(t *testing.T) {
	h := newHumanChatFlow(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	q, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, Author: h.carl, AuthorName: "carl", Body: "Which colour?", WaitsFor: db.ChatOperator,
		Choices: &db.ChatChoices{Options: []db.ChatOption{{Label: "Blue"}, {Label: "Green"}}}})
	require.NoError(t, err)
	require.Contains(t, threadsOf(h.list("").Questions), q.ID)
	page := func() string { return h.get(h.operator, "/api/human-chat/thread?post="+q.ID).Body.String() }
	assert.Contains(t, page(), `"can_dismiss":true`)
	say := func(body map[string]any) int {
		body["thread"], body["question"] = q.ID, q.ID
		return h.answer(h.operator, body).Code
	}
	assert.Equal(t, http.StatusBadRequest, say(map[string]any{"explain": true}))
	assert.Equal(t, http.StatusBadRequest, say(map[string]any{"dismiss": true, "pick": []int{1}}))
	require.Equal(t, http.StatusOK, say(map[string]any{"body": "Neither."}))
	assert.Contains(t, page(), `"can_dismiss":true`)
	require.Equal(t, http.StatusOK, say(map[string]any{"dismiss": true, "explain": true, "key": "d"}))
	require.Equal(t, http.StatusOK, say(map[string]any{"dismiss": true, "explain": true, "key": "d"}), "sent twice")
	assert.Equal(t, http.StatusConflict, say(map[string]any{"dismiss": true, "key": "e"}), "it is ended")
	assert.Contains(t, page(), `"how":"will_explain"`)
	assert.Contains(t, page(), "dismissed the question and will explain what to do instead. No option was chosen.")
	assert.NotContains(t, page(), `"can_dismiss":true`)
	chat.ForgetHumanChatShownForTest()
	require.Equal(t, http.StatusOK, say(map[string]any{"body": "Paint it red."}), "the explanation, however long it takes")
	chat.ForgetHumanChatShownForTest()
	assert.Equal(t, http.StatusNotFound, say(map[string]any{"body": "Or not."}))
}

// What a thread points at is not opened with it.
func TestPeerHumanChat_NothingButTheThread(t *testing.T) {
	h := newHumanChatFlow(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, Author: h.carl, AuthorName: "carl", Body: "see #hush and " + strings.Repeat("é", 2000),
		WaitsFor: db.ChatOperator, Links: []db.ChatLink{{Text: "#hush", Channel: h.hush.ID}}})
	require.NoError(t, err)
	rec := h.get(h.operator, "/api/human-chat/thread?post="+p.ID)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "see #hush")
	assert.NotContains(t, rec.Body.String(), h.hush.ID)
	for _, row := range h.list("").Questions {
		if row.Thread == p.ID {
			assert.Less(t, len([]rune(row.First["body"].(string))), 1100, "a row has the beginning")
		}
	}
}

// A long list comes in parts, and one that got shorter meanwhile begins again.
func TestPeerHumanChat_Parts(t *testing.T) {
	h := newHumanChatFlow(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	for range 60 {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, Author: h.carl, AuthorName: "carl", Body: "and this?", WaitsFor: db.ChatOperator})
		require.NoError(t, err)
	}
	first := h.list("")
	require.Len(t, first.Questions, 50)
	require.NotEmpty(t, first.Next)
	assert.Equal(t, 63, first.Total)
	rest := h.list("?part=questions&after=" + first.Next)
	assert.Len(t, rest.Questions, 13)
	assert.Empty(t, rest.Next)
	assert.Equal(t, 63, rest.Total)
	assert.Empty(t, rest.Confirm)
	assert.NotContains(t, threadsOf(first.Questions), rest.Questions[0].Thread)
	_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: first.Questions[49].Thread, Author: h.carl, AuthorName: "carl", Body: "or that?", WaitsFor: db.ChatOperator})
	require.NoError(t, err)
	again := h.list("?part=questions&after=" + first.Next)
	assert.Len(t, again.Questions, 50, "it is the last one now, so from the start")
	assert.Equal(t, http.StatusBadRequest, h.get(h.operator, "/api/human-chat?after=x").Code)
}

// An answer is an answer and no more, also with full trust: it begins nothing, lets nobody in,
// starts nobody, and is held to what a machine may do here in a minute.
func TestPeerHumanChat_OnlyAnAnswer(t *testing.T) {
	h := newHumanChatFlow(t)
	starts := flowtest.RecordSpawnArgs(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	for why, body := range map[string]map[string]any{
		"a new thread": {"channel": "ch:web/plans", "body": "hello"}, "a new direct message": {"channel": "dm:carl", "body": "hello"},
		"a question": {"thread": h.open.ID, "question": h.open.ID, "body": "and you?", "ask": "carl"}, "a post done at once": {"thread": h.open.ID, "question": h.open.ID, "body": "so", "done": true}} {
		assert.Equal(t, http.StatusBadRequest, h.answer(h.operator, body).Code, why)
	}
	assert.Equal(t, http.StatusNotFound, h.answer(h.operator, map[string]any{"question": h.open.ID, "body": "hello"}).Code, "no thread")

	dora, err := db.AgentIDForConv("chat-peer-dora")
	require.NoError(t, err)
	rec := h.answer(h.operator, map[string]any{"thread": h.secret.ID, "question": h.secret.ID, "body": "@dora knows, and @carl"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	in, err := db.IsChatMember(h.hush.ID, dora)
	require.NoError(t, err)
	assert.False(t, in, "naming invites nobody")
	invites, err := db.Open()
	require.NoError(t, err)
	var n int
	require.NoError(t, invites.QueryRow(`SELECT COUNT(*) FROM chat_invitations`).Scan(&n))
	assert.Zero(t, n)
	assert.Empty(t, flowtest.InboxOf(t, "chat-peer-dora"), "she hears nothing of it")
	assert.Empty(t, append(starts.News, starts.Resumes...), "nobody was started")

	for i := range 30 {
		h.member(fmt.Sprintf("m%d", i))
	}
	all := map[string]any{"thread": h.open.ID, "question": h.open.ID, "body": "@channel blue"}
	rec = h.answer(h.operator, all)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "too_many_wakes")
	assert.Contains(t, threadsOf(h.list("").Questions), h.open.ID, "nothing was stored")
	last := 0
	for range 20 {
		last = h.answer(h.operator, map[string]any{"thread": h.open.ID}).Code
	}
	assert.Equal(t, http.StatusTooManyRequests, last)
}

// An answer in the direct messages wakes one agent, and counts as one.
func TestPeerHumanChat_DirectCountsOnce(t *testing.T) {
	h := newHumanChatFlow(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	for i := range 18 {
		rec := h.answer(h.operator, map[string]any{"thread": h.direct.ID, "question": h.direct.ID, "body": fmt.Sprintf("go home %d", i)})
		require.Equal(t, http.StatusOK, rec.Code, "%d: %s", i, rec.Body.String())
		for _, m := range flowtest.InboxOf(t, "chat-peer-carl") { // his mailbox holds ten
			require.NoError(t, db.MarkAgentMessageRead(m.ID))
		}
	}
}

// Whom an answer names on another machine counts with those that it wakes here.
func TestPeerHumanChat_NamesElsewhereCount(t *testing.T) {
	h := newHumanChatFlow(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	var names []string
	for i := range 29 {
		names = append(names, fmt.Sprintf("@m%d", i))
		h.member(names[i][1:])
	}
	rec := h.send(h.agent, map[string]any{"thread": h.open.ID, "body": "me too"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	answer := func(words ...string) *httptest.ResponseRecorder {
		return h.answer(h.operator, map[string]any{"thread": h.open.ID, "question": h.open.ID, "body": "blue, " + strings.Join(words, " ")})
	}
	// Carl, who asked, is woken as well.
	assert.NotContains(t, answer(names...).Body.String(), "too_many_wakes", "30 here")
	assert.Contains(t, answer(append(names, "@ann@bob")...).Body.String(), "too_many_wakes", "and one there")
	rec = answer(names[:5]...)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The number alone says nothing of the posts, shows no thread, and is not sent again unchanged.
func TestPeerHumanChat_TheNumber(t *testing.T) {
	h := newHumanChatFlow(t)
	h.trust(db.FederationTrustUnrestricted)
	h.tell()
	rec := h.get(h.operator, "/api/human-chat?count=1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"questions_total":3`)
	assert.Contains(t, rec.Body.String(), `"confirm_total":1`)
	assert.NotContains(t, rec.Body.String(), h.open.ID)
	again := httptest.NewRequest(http.MethodGet, "http://peer/api/human-chat?count=1", nil)
	again.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	assert.Equal(t, http.StatusNotModified, testharness.Serve(h.operator, again).Code)
	_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: h.open.ID, Author: db.ChatOperator, AuthorName: db.ChatOperator, Body: "blue"})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, testharness.Serve(h.operator, again).Code)
	assert.Equal(t, http.StatusNotFound, h.get(h.operator, "/api/human-chat/thread?post="+h.open.ID).Code, "counted, never shown")
}
