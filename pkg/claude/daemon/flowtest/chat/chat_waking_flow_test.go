package chat_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: Ann and Bob are in a thread. Cat answers without waking them, or wakes only one. What
// the page asks before sending says the same.
func TestChatWaking_Thread(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "which plan?"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "plan B"})
	for body, want := range map[string]map[string]string{
		"thanks":                    {"ann": "thread", "bob": "thread"},
		"@silent thanks":            {},
		"@silent @ann well done":    {},
		"@only @ann your turn":      {"ann": "named"},
		"@ann what does @only do":   {"ann": "named", "bob": "thread"},
		"`@silent` is a new word":   {"ann": "thread", "bob": "thread"},
		"@only @nobody-here really": {},
	} {
		_, before := h.Wakes(flowtest.ChatCat, "/v1/chat/wakes", map[string]any{"thread": root.ID, "body": body})
		_, why := h.Wakes(flowtest.ChatCat, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": body})
		assert.Equal(t, want, why, body)
		assert.Equal(t, want, before, body)
	}
	out, _, rc := h.Cli(flowtest.ChatBob, "unread")
	assert.Zero(t, rc)
	assert.Contains(t, out, "7 new", "all of them are new for whoever was not woken")

	out, _, rc = h.Cli(flowtest.ChatCat, "message", "--thread", root.ID, "@silent bye")
	assert.Zero(t, rc)
	assert.Contains(t, out, "It wakes nobody")
	assert.NotContains(t, out, "@silent names nobody")
	out, _, _ = h.Cli(flowtest.ChatCat, "message", "--thread", root.ID, "@only @bob bye")
	assert.Contains(t, out, "Here it wakes only bob.")
}

// Scenario: words that contradict what else is in the post. Nothing is stored.
func TestChatWaking_Refused(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "which plan?"})
	for _, body := range []map[string]any{
		{"thread": root.ID, "body": "@only go on"},
		{"thread": root.ID, "body": "@silent why?", "ask": "ann"},
		{"thread": root.ID, "body": "@silent"},
		{"channel": "dm:ann", "body": "@only @ann psst"},
	} {
		assert.Equal(t, http.StatusBadRequest, h.SendCode(flowtest.ChatBob, body), "%v", body)
	}
	assert.Equal(t, http.StatusBadRequest, h.SendCode("", map[string]any{"thread": root.ID, "body": "@only @channel stop"}))
	_, errs, rc := h.Cli(flowtest.ChatBob, "message", "--thread", root.ID, "--dry-run", "@only go on")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "it names nobody")
	_, why := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "@only why?", "ask": "ann"})
	assert.Equal(t, map[string]string{"ann": "asked"}, why)
	posts, err := db.ListChatReplies(root.ID, db.ChatPostPage{Limit: 10})
	require.NoError(t, err)
	assert.Len(t, posts, 1)
}

// Scenario: a direct message with @silent, from the operator and from Bob. Ann is not told of them
// until something else wakes her, and then gets them along with it.
func TestChatWaking_DirectMessage(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.F.HaveAliveSession(flowtest.ChatAnn, "ann", "tclaude-spwn-ann", "/tmp")
	h.MustPost("", "dm:ann", "@silent for your next turn")
	h.MustPost(flowtest.ChatBob, "dm:ann", "@silent thanks")
	agentd.WaitForBackgroundForTest()
	agentd.FlushUndeliveredForTest(flowtest.ChatAnn)
	agentd.WaitForBackgroundForTest()
	inbox := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, inbox, 2)
	for _, m := range inbox {
		assert.True(t, m.DeliveredAt.IsZero())
		assert.True(t, m.ReadAt.IsZero())
	}
	reminders, err := db.ListDeliveredUnreadAgentMessages()
	require.NoError(t, err)
	assert.Empty(t, reminders)
	out, _, _ := h.Cli(flowtest.ChatAnn, "unread")
	assert.Contains(t, out, "1 new")

	h.MustPost(flowtest.ChatBob, "dm:ann", "now it matters")
	agentd.WaitForBackgroundForTest()
	h.F.AssertSentContains("tclaude-spwn-ann", "messages wait for you", 2*time.Second)
	for _, m := range flowtest.InboxOf(t, flowtest.ChatAnn) {
		assert.False(t, m.DeliveredAt.IsZero(), m.Body)
	}
}
