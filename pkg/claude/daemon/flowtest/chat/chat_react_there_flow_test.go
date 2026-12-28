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

// Scenario: Ann and the operator here react to a post of Bob's on the laptop. Both sides see who
// did, each takes back only their own, nobody is woken, and Bob is told with his next notice.
func TestChatReactThere_BothSidesSeeIt(t *testing.T) {
	h := newChatTwoMachines(t)
	const plans = "ch:web/plans@laptop"
	h.onLaptop(func() { h.MustPost(chatBobThere, "ch:web/plans", "it is up") })
	page, _ := h.page(flowtest.ChatAnn, "/v1/chat/history?channel="+plans)
	id := page.Posts[0]["id"].(string)

	assert.Equal(t, "👀 you, says laptop", h.Reacted(h.TryReact(flowtest.ChatAnn, id, "eyes")).Shown())
	got := h.Reacted(h.TryReact("", id, "👀"))
	assert.Equal(t, id, got.ID)
	assert.Equal(t, "👀 ann, says laptop you, says laptop", got.Shown())
	assert.Equal(t, "peer:"+h.desktopID, got.Reactions[0].Who[1].ID, "the page knows the operator's own by it")
	assert.Equal(t, got.Version, h.Reacted(h.TryReact("", id, "👀")).Version, "twice is once")

	bare := strings.TrimSuffix(id, "@laptop")
	h.onLaptop(func() {
		posts, _ := h.Changes("ch:web/plans", 0)
		assert.Equal(t, "👀 ann@desktop operator@desktop", posts[0].Shown())
		assert.Empty(t, flowtest.InboxOf(t, chatBobThere))
		h.Reacted(h.TryReact("", bare, "👀"))
		out, errs, rc := h.Cli(chatBobThere, "status")
		require.Zero(t, rc, errs)
		assert.Contains(t, out, "ann@desktop")
		assert.Contains(t, out, "operator@desktop")
	})
	assert.Equal(t, "👀 ann, says laptop operator@laptop", h.Reacted(h.TryUnreact("", id, "👀")).Shown())

	out, errs, rc := h.Cli(flowtest.ChatAnn, "react", id, "👀", "--remove")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "👀 of yours is not on #1 ("+id+")")
	assert.Contains(t, out, "operator@laptop")

	h.Refused(h.TryReact(flowtest.ChatAnn, id, "no emoji"), http.StatusBadRequest, "invalid_arg")
	h.Refused(h.TryReact(flowtest.ChatEve, id, "👀"), http.StatusNotFound, "not_found")
	h.Refused(h.TryReact(flowtest.ChatAnn, "po_000000000000@laptop", "👀"), http.StatusNotFound, "not_found")
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermChatPost, "deny", "test"))
	h.Refused(h.TryReact(flowtest.ChatAnn, id, "👀"), http.StatusForbidden, "auth")
}

// What a machine can react to and how much.
func TestChatReactThere_ItsLimits(t *testing.T) {
	h := newPeerChatFlow(t)
	machine := h.fh.Peer.Id.ID()
	first := h.post(h.plans, "", "the plan")
	try := func(as http.Handler, body map[string]any) *httptest.ResponseRecorder {
		return testharness.Serve(as, testharness.JSONRequest(t, http.MethodPost, "/v1/groups/"+h.id+"/chat/reactions", body))
	}
	limited := func(rec *httptest.ResponseRecorder, code string) {
		t.Helper()
		assert.Contains(t, rec.Body.String(), `"`+code+`"`)
	}
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	other, err := db.ChatMainChannel(h.fh.F.HaveGroup("other").ID)
	require.NoError(t, err)
	for _, c := range []*db.ChatChannel{hush, other} {
		assert.Equal(t, http.StatusNotFound, try(h.agent, map[string]any{"post": h.post(c, "", "not theirs").ID, "emoji": "👀"}).Code)
	}
	limited(try(h.agent, map[string]any{"post": "1", "emoji": "👀"}), "invalid_arg")

	chat.ResetChatPeerLimitsForTest()
	for i := range db.ChatReactionPeopleMax {
		_, err := db.SetChatReaction(first.ID, db.ChatElsewhere{Machine: machine, Agent: fmt.Sprintf("agt_n%02d", i)}.String(), "n", "👀", true)
		require.NoError(t, err)
	}
	limited(try(h.agent, map[string]any{"post": first.ID, "emoji": "👀"}), "reaction_limit")
	limited(try(h.operator, map[string]any{"post": first.ID, "emoji": "👀"}), "reaction_limit")
	among := agentd.PeerAgentViewHandlerForTest(machine, "agt_n03", "n", h.id)
	assert.Equal(t, http.StatusOK, try(among, map[string]any{"post": first.ID, "emoji": "✅"}).Code, "one who is among them goes on")
	assert.Equal(t, http.StatusOK, try(among, map[string]any{"post": first.ID, "emoji": "👀", "remove": true}).Code)
	_, err = db.SetChatReaction(first.ID, db.ChatOperator, db.ChatOperator, "👀", true)
	assert.NoError(t, err, "it is that machine's limit")

	busy := h.post(h.plans, "", "a post with many")
	for i, symbol := range []string{"👍", "🎉", "🚀", "🔥", "💡", "🐛", "🍕", "🎯", "🧪", "🌈"} {
		_, err := db.SetChatReaction(busy.ID, db.ChatElsewhere{Machine: machine, Agent: fmt.Sprintf("agt_n%02d", i)}.String(), "n", symbol, true)
		require.NoError(t, err)
	}
	limited(try(h.agent, map[string]any{"post": busy.ID, "emoji": "👀"}), "reaction_limit")
	assert.Equal(t, http.StatusOK, try(h.agent, map[string]any{"post": busy.ID, "emoji": "👍"}).Code, "one that is there")
	_, err = db.SetChatReaction(busy.ID, db.ChatOperator, db.ChatOperator, "👀", true)
	assert.NoError(t, err)

	chat.ResetChatPeerLimitsForTest()
	t.Cleanup(agentd.HoldPerMinuteForTest())
	var rec *httptest.ResponseRecorder
	for range 21 {
		rec = try(among, map[string]any{"post": first.ID, "emoji": "✅"})
	}
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	limited(rec, "machine_limited")
	assert.Equal(t, http.StatusTooManyRequests, h.send(h.agent, map[string]any{"channel": "plans", "body": "x"}).Code, "posts and reactions count together")

	chat.ResetChatPeerLimitsForTest()
	chat.SpendChatPeerReactionsForTest(machine, 1000)
	rec = try(among, map[string]any{"post": first.ID, "emoji": "✅"})
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, http.StatusOK, try(among, map[string]any{"post": first.ID, "emoji": "✅", "remove": true}).Code, "what is there they can take back")
	var said map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &said))
	assert.Contains(t, said["error"], "1000 times")
	assert.Equal(t, http.StatusOK, h.send(h.agent, map[string]any{"channel": "plans", "body": "x"}).Code)
}
