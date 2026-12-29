package chat_test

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
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

func lastMailID(t *testing.T, conv string) (id int64) {
	t.Helper()
	d, err := db.Open()
	require.NoError(t, err)
	require.NoError(t, d.QueryRow(`SELECT MAX(id) FROM agent_messages WHERE to_agent = ?`, flowtest.ChatAgentID(t, conv)).Scan(&id))
	return id
}

// Scenario: Ann, Bob and Cat are in a thread. Who answers one post tells its author alone, unless
// the text or --all says it otherwise; and all see which post it was.
func TestChatReplyTo_WhomItTells(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "which plan?"})
	bobs, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "plan B; [really] “now”"})
	h.Wakes(flowtest.ChatCat, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "hm"})
	mine, _ := h.Wakes("", "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "@silent from me"})
	all := map[string]string{"ann": "thread", "bob": "thread"}
	for _, one := range []struct {
		to, body string
		more     map[string]any
		want     map[string]string
	}{
		{bobs.ID, "why?", nil, map[string]string{"bob": "thread"}},
		{root.ID, "I'd say so", nil, map[string]string{"ann": "thread"}},
		{bobs.ID, "why, @ann?", nil, map[string]string{"ann": "named", "bob": "thread"}},
		{bobs.ID, "why?", map[string]any{"ask": "ann"}, map[string]string{"ann": "asked", "bob": "thread"}},
		{bobs.ID, "@silent ok", nil, map[string]string{}},
		{bobs.ID, "@only @ann look", nil, map[string]string{"ann": "named"}},
		{bobs.ID, "why?", map[string]any{"only": false}, all},
		{mine.ID, "will do", nil, map[string]string{}},
	} {
		body := map[string]any{"reply_to": one.to, "only": true, "body": one.body}
		for k, v := range one.more {
			body[k] = v
		}
		_, before := h.Wakes(flowtest.ChatCat, "/v1/chat/wakes", body)
		_, why := h.Wakes(flowtest.ChatCat, "/v1/chat/posts", body)
		assert.Equal(t, one.want, why, one.body)
		assert.Equal(t, one.want, before, one.body)
	}
	// There is nobody to tell but oneself.
	_, why := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"reply_to": bobs.ID, "only": true, "body": "I mean A"})
	assert.Equal(t, map[string]string{"ann": "thread", "cat": "thread"}, why)
	_, why = h.Wakes("", "/v1/chat/posts", map[string]any{"reply_to": root.ID, "only": true, "body": "@channel stop"})
	assert.Len(t, why, 3)

	// The CLI does it by itself.
	out, errs, rc := h.Cli(flowtest.ChatCat, "reply", "--force", bobs.ID, "one more")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Here it wakes only bob.")
	assert.Contains(t, out, "--all does that")
	said := agentd.MessageNudgeTextForTest(lastMailID(t, flowtest.ChatBob))
	assert.Contains(t, said, "; in reply to #2 from you: “plan B really now”")
	assert.NotContains(t, said, "names you")
	out, _, _ = h.Cli(flowtest.ChatCat, "reply", "--force", "--all", bobs.ID, "all of you")
	assert.NotContains(t, out, "wakes only")
	out, _, _ = h.Cli(flowtest.ChatBob, "reply", "--force", fmt.Sprint(lastMailID(t, flowtest.ChatBob)), "all right")
	assert.Contains(t, out, "Here it wakes only cat.")
	out, _, _ = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--force", "--reply-to", bobs.ID, "to all")
	assert.NotContains(t, out, "wakes only")

	out, _, _ = h.Cli(flowtest.ChatAnn, "thread", root.ID, "-n", "50")
	assert.Contains(t, out, "↩ in reply to #2 "+bobs.ID+", bob: plan B; [really] “now”")
	h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/posts?post="+bobs.ID, nil)
	out, _, _ = h.Cli(flowtest.ChatAnn, "thread", root.ID, "-n", "50")
	assert.Contains(t, out, "bob: (deleted)")
	assert.NotContains(t, out, "plan B")
}

