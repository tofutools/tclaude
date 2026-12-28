package chat_test

import (
	"encoding/json"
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
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type chatThereList struct {
	There []map[string]any `json:"there"`
	More  int              `json:"there_more"`
	Next  string           `json:"there_next"`
}

func (l chatThereList) posts() []string {
	out := []string{}
	for _, one := range l.There {
		out = append(out, one["post"].(string))
	}
	return out
}

func (h *chatThereFlow) operatorAsks(method, path string, body any) *httptest.ResponseRecorder {
	return testharness.Serve(h.fh.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(h.t, method, path, body)))
}

func (h *chatThereFlow) waiting(query string) (out chatThereList) {
	h.t.Helper()
	rec := h.operatorAsks(http.MethodGet, "/v1/chat/waiting"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *chatThereFlow) question(id, body string) {
	h.has(id, body, map[string]any{"question": map[string]any{"to": map[string]any{"id": "operator", "name": "operator"}}})
	h.waitsFor("")
}

// waitsFor has the thread wait for an agent of this machine, or for the operator.
func (h *chatThereFlow) waitsFor(agent string) {
	id := db.ChatElsewhere{Machine: agentd.FederationInstanceIDForTest(), Agent: agent}.String()
	h.has(thereRoot, "the first post", map[string]any{"state": map[string]any{"thread": thereRoot, "waits_for": map[string]any{"id": id, "name": "x"}}})
}

// Scenario: Ann on Bob's machine asks the operator here, names them, and answers in their thread.
// It is in Waiting for you without that machine being asked, with the texts once it is, and each
// goes when it needs nothing more.
func TestChatWaitingThere_ListedAndGone(t *testing.T) {
	h := newChatThereFlow(t)
	h.question("po_000000000002", "blue or red?")
	h.has("po_000000000003", "@operator look", nil)
	h.question("po_000000000004", "and when?")
	h.has("po_000000000005", "done", nil)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000002", "asked", false).Status)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000003", "named", false).Status)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000004", "asked", false).Status)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000005", "thread", false).Status)
	all := []string{"po_000000000004@bob", "po_000000000002@bob", "po_000000000005@bob", "po_000000000003@bob"}

	list := h.waiting("")
	require.Equal(t, all, list.posts(), "questions first, then the newest")
	assert.Empty(t, h.asked, "no machine is asked for the list alone")
	first := list.There[0]
	assert.NotContains(t, first, "body")
	assert.NotContains(t, first, "problem")
	assert.Equal(t, "asked", first["why"])
	assert.Equal(t, thereChannel+"@bob", first["channel_id"])
	assert.Equal(t, thereRoot+"@bob", first["thread"])
	assert.Equal(t, "/chat/elsewhere/"+thereRoot+"~"+thereChannel+"@bob", first["link"])

	list = h.waiting("?machines=only")
	require.Equal(t, all, list.posts())
	assert.Equal(t, "and when?", list.There[0]["body"])
	assert.Equal(t, "ann@bob", list.There[0]["author_name"])
	assert.Equal(t, "ch:counterslop/plans@bob", list.There[0]["channel"])
	asked := len(h.asked)
	assert.Equal(t, "and when?", h.waiting("").There[0]["body"], "kept for a moment")
	assert.Len(t, h.asked, asked)
	h.exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = 'out'`)
	assert.Empty(t, h.waiting("").There)
	h.exec(`UPDATE federation_group_links SET local_state = 'active' WHERE direction = 'out'`)
	assert.NotContains(t, h.waiting("").There[0], "body", "the text went with the link")

	rec := h.operatorAsks(http.MethodPost, "/v1/chat/read", map[string]any{"posts": all})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, all[:2], h.waiting("").posts(), "a question that was seen still waits")
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000004", "asked", true).Status)
	assert.Equal(t, all[1:2], h.waiting("").posts(), "their machine says that it is settled")
	rec = h.operatorAsks(http.MethodPost, "/v1/chat/posts", map[string]any{"thread": thereRoot + "@bob", "body": "red"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, h.waiting("").posts(), "answered from here")
}

// A question that is over by what its machine says goes when it is read, and one of a machine that
// is silent can be dropped by hand. With the link gone, nothing of it is told.
func TestChatWaitingThere_OverSilentAndClosed(t *testing.T) {
	h := newChatThereFlow(t)
	h.has("po_000000000002", "never mind", map[string]any{"question": map[string]any{"ended": map[string]any{}}})
	h.question("po_000000000003", "still there?")
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000002", "asked", false).Status)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000003", "asked", false).Status)
	assert.Equal(t, []string{"po_000000000003@bob"}, h.waiting("?machines=1").posts())

	// Their thread waits for somebody else by now.
	h.question("po_000000000004", "or you?")
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000004", "asked", false).Status)
	h.waitsFor(h.id)
	assert.Equal(t, []string{"po_000000000003@bob"}, h.waiting("?machines=1").posts(), "the one that was just read is not asked for again")
	h.waitsFor("")

	chat.ResetChatTheresForTest()
	h.silent = true
	one := h.waiting("?machines=1").There[0]
	assert.Equal(t, "peer_unreachable", one["code"])
	assert.Equal(t, "bob doesn't answer", one["problem"])

	h.exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = 'out'`)
	assert.Empty(t, h.waiting("").There)
	h.exec(`UPDATE federation_group_links SET local_state = 'active' WHERE direction = 'out'`)
	require.Len(t, h.waiting("").There, 1)

	drop := map[string]any{"post": "po_000000000003@bob"}
	agent := testharness.Serve(h.fh.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/chat/waiting/drop", drop), h.carl))
	assert.Equal(t, http.StatusForbidden, agent.Code)
	rec := testharness.Serve(h.fh.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/chat/waiting?machines=1", nil), h.carl))
	assert.NotContains(t, rec.Body.String(), "there", "an agent hears nothing of the operator's")
	require.Equal(t, http.StatusOK, h.operatorAsks(http.MethodPost, "/v1/chat/waiting/drop", drop).Code)
	assert.Empty(t, h.waiting("").There)
}

// However many a machine tells of, the list comes in pages, and one request reads 20 of them.
func TestChatWaitingThere_ManyComeInPages(t *testing.T) {
	h := newChatThereFlow(t)
	bob := h.fh.Peer.Id.ID()
	add := func(i int, why string) {
		_, err := db.AddChatNoticeThere(db.ChatNoticeThere{Peer: bob, Group: flowtest.LinkRemoteGroup, Channel: thereChannel, Thread: thereRoot, Post: fmt.Sprintf("po_%012x", i), Participant: db.ChatOperator, Why: why, CreatedAt: time.Now()},
			"", fmt.Sprint("env_", i), time.Now().Add(time.Hour))
		require.NoError(t, err)
	}
	add(1000, "asked")
	for i := range 249 {
		if i < 235 {
			h.has(fmt.Sprintf("po_%012x", 1001+i), strings.Repeat("é", 5000), nil)
		}
		add(1001+i, "named")
	}
	list := h.waiting("?machines=1")
	require.Len(t, list.There, 50)
	assert.Equal(t, 150, list.More, "200 of a machine are kept")
	assert.Equal(t, "asked", list.There[0]["why"], "a question is not pushed out")
	assert.Len(t, h.asked, 20)
	h.waiting("?machines=1")
	assert.Len(t, h.asked, 40, "what the machine did not give is not in the way of the next ones")
	last := h.waiting("").There[49]
	assert.NotContains(t, last, "body", "not its turn yet")
	h.waiting("?machines=1")
	last = h.waiting("").There[49]
	assert.Len(t, []rune(last["body"].(string)), 4000)
	assert.EqualValues(t, 1000, last["left_out"])
	seen := map[string]bool{}
	for page := list; ; page = h.waiting("?there_after=" + page.Next) {
		for _, p := range page.posts() {
			assert.False(t, seen[p], p)
			seen[p] = true
		}
		if page.More == 0 {
			break
		}
		require.NotEmpty(t, page.Next)
	}
	assert.Len(t, seen, 200)
	assert.Equal(t, http.StatusBadRequest, h.operatorAsks(http.MethodGet, "/v1/chat/waiting?there_after=x", nil).Code)
}

// Scenario: the operator's phone hears of a post on another machine after a moment, without its
// text, and not of one that was seen by then or needs nothing more.
func TestChatWaitingThere_Push(t *testing.T) {
	h := newChatThereFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.fh.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	pushed := func() (titles []string, last flowtest.FakePush) {
		p.Advance(2 * time.Minute)
		agentd.DrainPushForTest()
		agentd.WaitForBackgroundForTest()
		agentd.DrainPushForTest()
		for _, one := range p.Svc.Pushes() {
			titles, last = append(titles, one.Payload.Title), one
		}
		return titles, last
	}
	h.question("po_000000000002", "the secret plan?")
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000002", "asked", false).Status)
	agentd.DrainPushForTest()
	agentd.WaitForBackgroundForTest()
	assert.Empty(t, p.Svc.Pushes(), "an open page has a moment to show it")
	titles, last := pushed()
	require.Equal(t, []string{"tclaude: ann@bob asks you"}, titles)
	assert.Equal(t, "ch:counterslop/plans@bob", last.Payload.Body)
	assert.Equal(t, "/chat/elsewhere/"+thereRoot+"~"+thereChannel+"@bob", last.Payload.URL)

	h.has("po_000000000003", "look", nil)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000003", "named", false).Status)
	require.Equal(t, http.StatusOK, h.operatorAsks(http.MethodPost, "/v1/chat/read", map[string]any{"posts": []string{"po_000000000003@bob"}}).Code)
	h.has("po_000000000004", "", map[string]any{"deleted_at": "2026-12-27T10:00:00Z"})
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000004", "named", false).Status)
	titles, _ = pushed()
	assert.Empty(t, titles)

	h.silent = true
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000005", "thread", false).Status)
	titles, _ = pushed()
	assert.Equal(t, []string{"tclaude: somebody on bob answered in your thread"}, titles)
}

// The number on the Chat tab counts them, by channel too.
func TestChatWaitingThere_TheNumber(t *testing.T) {
	h := newChatThereFlow(t)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000002", "asked", false).Status)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000003", "named", false).Status)
	var snapshot struct {
		Chat struct {
			ForYou int            `json:"for_you"`
			There  map[string]int `json:"there"`
		} `json:"chat"`
	}
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &snapshot))
	assert.Equal(t, 2, snapshot.Chat.ForYou)
	assert.Equal(t, map[string]int{thereChannel + "@bob": 2}, snapshot.Chat.There)
	assert.Empty(t, h.asked)
}
