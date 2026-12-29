package chat_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

var seenIn = regexp.MustCompile(`--seen (\d+)`)

// seenFlag is the number that a printed command has for the answer.
func seenFlag(t *testing.T, printed string) string {
	t.Helper()
	m := seenIn.FindStringSubmatch(printed)
	require.NotNil(t, m, "no --seen in: %s", printed)
	return m[1]
}

// Scenario: Ann answers with the number that `chat thread` gave her, and Bob has written since.
// Her answer is held, each time that somebody has written once more, and goes through with the
// number of the newest post.
func TestAnswerSaysWhatWasRead(t *testing.T) {
	h, root := crossedThread(t)
	out, _, rc := h.Cli(flowtest.ChatAnn, "thread", root)
	require.Zero(t, rc, out)
	old := seenFlag(t, out)
	assert.Equal(t, seqOf(t, root), old)
	answer := func(seen, text string) (string, int) {
		out, _, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "--seen", seen, text)
		return out, rc
	}

	b, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan B"})
	out, rc = answer(old, "plan A")
	assert.NotZero(t, rc)
	assert.Contains(t, out, "NOT SENT: 1 new post in this thread")
	assert.Contains(t, out, "plan B")
	assert.Equal(t, seqOf(t, b.ID), seenFlag(t, out))
	next := seenFlag(t, out)

	out, rc = answer(old, "plan A")
	assert.NotZero(t, rc, "the same number says again that she has not read it: %s", out)

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "or plan C"})
	out, rc = answer(next, "plan A")
	assert.NotZero(t, rc, "he has written once more")
	assert.Contains(t, out, "or plan C")
	assert.NotContains(t, out, "plan B")
	next = seenFlag(t, out)

	out, rc = answer(next, "plan A")
	assert.Zero(t, rc, out)
	assert.NotContains(t, out, "had not read")
	out, rc = answer(next, "and D")
	assert.Zero(t, rc, "her own post holds nothing: %s", out)
	assert.Equal(t, []string{"plan B", "or plan C", "plan A", "and D"}, answersIn(t, root))
}

// Scenario: what else is known of what Ann read doesn't count: she says less than that, or more.
func TestAnswerSaysWhatWasRead_OnlyTheNumberCounts(t *testing.T) {
	h, root := crossedThread(t)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan B"})
	h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?post="+root, nil)
	out, _, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "--seen", seqOf(t, root), "plan A")
	assert.NotZero(t, rc, "another command of hers read it: %s", out)

	c, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan C"})
	out, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "--seen", seqOf(t, c.ID), "plan A")
	assert.Zero(t, rc, out)

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan D"})
	out, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "--seen", seqOf(t, c.ID), "--force", "at once")
	assert.Zero(t, rc, out)
	assert.Contains(t, out, "It is sent. There was 1 new post")
	assert.Contains(t, out, "plan D")
}

// Scenario: Ann gives a number that can't be right.
func TestAnswerSaysWhatWasRead_WrongNumber(t *testing.T) {
	h, root := crossedThread(t)
	other, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "something else"})
	newest := seqOf(t, root)
	for _, seen := range []string{seqOf(t, other.ID), "999999", "-1"} {
		out, errOut, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--thread", root, "--seen="+seen, "plan A")
		assert.NotZero(t, rc, "%s: %s", seen, out)
		assert.Contains(t, errOut, "#"+seen+" is no post of this thread, whose newest is #"+newest)
	}
	_, errOut, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "--seen", newest, "a new thread")
	assert.NotZero(t, rc)
	assert.Contains(t, errOut, "goes with an answer in a thread")
	assert.Empty(t, answersIn(t, root))

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan B"})
	key := map[string]any{"thread": root, "body": "plan A", "crossed": "hold", "seen": 0, "key": "mine"}
	h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?post="+root, nil)
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", key).Code)
	key["seen"] = 1
	assert.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", key).Code, "a retry only gives the post back")
}

// Scenario: the line that wakes Ann, and the message in her inbox, have the number of the post.
func TestAnswerSaysWhatWasRead_WakeAndInbox(t *testing.T) {
	h, root := crossedThread(t)
	first, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "@ann blue?"})
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, 1)
	id := fmt.Sprint(mail[0].ID)
	assert.Contains(t, agentd.MessageNudgeTextForTest(mail[0].ID), "answer with: tclaude agent reply "+id+" --seen "+seqOf(t, first.ID)+" \"…\"]")
	for range 2 {
		out, _, rc := h.Cli(flowtest.ChatAnn, "inbox", "read", id)
		require.Zero(t, rc, out)
		assert.Contains(t, out, "tclaude agent reply "+id+" --seen "+seqOf(t, first.ID)+" ", "also once it is read")
	}

	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "or green?"})
	reply := func(seen string) (string, int) {
		out, _, rc := h.Cli(flowtest.ChatAnn, "reply", id, "--seen", seen, "blue")
		return out, rc
	}
	out, rc := reply(seqOf(t, first.ID))
	assert.NotZero(t, rc)
	assert.Contains(t, out, "or green?")
	out, rc = reply(seenFlag(t, out))
	assert.Zero(t, rc, out)

	h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages", map[string]any{"to": flowtest.ChatAnn, "body": "just mail"})
	mail = flowtest.InboxOf(t, flowtest.ChatAnn)
	for _, m := range mail {
		if m.Body == "just mail" {
			_, errOut, rc := h.Cli(flowtest.ChatAnn, "reply", fmt.Sprint(m.ID), "--seen", "1", "ok")
			assert.NotZero(t, rc)
			assert.Contains(t, errOut, "is no post in the chat")
			return
		}
	}
	require.Fail(t, "no such mail", "%+v", mail)
}