// Scenario: whoever waits for the answer is told of it, also when it is for another post.
func TestChatReplyTo_WhoWaits(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "which plan?", "ask": "cat"})
	bobs, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "B?"})
	reply := map[string]any{"reply_to": bobs.ID, "only": true, "body": "B"}
	_, why := h.Wakes(flowtest.ChatCat, "/v1/chat/posts", reply)
	assert.Equal(t, map[string]string{"ann": "thread", "bob": "thread"}, why)
	_, why = h.Wakes(flowtest.ChatCat, "/v1/chat/posts", reply)
	assert.Equal(t, map[string]string{"bob": "thread"}, why, "it has its answer")

	// A question that was ended and opened again waits as before.
	asked, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "and when?", "ask": "cat"})
	h.Wakes(flowtest.ChatCat, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "@silent elsewhere"})
	require.Equal(t, http.StatusOK, h.EndQuestion(flowtest.ChatAnn, asked.ID, map[string]any{"end": true}))
	_, why = h.Wakes(flowtest.ChatCat, "/v1/chat/posts", reply)
	assert.Equal(t, map[string]string{"bob": "thread"}, why, "nobody waits")
	require.Equal(t, http.StatusOK, h.EndQuestion(flowtest.ChatAnn, asked.ID, map[string]any{"end": false}))
	_, why = h.Wakes(flowtest.ChatCat, "/v1/chat/posts", reply)
	assert.Equal(t, map[string]string{"ann": "thread", "bob": "thread"}, why)
}

// Scenario: Ann's machine is too old to be told of posts here, so the others in the thread are told.
func TestChatReplyTo_AMachineThatIsNotTold(t *testing.T) {
	for _, takes := range []bool{false, true} {
		h := newChatNoticeFlow(t, takes)
		h.member("dan")
		root := h.there(map[string]any{"channel": "plans", "body": "shall we?"})
		h.here("chat-peer-dan", map[string]any{"thread": root, "body": "@silent hm"})
		answer := h.here(h.carl, map[string]any{"reply_to": root, "only": true, "body": "yes"})
		stored, err := db.GetChatPost(answer.ID)
		require.NoError(t, err)
		assert.Equal(t, takes, stored.Waking == "only")
	}
}

// Scenario: a post of another thread is refused, and nothing is stored. Somebody who has left leaves
// the thread to be told.
func TestChatReplyTo_NobodyAndElsewhere(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "one"})
	other, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "two"})
	assert.Equal(t, http.StatusBadRequest, h.SendCode(flowtest.ChatBob, map[string]any{"thread": root.ID, "reply_to": other.ID, "body": "no"}))
	assert.Equal(t, http.StatusNotFound, h.SendCode(flowtest.ChatBob, map[string]any{"thread": root.ID, "reply_to": "po_000000000000", "body": "no"}))
	bobs, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "bye"})
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`DELETE FROM agent_group_members WHERE agent_id = ?`, flowtest.ChatAgentID(t, flowtest.ChatBob))
	require.NoError(t, err)
	_, why := h.Wakes(flowtest.ChatCat, "/v1/chat/posts", map[string]any{"reply_to": bobs.ID, "only": true, "body": "who goes on?"})
	assert.Equal(t, map[string]string{"ann": "thread"}, why)
}

// Scenario: the same with a post on a linked machine, which is told that its author alone is.
func TestChatReplyTo_FromMachine(t *testing.T) {
	h := newChatTwoMachines(t)
	var root, bobs *db.ChatPost
	h.onLaptop(func() {
		var err error
		root, _, err = db.AddChatPost(db.NewChatPost{ChannelID: h.plans, Author: h.bob, AuthorName: "bob", Body: "the plan"})
		require.NoError(t, err)
		bobs, _, err = db.AddChatPost(db.NewChatPost{ChannelID: h.plans, ReplyTo: root.ID, Author: h.bob, AuthorName: "bob", Body: "shall we?"})
		require.NoError(t, err)
	})
	type seen struct {
		Waking    string `json:"waking"`
		InReplyTo *struct {
			ID         string `json:"id"`
			Line       string `json:"line"`
			AuthorName string `json:"author_name"`
		} `json:"in_reply_to"`
	}
	answer := func(text string) seen {
		t.Helper()
		_, errs, rc := h.Cli(flowtest.ChatAnn, "reply", "--force", bobs.ID+"@laptop", text)
		require.Zero(t, rc, errs)
		rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?post="+root.ID+"@laptop", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var page struct {
			Can     []string `json:"can"`
			Replies []seen   `json:"replies"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
		assert.Contains(t, page.Can, "reply")
		require.NotEmpty(t, page.Replies)
		return page.Replies[len(page.Replies)-1]
	}
	old := answer("yes")
	assert.Nil(t, old.InReplyTo, "an older tclaude there gets the answer without it")
	assert.Empty(t, old.Waking)

	raw, err := json.Marshal(proto.CatalogPayload{PeerViewAgents: true, ChatReplies: true})
	require.NoError(t, err)
	require.NoError(t, db.PutFederationCatalog(h.laptopID, string(raw), time.Now()))
	last := answer("yes, really")
	require.NotNil(t, last.InReplyTo)
	assert.Equal(t, bobs.ID+"@laptop", last.InReplyTo.ID)
	assert.Equal(t, "shall we?", last.InReplyTo.Line)
	assert.Equal(t, "bob@laptop", last.InReplyTo.AuthorName)
	assert.Equal(t, "only", last.Waking)
}
