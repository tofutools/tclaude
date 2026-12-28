package chat_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

func answersIn(t *testing.T, root string) (texts []string) {
	t.Helper()
	posts, err := db.ListChatReplies(root, db.ChatPostPage{Limit: 100})
	require.NoError(t, err)
	for _, p := range posts {
		texts = append(texts, p.Body)
	}
	return texts
}

func crossedThread(t *testing.T) (*flowtest.ChatFlow, string) {
	h := flowtest.NewChatFlow(t)
	root, _ := h.Wakes("", "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "which plan?"})
	h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?post="+root.ID, nil)
	return h, root.ID
}

// Scenario: Ann answers in a thread where Bob has written since she last read it. She sees
// his answer first; the second try goes through, also when more has come.
func TestAnswersThatCross(t *testing.T) {
	h, root := crossedThread(t)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan B"})

	answer := []string{"message", "ch:alpha", "--thread", root, "plan A"}
	out, _, rc := h.Cli(flowtest.ChatAnn, answer...)
	assert.NotZero(t, rc)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	assert.Equal(t, "NOT SENT: 1 new post in this thread since you last read it.", lines[0])
	assert.Contains(t, out, "plan B")
	assert.True(t, strings.HasPrefix(lines[len(lines)-1], "NOT SENT."), out)
	assert.Equal(t, []string{"plan B"}, answersIn(t, root))

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "or plan C"})
	out, _, rc = h.Cli(flowtest.ChatAnn, answer...)
	assert.Zero(t, rc, out)
	assert.Contains(t, out, "It is sent. There was 1 new post in this thread that you had not read:")
	assert.Contains(t, out, "or plan C")
	assert.NotContains(t, out, "plan B", "she has seen it")
	assert.Equal(t, []string{"plan B", "or plan C", "plan A"}, answersIn(t, root))

	out, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "and D")
	assert.Zero(t, rc, "nothing new: %s", out)
	assert.NotContains(t, out, "had not read")

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "wait"})
	_, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "another answer")
	assert.NotZero(t, rc, "the next answer is held again")
}

func TestAnswersThatCross_Force(t *testing.T) {
	h, root := crossedThread(t)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan B"})
	out, _, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "--force", "plan A")
	assert.Zero(t, rc, out)
	assert.Contains(t, out, "plan B")
	assert.Equal(t, []string{"plan B", "plan A"}, answersIn(t, root))
}

// Scenario: an answer by the number of the message that told of the post, and a question.
func TestAnswersThatCross_ReplyAndAsk(t *testing.T) {
	h, root := crossedThread(t)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "@ann what do you say?"})
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.NotEmpty(t, mail)
	reply := []string{"reply", fmt.Sprint(mail[0].ID), "plan A"}
	out, _, rc := h.Cli(flowtest.ChatAnn, reply...)
	assert.NotZero(t, rc)
	assert.Contains(t, out, "NOT SENT: 1 new post")
	out, _, rc = h.Cli(flowtest.ChatAnn, reply...)
	assert.Zero(t, rc, out)

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "hm"})
	_, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "--ask", "bob", "why?")
	assert.NotZero(t, rc)
	assert.NotContains(t, answersIn(t, root), "why?")
}

// Scenario: more than ten are new, and one is long. They still count as unread in the chat,
// but Ann is held for them once only; for something newer she is held again.
func TestAnswersThatCross_Many(t *testing.T) {
	h, root := crossedThread(t)
	for i := range 11 {
		h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": fmt.Sprintf("answer %d.", i)})
	}
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": strings.Repeat("long ", 1000)})
	out, _, _ := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "mine")
	assert.Contains(t, out, "NOT SENT: 12 new posts")
	assert.Contains(t, out, "(2 older ones: tclaude agent chat thread "+root+")")
	assert.NotContains(t, out, "answer 1.")
	assert.Contains(t, out, "answer 2.")
	assert.Contains(t, out, "more characters: ")

	now := core.NoticeNow
	t.Cleanup(func() { core.NoticeNow = now })
	core.NoticeNow = func() time.Time { return now().Add(11 * time.Minute) }
	out, _, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "mine")
	assert.Zero(t, rc, out)
	assert.NotContains(t, out, "had not read")
	out, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "and more")
	assert.Zero(t, rc, out)
	unseen, err := db.ChatUnseenIn(agentOf(t, flowtest.ChatAnn), channelOf(t, root), root, 0)
	require.NoError(t, err)
	assert.NotZero(t, unseen.Posts, "the long one is unread")

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "one more"})
	out, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "last")
	assert.NotZero(t, rc)
	assert.Contains(t, out, "NOT SENT: 1 new post")
}

