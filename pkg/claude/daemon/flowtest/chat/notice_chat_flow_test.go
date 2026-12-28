package chat_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: a thread went on since the agent last read it. The notice has no text and
// says how to read it all; an agent that has read it gets the text.
func TestNoticeOfAThreadThatWentOn(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
	root, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "shall we?"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "@ann what do you say"})
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.NotEmpty(t, mail)
	text := agentd.MessageNudgeTextForTest(mail[0].ID)
	assert.Contains(t, text, "; a thread of 2 posts that you have not been in, read it before you answer: tclaude agent chat thread "+root.ID+"]")
	assert.NotContains(t, text, "what do you say")

	h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?post="+root.ID, nil)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "one more thing"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "@ann and?"})
	text = agentd.MessageNudgeTextForTest(flowtest.InboxOf(t, flowtest.ChatAnn)[0].ID)
	assert.NotContains(t, text, "have not been in", "she has read it")
}

// Scenario: two direct messages wait. The second says so; the command that it names
// reads both, also as mail.
func TestNoticeOfADirectMessageAfterUnreadOnes(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
	h.MustPost(flowtest.ChatBob, "dm:ann", "one")
	h.MustPost(flowtest.ChatBob, "dm:ann", "two")
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, 2)
	text := agentd.MessageNudgeTextForTest(mail[0].ID)
	assert.Contains(t, text, "you have not read an older one here, read them all before you answer: tclaude agent chat history ")
	assert.NotContains(t, text, "] two")

	h.History(flowtest.ChatAnn, "channel=dm:bob&after=0")
	for _, m := range mail {
		got, err := db.GetAgentMessage(m.ID)
		require.NoError(t, err)
		assert.False(t, got.ReadAt.IsZero(), "read with the chat's command")
	}
}

// Scenario: the agent reads in the chat while the notice of it is being sent. It has
// read it then, whether the notice arrives or not.
func TestReadInTheChatWhileTheNoticeIsSent(t *testing.T) {
	for _, arrives := range []bool{true, false} {
		t.Run(fmt.Sprintf("arrives %v", arrives), func(t *testing.T) {
			h := flowtest.NewChatFlow(t)
			t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
			h.MustPost(flowtest.ChatBob, "dm:ann", "a direct message")
			h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "@ann a post"})
			mail := flowtest.InboxOf(t, flowtest.ChatAnn)
			require.Len(t, mail, 2)
			claims := map[int64]db.AgentMessageNudgeClaim{}
			for _, m := range mail {
				claim, ok, err := db.ClaimAgentMessageNudge(m.ID, time.Now())
				require.NoError(t, err)
				require.True(t, ok)
				claims[m.ID] = claim
			}

			h.History(flowtest.ChatAnn, "channel=dm:bob")
			h.History(flowtest.ChatAnn, "channel=ch:alpha")
			for id, claim := range claims {
				var err error
				if arrives {
					_, err = db.CompleteAgentMessageNudge(id, claim, time.Now())
				} else {
					_, err = db.ReleaseAgentMessageNudge(id, claim)
				}
				require.NoError(t, err)
				got, err := db.GetAgentMessage(id)
				require.NoError(t, err)
				assert.False(t, got.ReadAt.IsZero(), "%q is read", got.Body)
				_, again, err := db.ClaimAgentMessageNudge(id, time.Now())
				require.NoError(t, err)
				assert.False(t, again, "no notice for what is read")
			}
		})
	}
}
