package chat_test

import (
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

func messageNow(t *testing.T, id string) *db.AgentMessage {
	t.Helper()
	n, err := strconv.ParseInt(id, 10, 64)
	require.NoError(t, err)
	m, err := db.GetAgentMessage(n)
	require.NoError(t, err)
	require.NotNil(t, m)
	return m
}

func flushTo(conv string) {
	agentd.WaitForBackgroundForTest()
	agentd.FlushUndeliveredForTest(conv)
	agentd.WaitForBackgroundForTest()
}

// Scenario: Bob takes back what Ann hasn't read. It is gone from her inbox and from the chat, with
// its file, no notice tells of it, and it stays gone when she is retired and comes back.
func TestTakeBack_Unread(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	id := h.SentMail(h.Mail(flowtest.ChatBob, map[string]any{"to": flowtest.ChatAnn, "subject": "plan", "body": "use plan zebra",
		"attachments": []map[string]any{{"name": "a.txt", "data": []byte("the file")}}}))
	files, err := db.ListAgentMessageAttachments(messageNow(t, id).ID)
	require.NoError(t, err)
	require.Len(t, files, 1)

	_, errs, rc := h.Cli(flowtest.ChatAnn, "inbox", "take-back", id)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "only its sender")

	out, errs, rc := h.Cli(flowtest.ChatBob, "inbox", "take-back", id)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Took back #"+id+" to ann.")
	assert.NotContains(t, out, "notice")
	assert.NoFileExists(t, files[0].StoragePath)
	_, err = os.Stat(files[0].StoragePath)
	assert.True(t, os.IsNotExist(err))

	out, _, _ = h.Cli(flowtest.ChatAnn, "inbox", "ls")
	assert.NotContains(t, out, "plan")
	out, _, _ = h.Cli(flowtest.ChatAnn, "inbox", "read", id)
	assert.Contains(t, out, "Taken back by bob")
	assert.NotContains(t, out, "zebra")
	out, _, _ = h.Cli(flowtest.ChatBob, "inbox", "sent")
	assert.Contains(t, out, "taken back")
	post, err := db.ChatPostOfMessage(messageNow(t, id).ID)
	require.NoError(t, err)
	require.NotNil(t, post)
	assert.False(t, post.DeletedAt.IsZero())

	_, err = db.SetAgentMessagesRead([]int64{messageNow(t, id).ID}, false)
	require.NoError(t, err)
	assert.False(t, messageNow(t, id).ReadAt.IsZero(), "nor is it marked as unread")
	ann := agentOfConv(t, flowtest.ChatAnn)
	_, err = db.RetireAgentByID(ann, "test", "")
	require.NoError(t, err)
	_, err = db.ReinstateAgentByID(ann)
	require.NoError(t, err)
	h.F.HaveAliveSession(flowtest.ChatAnn, "ann", "tclaude-spwn-ann", "/tmp")
	h.MustPost(flowtest.ChatBob, "dm:ann", "something else")
	flushTo(flowtest.ChatAnn)
	h.F.AssertSentContains("tclaude-spwn-ann", "something else", 2*time.Second)
	for _, sent := range h.F.World.Tmux.Sent() {
		assert.NotContains(t, sent.Text, "zebra")
		assert.NotContains(t, sent.Text, "Taken back")
	}

	_, _, rc = h.Cli(flowtest.ChatBob, "inbox", "take-back", id)
	assert.Zero(t, rc, "again is no error")
	_, _, rc = h.Cli(flowtest.ChatBob, "inbox", "take-back", id, "--replace", "x")
	assert.NotZero(t, rc)
}

// Scenario: Bob replaces a message. Ann gets only the new text, in the notice too, and the search
// and the chat have it. When she has read it, it is too late.
func TestTakeBack_Replace(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	id := h.SentMail(h.Mail(flowtest.ChatBob, map[string]any{"to": flowtest.ChatAnn, "body": "use plan zebra"}))
	out, errs, rc := h.Cli(flowtest.ChatBob, "inbox", "take-back", id, "--replace", "use plan giraffe")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "ann gets the new text")
	assert.Equal(t, "use plan giraffe", h.Direct(flowtest.ChatBob, "ann", "")[0].Body)

	h.F.HaveAliveSession(flowtest.ChatAnn, "ann", "tclaude-spwn-ann", "/tmp")
	flushTo(flowtest.ChatAnn)
	h.F.AssertSentContains("tclaude-spwn-ann", "use plan giraffe", 2*time.Second)
	for _, sent := range h.F.World.Tmux.Sent() {
		assert.NotContains(t, sent.Text, "zebra")
	}
	require.False(t, messageNow(t, id).ReadAt.IsZero(), "its text was in the terminal")

	for _, args := range [][]string{{"inbox", "take-back", id}, {"inbox", "take-back", id, "--replace", "it's plan lion"}} {
		_, errs, rc = h.Cli(flowtest.ChatBob, args...)
		assert.NotZero(t, rc)
		assert.Contains(t, errs, "too late")
		assert.Contains(t, errs, "ann read it at ")
		assert.Contains(t, errs, "tclaude agent message "+agentOfConv(t, flowtest.ChatAnn))
	}
	assert.Contains(t, errs, `'it'\''s plan lion'`)
	assert.Equal(t, "use plan giraffe", messageNow(t, id).Body)
}

