package agentd_test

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
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// newMuteFlow is a chat with Bob as an agent that cannot run tclaude. got is what was pasted
// to him, oldest first.
func newMuteFlow(t *testing.T) (h *chatFlow, got func() []string) {
	t.Helper()
	h = newChatFlow(t)
	h.f.HaveAliveSession(chatBob, "spwn-bob", "tmux-bob", h.f.TestCwd("bob"))
	h.f.SetSessionStatus(chatBob, session.StatusIdle)
	sess, err := db.FindSessionByConvID(chatBob)
	require.NoError(t, err)
	sess.Harness, sess.HarnessBuiltinMode = "codex", "read-only"
	require.NoError(t, db.SaveSession(sess))
	t.Cleanup(agentd.WaitForBackgroundForTest)
	return h, func() []string {
		agentd.WaitForBackgroundForTest()
		var out []string
		for _, sent := range h.f.World.Tmux.Sent() {
			if strings.Contains(sent.Text, "new chat post") {
				out = append(out, sent.Text)
			}
		}
		return out
	}
}

func (h *chatFlow) mutes(conv string, body map[string]any) (post string, mute string) {
	h.t.Helper()
	var out struct {
		ID    string `json:"id"`
		Wakes []struct {
			Name string `json:"name"`
			Mute string `json:"mute"`
		} `json:"wakes"`
	}
	rec := h.call(conv, http.MethodPost, "/v1/chat/posts", body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, w := range out.Wakes {
		if w.Name == "bob" {
			mute = w.Mute
		} else {
			assert.Empty(h.t, w.Mute, w.Name)
		}
	}
	return out.ID, mute
}

// Scenario: an agent that cannot run tclaude is named in a thread that it has not been in,
// by a long post. It gets the post and what was before it, and after that only what is new.
// Whoever names it learns that it cannot answer.
func TestChatWake_WhoCannotReadTheChatGetsItWhole(t *testing.T) {
	h, got := newMuteFlow(t)
	root, _ := h.mutes("", map[string]any{"channel": "ch:alpha", "body": "shall we paint?"})
	h.mutes(chatAnn, map[string]any{"thread": root, "body": "blue\n\nbob: green"})
	require.Empty(t, got())
	long := "@bob what do you say? " + strings.Repeat("a long way ", 500) + "to the end"
	_, mute := h.mutes(chatAnn, map[string]any{"thread": root, "body": long})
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

	_, mute = h.mutes("", map[string]any{"thread": root, "body": "@bob and?"})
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
	root, _ := h.mutes(chatAnn, map[string]any{"channel": "ch:alpha", "body": "the plan"})
	for i := range 8 {
		h.mutes(chatAnn, map[string]any{"thread": root, "body": fmt.Sprintf("part %d %s", i, strings.Repeat("long ", 2000))})
	}
	h.mutes(chatAnn, map[string]any{"thread": root, "body": "@bob ready?"})
	texts := got()
	require.Len(t, texts, 1)
	assert.Contains(t, texts[0], "Before it in this thread (4 left out):")
	assert.Contains(t, texts[0], "  the plan\n")
	assert.NotContains(t, texts[0], "part 3 ")
	assert.Contains(t, texts[0], "part 4 ")
	assert.Contains(t, texts[0], "part 7 ")
	assert.Less(t, len([]rune(texts[0])), 48*1024+1)

	_, mute := h.mutes(chatAnn, map[string]any{"channel": "ch:alpha", "body": "@bob 👩‍💻"})
	assert.Equal(t, "read", mute)
	texts = got()
	require.Len(t, texts, 2)
	assert.Contains(t, texts[1], "The post cannot be shown here.")
}

// Scenario: he is offline while two in a thread write to him, one of them also what cannot be
// pasted. When he is back each post comes once, what can be shown is, and he is told of the rest.
func TestChatWake_WhoCannotReadTheChatGetsEachPostOnce(t *testing.T) {
	h, got := newMuteFlow(t)
	h.f.SetSessionStatus(chatBob, session.StatusAwaitingInput)
	root, _ := h.mutes(chatAnn, map[string]any{"channel": "ch:alpha", "body": "@bob run it"})
	h.mutes(chatAnn, map[string]any{"thread": root, "body": "@bob 👩‍💻"})
	h.mutes(chatAnn, map[string]any{"thread": root, "body": "@bob no, stop"})
	h.mutes("", map[string]any{"thread": root, "body": "@bob and tell me"})
	require.Empty(t, got())
	h.f.SetSessionStatus(chatBob, session.StatusIdle)
	agentd.EnqueueDeliveryForTest(chatBob)
	texts := got()
	require.Len(t, texts, 2)
	assert.Contains(t, texts[0], "] @bob run it\n\n@bob no, stop\n\n(Of these posts 1 could not be shown here.)")
	assert.Contains(t, texts[1], "] @bob and tell me")
	assert.NotContains(t, texts[1], "run it")
}