// Scenario: an older post of the thread is new to Ann too. The command in her inbox doesn't say
// that she knows it.
func TestAnswerSaysWhatWasRead_NotWithAnOlderOneUnread(t *testing.T) {
	h, root := crossedThread(t)
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "an earlier word"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": "@ann blue?"})
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, 1)
	for range 2 {
		out, _, rc := h.Cli(flowtest.ChatAnn, "inbox", "read", fmt.Sprint(mail[0].ID))
		require.Zero(t, rc, out)
		assert.Contains(t, out, fmt.Sprintf("tclaude agent reply %d \"", mail[0].ID))
	}
}

// Scenario: Ann was never in the thread that names her now, and what came before is new to her.
func TestAnswerSaysWhatWasRead_NotInAThreadNeverRead(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root, _ := h.Wakes("", "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "which plan?"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "plan B"})
	h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "@ann blue?"})
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, 1)
	for range 2 {
		out, _, rc := h.Cli(flowtest.ChatAnn, "inbox", "read", fmt.Sprint(mail[0].ID))
		require.Zero(t, rc, out)
		assert.Contains(t, out, fmt.Sprintf("tclaude agent reply %d \"", mail[0].ID))
	}
}

// Scenario: Ann looks at the end of a thread, where a link led her, and has not seen what is before.
func TestAnswerSaysWhatWasRead_APageFromTheMiddle(t *testing.T) {
	h, root := crossedThread(t)
	var last string
	for i := range 4 {
		p, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": fmt.Sprintf("answer %d", i)})
		last = p.ID
	}
	newest, err := db.GetChatPost(last)
	require.NoError(t, err)
	for _, args := range [][]string{{"--around", last, "-n", "1"}, {"--after", fmt.Sprint(newest.Seq - 1)}} {
		out, errOut, rc := h.Cli(flowtest.ChatAnn, append([]string{"thread", root}, args...)...)
		require.Zero(t, rc, errOut)
		assert.Contains(t, out, "answer 3")
		assert.Contains(t, out, "--thread "+root+" \"text\"", "%v", args)
	}
}

// Scenario: pages of a thread. The number is of the newest post on the page, or of the thread's
// newest when nothing is new to her.
func TestAnswerSaysWhatWasRead_Pages(t *testing.T) {
	h, root := crossedThread(t)
	var posts []string
	for i := range 4 {
		p, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"thread": root, "body": fmt.Sprintf("answer %d", i)})
		posts = append(posts, seqOf(t, p.ID))
	}
	thread := func(args ...string) string {
		out, _, rc := h.Cli(flowtest.ChatAnn, append([]string{"thread", root}, args...)...)
		require.Zero(t, rc, out)
		return seenFlag(t, out)
	}
	assert.Equal(t, posts[1], thread("--before", posts[2]))
	assert.Equal(t, posts[3], thread("-n", "1"))
	assert.Equal(t, posts[3], thread())
	assert.Equal(t, posts[3], thread("--unread"), "nothing is new")
	assert.Equal(t, posts[3], thread("--after", posts[3]))
}

// Scenario: two answer side by side with the same number. The store takes the first.
func TestAnswerSaysWhatWasRead_AtOnce(t *testing.T) {
	_, root := crossedThread(t)
	first, err := db.GetChatPost(root)
	require.NoError(t, err)
	post := func(conv, body string) error {
		author := agentOf(t, conv)
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: first.ChannelID, ReplyTo: root, Author: author, AuthorName: author, Body: body,
			Crossed: &db.ChatCrossed{Hold: true, ReadUpTo: first.Seq}})
		return err
	}
	require.NoError(t, post(flowtest.ChatAnn, "one"))
	require.ErrorIs(t, post(flowtest.ChatBob, "two"), db.ErrChatCrossed)
	assert.Equal(t, []string{"one"}, answersIn(t, root))
}