// Scenario: a new text doesn't change how the message was sent.
func TestTakeBack_ReplaceKeepsWaking(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	loud := h.SentMail(h.Mail(flowtest.ChatBob, map[string]any{"to": flowtest.ChatAnn, "body": "one"}))
	silent := h.SentMail(h.Mail(flowtest.ChatBob, map[string]any{"to": flowtest.ChatAnn, "body": "@silent two"}))
	for _, id := range []string{loud, silent} {
		_, _, rc := h.Cli(flowtest.ChatBob, "inbox", "take-back", id, "--replace", "@only @ann three")
		assert.NotZero(t, rc)
	}
	_, errs, rc := h.Cli(flowtest.ChatBob, "inbox", "take-back", loud, "--replace", "@silent three")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "can't make it @silent")
	_, _, rc = h.Cli(flowtest.ChatBob, "inbox", "take-back", silent, "--replace", "three")
	assert.Zero(t, rc)
	m := messageNow(t, silent)
	assert.Equal(t, "three", m.Body)
	assert.Equal(t, db.NudgeCancelReasonSilent, m.NudgeCancelReason)
	assert.Equal(t, "one", messageNow(t, loud).Body)
}

// Scenario: editing and deleting a direct message in the chat changes the message too, by the
// operator as well. What was read stays in the inbox, and the author is told.
func TestTakeBack_ThroughTheChat(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatBob, "dm:ann", "first")
	post := h.Direct(flowtest.ChatBob, "ann", "")[0].ID
	out, errs, rc := h.Cli(flowtest.ChatBob, "edit", post, "second")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "hadn't opened the old text")
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, 1)
	assert.Equal(t, "second", mail[0].Body)
	id := strconv.FormatInt(mail[0].ID, 10)

	_, _, rc = h.Cli(flowtest.ChatAnn, "inbox", "read", id)
	require.Zero(t, rc)
	out, _, rc = h.Cli(flowtest.ChatBob, "edit", post, "third")
	assert.Zero(t, rc)
	assert.Contains(t, out, "ann read the old text at ")
	assert.Equal(t, "second", messageNow(t, id).Body)
	out, _, rc = h.Cli(flowtest.ChatBob, "delete", post)
	assert.Zero(t, rc)
	assert.Contains(t, out, "ann read the old text at ")
	assert.Equal(t, "second", messageNow(t, id).Body)

	h.MustPost("", "dm:ann", "from the operator")
	mail = flowtest.InboxOf(t, flowtest.ChatAnn)
	last := mail[0]
	for _, m := range mail {
		if m.ID > last.ID {
			last = m
		}
	}
	own, err := db.ChatPostOfMessage(last.ID)
	require.NoError(t, err)
	require.NotNil(t, own)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodDelete, "/v1/chat/posts?post="+own.ID, nil).Code)
	assert.Contains(t, messageNow(t, strconv.FormatInt(last.ID, 10)).Body, "Taken back by the operator")
}

// Scenario: what isn't a message of one's own can't be taken back, and the answer says what to do.
func TestTakeBack_Refused(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root, _ := h.Wakes(flowtest.ChatBob, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "@ann look"})
	tells := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, tells, 1)
	own, err := db.InsertAgentMessage(&db.AgentMessage{FromConv: flowtest.ChatBob, ToConv: flowtest.ChatAnn, Subject: "[taskboard] a task", Body: "do it"})
	require.NoError(t, err)
	page, _, err := db.InsertAgentMessageBounded(&db.AgentMessage{FromConv: flowtest.ChatBob, ToConv: flowtest.ChatAnn, Subject: "[page plan] deleted", Body: "bob deleted it"}, 50)
	require.NoError(t, err)
	for ref, want := range map[string]string{
		root.ID:                            "chat edit",
		strconv.FormatInt(tells[0].ID, 10): "chat",
		strconv.FormatInt(own, 10):         "tclaude wrote",
		strconv.FormatInt(page, 10):        "tclaude wrote",
		"env-1@other":                      "another machine",
		"999999":                           "no message",
	} {
		_, errs, rc := h.Cli(flowtest.ChatBob, "inbox", "take-back", ref)
		assert.NotZero(t, rc, ref)
		assert.Contains(t, errs, want, ref)
	}
	assert.Equal(t, "do it", messageNow(t, strconv.FormatInt(own, 10)).Body)
}