func agentOf(t *testing.T, conv string) string {
	t.Helper()
	id, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	return id
}

func channelOf(t *testing.T, post string) string {
	t.Helper()
	p, err := db.GetChatPost(post)
	require.NoError(t, err)
	return p.ChannelID
}

// Scenario: what holds nothing back.
func TestAnswersThatCross_NotHeld(t *testing.T) {
	h, root := crossedThread(t)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan B"})
	_, _, rc := h.Cli("", "message", "ch:alpha", "--thread", root, "the operator's word")
	assert.Zero(t, rc, "the operator")
	_, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "a new subject")
	assert.Zero(t, rc, "a post outside a thread")
	h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"thread": root, "body": "by the route itself"})

	h.MustPost(flowtest.ChatBob, "dm:ann", "between us")
	out, _, rc := h.Cli(flowtest.ChatAnn, "message", "dm:bob", "at once")
	assert.Zero(t, rc, out)
	assert.Contains(t, out, "There was 1 new post in this conversation that you had not read:")
	assert.Contains(t, out, "between us")
	out, _, _ = h.Cli(flowtest.ChatAnn, "message", "dm:bob", "again")
	assert.NotContains(t, out, "had not read", "it has been shown")
}

// Scenario: the first try has a file. It is stored once, with the second.
func TestAnswersThatCross_Files(t *testing.T) {
	h := flowtest.NewChatFileFlow(t)
	root, _ := h.Wakes("", "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "which plan?"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "plan B"})
	body := map[string]any{"thread": root.ID, "body": "see the file", "crossed": "hold"}
	file := flowtest.ChatTestFile{Name: "plan.txt", Data: "A"}
	assert.Equal(t, http.StatusConflict, h.PostFiles(flowtest.ChatAnn, body, file).Code)
	assert.Zero(t, h.InStore())
	assert.Equal(t, http.StatusOK, h.PostFiles(flowtest.ChatAnn, body, file).Code)
	assert.Equal(t, 1, h.InStore())

	// A file without words holds nobody, and is not taken for read with what comes after it.
	require.Equal(t, http.StatusOK, h.PostFiles(flowtest.ChatBob, map[string]any{"thread": root.ID}, file).Code)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "there"})
	out, _, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root.ID, "thanks")
	assert.NotZero(t, rc)
	assert.Contains(t, out, "NOT SENT: 1 new post")
	unseen, err := db.ChatUnseenIn(agentOf(t, flowtest.ChatAnn), channelOf(t, root.ID), root.ID, 0)
	require.NoError(t, err)
	assert.NotZero(t, unseen.Posts, "the file is unread")
}

// Scenario: two answer at the same moment, after both have looked. The store holds the second.
func TestAnswersThatCross_AtOnce(t *testing.T) {
	_, root := crossedThread(t)
	first, err := db.GetChatPost(root)
	require.NoError(t, err)
	ann, bob := agentOf(t, flowtest.ChatAnn), agentOf(t, flowtest.ChatBob)
	post := func(author, text string) error {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: first.ChannelID, ReplyTo: root, Author: author, AuthorName: "x", Body: text, Crossed: &db.ChatCrossed{Hold: true}})
		return err
	}
	require.NoError(t, db.SetChatRead(bob, db.ChatReading{ChannelID: first.ChannelID, Thread: root, Seq: first.Seq}))
	require.NoError(t, db.SetChatRead(ann, db.ChatReading{ChannelID: first.ChannelID, Thread: root, Seq: first.Seq}))
	require.NoError(t, post(ann, "one"))
	require.ErrorIs(t, post(bob, "two"), db.ErrChatCrossed)
	assert.Equal(t, []string{"one"}, answersIn(t, root))
}
