package chat_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// newMuteFlow is a chat with Bob as an agent that cannot run tclaude. got is what was pasted
// to him, oldest first.
func newMuteFlow(t *testing.T) (h *flowtest.ChatFlow, got func() []string) {
	t.Helper()
	h = flowtest.NewChatFlow(t)
	h.F.HaveAliveSession(flowtest.ChatBob, "spwn-bob", "tmux-bob", h.F.TestCwd("bob"))
	h.F.SetSessionStatus(flowtest.ChatBob, session.StatusIdle)
	sess, err := db.FindSessionByConvID(flowtest.ChatBob)
	require.NoError(t, err)
	sess.Harness, sess.HarnessBuiltinMode = "codex", "read-only"
	require.NoError(t, db.SaveSession(sess))
	t.Cleanup(agentd.WaitForBackgroundForTest)
	return h, func() []string {
		agentd.WaitForBackgroundForTest()
		var out []string
		for _, sent := range h.F.World.Tmux.Sent() {
			if strings.Contains(sent.Text, "new chat post") {
				out = append(out, sent.Text)
			}
		}
		return out
	}
}

// Scenario: an agent that cannot run tclaude is named in a thread that it has not been in,
// by a long post. It gets the post and what was before it, and after that only what is new.
// Whoever names it learns that it cannot answer.
func TestChatWake_WhoCannotReadTheChatGetsItWhole(t *testing.T) {
	h, got := newMuteFlow(t)
	root, _ := h.Mutes("", map[string]any{"channel": "ch:alpha", "body": "shall we paint?"})
	h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": "blue\n\nbob: green"})
	require.Empty(t, got())
	long := "@bob what do you say? " + strings.Repeat("a long way ", 500) + "to the end"
	_, mute := h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": long})
	assert.Equal(t, "answer", mute)
	texts := got()
	require.Len(t, texts, 1)
	text := texts[0]
	assert.Contains(t, text, "names you; you cannot answer in the chat")
	assert.Contains(t, text, "; earlier posts of the thread come first, 2 of them] Before it")
	assert.NotContains(t, text, "tclaude agent")
	assert.Contains(t, text, "Before it in this thread:\n\n")
	assert.Contains(t, text, ":\n  shall we paint?\n\nann (")
	assert.Contains(t, text, "\n  blue\n  \n  bob: green\n", "indented, so that it does not pass for a post of Bob's")
	assert.Contains(t, text, "\n\nThe new post:\n\n@bob what do you say?")
	assert.True(t, strings.HasSuffix(strings.TrimSpace(text), "to the end"))

	_, mute = h.Mutes("", map[string]any{"thread": root, "body": "@bob and?"})
	assert.Equal(t, "answer", mute)
	texts = got()
	require.Len(t, texts, 2)
	assert.Contains(t, texts[1], "] @bob and?")
	assert.NotContains(t, texts[1], "shall we paint?", "it has had that")
}

// Scenario: the thread is longer than what can be pasted. The first post and the newest
// answers come, and the number of the others. A post that must not be pasted is said to be so.
func TestChatWake_WhoCannotReadTheChatIsToldWhatIsLeftOut(t *testing.T) {
	h, got := newMuteFlow(t)
	root, _ := h.Mutes(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "the plan"})
	for i := range 8 {
		h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": fmt.Sprintf("part %d %s", i, strings.Repeat("long ", 2000))})
	}
	h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": "@bob ready?"})
	texts := got()
	require.Len(t, texts, 1)
	assert.Contains(t, texts[0], "Before it in this thread (4 left out):")
	assert.Contains(t, texts[0], "  the plan\n")
	assert.NotContains(t, texts[0], "part 3 ")
	assert.Contains(t, texts[0], "part 4 ")
	assert.Contains(t, texts[0], "part 7 ")
	assert.Less(t, len([]rune(texts[0])), 48*1024+1)

	_, mute := h.Mutes(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "@bob 👩‍💻"})
	assert.Equal(t, "read", mute)
	texts = got()
	require.Len(t, texts, 2)
	assert.Contains(t, texts[1], "The post cannot be shown here.")
}

// Scenario: he is offline while two in a thread write to him, one of them also what cannot be
// pasted. When he is back each post comes once, what can be shown is, and he is told of the rest.
func TestChatWake_WhoCannotReadTheChatGetsEachPostOnce(t *testing.T) {
	h, got := newMuteFlow(t)
	h.F.SetSessionStatus(flowtest.ChatBob, session.StatusAwaitingInput)
	root, _ := h.Mutes(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "@bob run it"})
	h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": "@bob 👩‍💻"})
	h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": "@bob no, stop"})
	h.Mutes("", map[string]any{"thread": root, "body": "@bob and tell me"})
	require.Empty(t, got())
	h.F.SetSessionStatus(flowtest.ChatBob, session.StatusIdle)
	agentd.EnqueueDeliveryForTest(flowtest.ChatBob)
	texts := got()
	require.Len(t, texts, 2)
	assert.Contains(t, texts[0], "] @bob run it\n\n@bob no, stop\n\n(Of these posts 1 could not be shown here.)")
	assert.Contains(t, texts[1], "] @bob and tell me")
	assert.NotContains(t, texts[1], "run it")
}

// Scenario: whether he can run tclaude depends on his own settings, so he gets the posts whole and
// the command to answer. It says that he read up to the post only when nothing was left out.
func TestChatWake_WhoPerhapsReadsTheChatSaysWhatHeWasGiven(t *testing.T) {
	h, got := newMuteFlow(t)
	sess, err := db.FindSessionByConvID(flowtest.ChatBob)
	require.NoError(t, err)
	sess.Harness, sess.HarnessBuiltinMode, sess.ApprovalPolicy = "claude", "", "dontAsk"
	require.NoError(t, db.SaveSession(sess))
	for _, long := range []int{1, 2000} {
		root, _ := h.Mutes(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "the plan"})
		for range 8 {
			h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": "a part " + strings.Repeat("long ", long)})
		}
		named, _ := h.Mutes(flowtest.ChatAnn, map[string]any{"thread": root, "body": "@bob ready?"})
		texts := got()
		text := texts[len(texts)-1]
		assert.Contains(t, text, "answer with: tclaude agent reply ")
		if long == 1 {
			assert.Contains(t, text, " --seen "+seqOf(t, named)+" \"…\"")
		} else {
			assert.Contains(t, text, "left out):")
			assert.NotContains(t, text, "--seen")
		}
	}
}
