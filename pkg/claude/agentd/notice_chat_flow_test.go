package agentd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Scenario: a thread went on since the agent last read it. The notice has no text and
// says how to read it all; an agent that has read it gets the text.
func TestNoticeOfAThreadThatWentOn(t *testing.T) {
	h := newChatFlow(t)
	t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
	root, _ := h.wakes(chatBob, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "shall we?"})
	h.wakes(chatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "@ann what do you say"})
	mail := inboxOf(t, chatAnn)
	require.NotEmpty(t, mail)
	text := agentd.MessageNudgeTextForTest(mail[0].ID)
	assert.Contains(t, text, "; a thread of 2 posts that you have not been in, read it before you answer: tclaude agent chat thread "+root.ID+"]")
	assert.NotContains(t, text, "what do you say")

	h.call(chatAnn, http.MethodGet, "/v1/chat/threads?post="+root.ID, nil)
	h.wakes(chatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "one more thing"})
	h.wakes(chatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "@ann and?"})
	text = agentd.MessageNudgeTextForTest(inboxOf(t, chatAnn)[0].ID)
	assert.NotContains(t, text, "have not been in", "she has read it")
}

// Scenario: two direct messages wait. The second says so; the command that it names
// reads both, also as mail.
func TestNoticeOfADirectMessageAfterUnreadOnes(t *testing.T) {
	h := newChatFlow(t)
	t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
	h.mustPost(chatBob, "dm:ann", "one")
	h.mustPost(chatBob, "dm:ann", "two")
	mail := inboxOf(t, chatAnn)
	require.Len(t, mail, 2)
	text := agentd.MessageNudgeTextForTest(mail[0].ID)
	assert.Contains(t, text, "you have not read an older one here, read them all before you answer: tclaude agent chat history ")
	assert.NotContains(t, text, "] two")

	h.history(chatAnn, "channel=dm:bob&after=0")
	for _, m := range mail {
		got, err := db.GetAgentMessage(m.ID)
		require.NoError(t, err)
		assert.False(t, got.ReadAt.IsZero(), "read with the chat's command")
	}
}