// Scenario: Ann here answers in a thread on the laptop, whose numbers count, and Bob there has
// written since. Neither his reading nor hers is asked for.
func TestAnswerSaysWhatWasRead_LinkedMachine(t *testing.T) {
	h := newChatTwoMachines(t)
	t.Cleanup(chat.SetChatSendingRunForTest(func(run func()) { run() })) // files: the machines take turns with HOME
	var root string
	h.onLaptop(func() {
		p, _ := h.Wakes(chatBobThere, "/v1/chat/posts", map[string]any{"channel": h.plans, "body": "which plan?"})
		root = p.ID
	})
	there := root + "@laptop"
	out, _, rc := h.Cli(flowtest.ChatAnn, "thread", there)
	require.Zero(t, rc, out)
	old := seenFlag(t, out)
	h.onLaptop(func() {
		assert.Equal(t, seqOf(t, root), old)
		h.Wakes(chatBobThere, "/v1/chat/posts", map[string]any{"thread": root, "body": "plan B"})
	})

	answer := func(seen, text string, more ...string) (string, string, int) {
		return h.Cli(flowtest.ChatAnn, append([]string{"message", "ch:web/plans@laptop", "--thread", there, "--seen", seen, text}, more...)...)
	}
	out, _, rc = answer(old, "plan A")
	assert.NotZero(t, rc)
	assert.Contains(t, out, "NOT SENT: 1 new post in this thread")
	assert.Contains(t, out, "plan B")
	next := seenFlag(t, out)
	file := filepath.Join(t.TempDir(), "plan.txt")
	require.NoError(t, os.WriteFile(file, []byte("A"), 0o600))
	out, errOut, rc := answer(old, "plan A", "--attach", file)
	assert.NotZero(t, rc)
	assert.Contains(t, out, "NOT SENT: 1 new post in this thread", "with a file: %s", errOut)
	assert.Equal(t, next, seenFlag(t, out))

	_, errOut, rc = answer("999999", "plan A")
	assert.NotZero(t, rc)
	assert.Contains(t, errOut, "#999999 is no post of this thread")
	out, errOut, rc = answer(next, "plan A")
	assert.Zero(t, rc, "%s%s", out, errOut)
	out, errOut, rc = answer(old, "at once", "--force")
	assert.Zero(t, rc, "%s%s", out, errOut)
	h.onLaptop(func() { assert.Equal(t, []string{"plan B", "plan A", "at once"}, answersIn(t, root)) })
}

// Scenario: the tclaude on the laptop is older and doesn't know the number. The answer is sent
// as it was before.
func TestAnswerSaysWhatWasRead_OlderMachine(t *testing.T) {
	h := newChatTwoMachines(t)
	var root string
	h.onLaptop(func() {
		p, _ := h.Wakes(chatBobThere, "/v1/chat/posts", map[string]any{"channel": h.plans, "body": "which plan?"})
		root = p.ID
	})
	refused := 0
	t.Cleanup(flowtest.SetChatMachine(func(peer string, as *proto.PeerViewAgent, r *http.Request) (rec *httptest.ResponseRecorder) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if strings.Contains(string(raw), `"seen"`) {
			refused++
			rec = httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			rec.WriteHeader(http.StatusBadRequest)
			_, _ = rec.WriteString(`{"code":"invalid_arg","error":"json: unknown field \"seen\""}`)
			return rec
		}
		h.onLaptop(func() {
			rec = testharness.Serve(agentd.PeerAgentViewHandlerForTest(h.desktopID, as.ID, as.Name, as.Groups...), r)
		})
		return rec
	}))
	out, errOut, rc := h.Cli(flowtest.ChatAnn, "message", "ch:web/plans@laptop", "--thread", root+"@laptop", "--seen", "1", "plan A")
	assert.Zero(t, rc, "%s%s", out, errOut)
	assert.Equal(t, 1, refused)
	h.onLaptop(func() { assert.Equal(t, []string{"plan A"}, answersIn(t, root)) })
}

// Scenario: the laptop answers the offer of a file as if an answer had been held. Nothing of
// what it sends is shown, as no post was sent.
func TestAnswerSaysWhatWasRead_MachineHoldsNoFile(t *testing.T) {
	h := newChatTwoMachines(t)
	t.Cleanup(chat.SetChatSendingRunForTest(func(run func()) { run() })) // files: the machines take turns with HOME
	var root string
	h.onLaptop(func() {
		p, _ := h.Wakes(chatBobThere, "/v1/chat/posts", map[string]any{"channel": h.plans, "body": "which plan?"})
		root = p.ID
	})
	offered := 0
	t.Cleanup(flowtest.SetChatMachine(func(peer string, as *proto.PeerViewAgent, r *http.Request) (rec *httptest.ResponseRecorder) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/chat/files") {
			offered++
			rec = httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			rec.WriteHeader(http.StatusConflict)
			_, _ = rec.WriteString(`{"code":"crossed","error":"x","crossed":{"count":1,"posts":[{"author":"operator","author_name":"operator","seq":7,"body":"made up"}]}}`)
			return rec
		}
		h.onLaptop(func() {
			rec = testharness.Serve(agentd.PeerAgentViewHandlerForTest(h.desktopID, as.ID, as.Name, as.Groups...), r)
		})
		return rec
	}))
	file := filepath.Join(t.TempDir(), "plan.txt")
	require.NoError(t, os.WriteFile(file, []byte("A"), 0o600))
	out, errOut, rc := h.Cli(flowtest.ChatAnn, "message", "ch:web/plans@laptop", "--thread", root+"@laptop", "plan A", "--attach", file)
	assert.NotZero(t, rc)
	assert.NotZero(t, offered)
	assert.NotContains(t, out+errOut, "made up")
	assert.NotContains(t, out+errOut, "NOT SENT")
	assert.Contains(t, errOut, "laptop refuses it")
}
