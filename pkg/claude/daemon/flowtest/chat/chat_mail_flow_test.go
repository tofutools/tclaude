package chat_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: two agents write each other with message and reply, as always. The
// same is in the chat: a message is a post, a reply is in its thread.
func TestChatMail_MessagesAndReplies(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.SentMail(h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "subject": "Build", "body": "is it green?"}))
	answer := h.SentMail(h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+first+"/reply", map[string]any{"body": "yes"}))
	h.SentMail(h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/messages/"+answer+"/reply", map[string]any{"body": "thanks", "subject": "Done"}))
	h.SentMail(h.Mail(flowtest.ChatBob, map[string]any{"to": flowtest.ChatAnn, "body": "Re: something else"}))

	posts := h.Direct(flowtest.ChatAnn, "bob", "")
	require.Len(t, posts, 2)
	assert.Equal(t, "is it green?", posts[0].Body)
	assert.Equal(t, "Build", posts[0].Title)
	assert.Equal(t, flowtest.ChatAgentID(t, flowtest.ChatAnn), posts[0].Author)
	assert.Equal(t, "Re: something else", posts[1].Body)
	replies := h.Direct(flowtest.ChatBob, "ann", posts[0].ID)
	require.Len(t, replies, 2, "a reply to a reply is in the same thread")
	assert.Equal(t, "yes", replies[0].Body)
	assert.Empty(t, replies[0].Title, "Re: is no title")
	assert.Equal(t, "Done", replies[1].Title)

	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, 2, "the mailbox has them as always")
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/threads?post="+posts[0].ID, nil).Code)

	// Neither goes with the other.
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+posts[0].ID, nil).Code)
	require.Len(t, flowtest.InboxOf(t, flowtest.ChatBob), 2)
	assert.Equal(t, "is it green?", flowtest.InboxOf(t, flowtest.ChatBob)[1].Body)
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/messages/"+first, nil).Code)
	assert.Len(t, h.Direct(flowtest.ChatBob, "ann", posts[0].ID), 2)
}

// Scenario: messages to several, with files, and one that is longer than a
// post can be.
func TestChatMail_CopiesFilesAndLength(t *testing.T) {
	files := flowtest.NewChatFileFlow(t)
	h := files.ChatFlow
	h.F.HaveMember("alpha", flowtest.ChatEve)
	rec := h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "cc": []string{flowtest.ChatEve}, "body": "for both",
		"attachments": []map[string]any{{"name": "a.txt", "data": []byte("the file")}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), `"error"`)
	toBob, toEve := h.Direct(flowtest.ChatAnn, "bob", ""), h.Direct(flowtest.ChatAnn, "eve", "")
	require.Len(t, toBob, 1)
	require.Len(t, toEve, 1)
	assert.Equal(t, "eve", toBob[0].AlsoTo[0].Name)
	assert.Equal(t, "bob", toEve[0].AlsoTo[0].Name)
	require.Len(t, toBob[0].Files, 1)

	// The file is there once, and stays as long as the mailbox has it: Bob has read the message.
	mail := flowtest.InboxOf(t, flowtest.ChatBob)
	atts, err := db.ListAgentMessageAttachments(mail[0].ID)
	require.NoError(t, err)
	require.Len(t, atts, 1)
	require.NoError(t, db.MarkAgentMessageRead(mail[0].ID))
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+toBob[0].ID, nil).Code)
	assert.FileExists(t, atts[0].StoragePath)

	// It counts for its sender, with the chat's files, and for nobody else.
	t.Cleanup(agentd.SetAttachmentLimitsForTest(20, 40))
	rec = h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "body": "again",
		"attachments": []map[string]any{{"name": "b.txt", "data": []byte("more than ten")}}})
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	files.SentFiles(files.PostFiles(flowtest.ChatBob, map[string]any{"channel": "ch:alpha/main"}, flowtest.ChatTestFile{Name: "c.txt", Data: "c"}))

	h.SentMail(h.Mail(flowtest.ChatBob, map[string]any{"to": flowtest.ChatAnn, "body": "\x00"}))
	posts := h.Direct(flowtest.ChatBob, "ann", "")
	assert.Equal(t, "(blank)", posts[len(posts)-1].Body, "what a message can be, no rule of the chat stops")

	long := strings.Repeat("å", db.ChatPostMaxBytes)
	h.SentMail(h.Mail(flowtest.ChatBob, map[string]any{"to": flowtest.ChatAnn, "body": long}))
	assert.Equal(t, long, flowtest.InboxOf(t, flowtest.ChatAnn)[0].Body)
	posts = h.Direct(flowtest.ChatBob, "ann", "")
	last := posts[len(posts)-1]
	assert.True(t, last.Cut)
	assert.Len(t, last.Body, db.ChatPostMaxBytes)
}

// Scenario: the message or its post cannot be stored. Then neither is, and the
// sender hears of it.
func TestChatMail_BothOrNeither(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`CREATE TRIGGER no_posts BEFORE INSERT ON chat_posts BEGIN SELECT RAISE(ABORT, 'no room'); END`)
	require.NoError(t, err)
	rec := h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "body": "lost?"})
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "no room")
	assert.Empty(t, flowtest.InboxOf(t, flowtest.ChatBob))
	_, err = d.Exec(`DROP TRIGGER no_posts`)
	require.NoError(t, err)

	sent := 0
	for ; sent < 100; sent++ {
		if rec = h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "body": "more"}); rec.Code != http.StatusOK {
			break
		}
	}
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, "the mailbox is full")
	assert.Len(t, h.Direct(flowtest.ChatAnn, "bob", ""), sent)
}

// Scenario: what does not go into the chat, and what does not hinder a message.
func TestChatMail_OnlyBetweenAgents(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermChatPost, db.PermEffectDeny, "test"))
	h.SentMail(h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "body": "the right to message decides"}))
	assert.Len(t, h.Direct(flowtest.ChatBob, "ann", ""), 1)

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodPost, "/api/message",
		map[string]any{"from": flowtest.ChatAnn, "to": flowtest.ChatBob, "body": "the operator wrote this"}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, h.Direct(flowtest.ChatBob, "ann", ""), 1)
	assert.Len(t, flowtest.InboxOf(t, flowtest.ChatBob), 2)

	require.NoError(t, config.Save(&config.Config{}))
	before := h.SentMail(h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "body": "the chat is off"}))
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}}))
	h.SentMail(h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+before+"/reply", map[string]any{"body": "on again"}))
	posts := h.Direct(flowtest.ChatBob, "ann", "")
	require.Len(t, posts, 2)
	assert.Equal(t, "on again", posts[1].Body, "an answer to what is not here starts anew")
}

// Scenario: a message to an earlier generation is among the agent's direct
// messages, and says so. One to an own earlier generation is not in the chat.
func TestChatMail_EarlierGeneration(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	const next = "chat-bob-aaaa-bbbb-cccc-000000000022"
	h.F.HaveConvWithTitle(next, "bob")
	_, err := db.RotateAgentConv(flowtest.ChatBob, next, "reincarnate")
	require.NoError(t, err)
	h.SentMail(h.Mail(flowtest.ChatAnn, map[string]any{"to": next, "gen": flowtest.ChatBob, "body": "to the past"}))
	h.SentMail(h.Mail(flowtest.ChatAnn, map[string]any{"to": next, "body": "to the head"}))
	posts := h.Direct(next, "ann", "")
	require.Len(t, posts, 2)
	assert.True(t, posts[0].Earlier)
	assert.False(t, posts[1].Earlier)
	h.SentMail(h.Mail(next, map[string]any{"to": next, "gen": flowtest.ChatBob, "body": "to myself"}))
	channels, err := db.ListChatDirectChannels()
	require.NoError(t, err)
	assert.Len(t, channels, 1)
}

// Scenario: the other agent is away on another machine. The message goes there,
// and is not in the chat, where its answers would be missing.
func TestChatMail_AgentIsAway(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	bob := flowtest.ChatAgentID(t, flowtest.ChatBob)
	const home = "this node" // without federation
	require.NoError(t, db.DepartFederationIdentity(flowtest.ChatBob, home, "elsewhere", "away",
		db.FederationIdentity{Agent: bob, Home: home, Hops: 1, Mail: true, Proofs: map[string]string{home: "nonce"}}))
	id := h.SentMail(h.Mail(flowtest.ChatAnn, map[string]any{"to": bob, "body": "good trip"}))
	n, err := strconv.ParseInt(id, 10, 64)
	require.NoError(t, err)
	custody, err := db.LocalHomeMailCustody(n)
	require.NoError(t, err)
	require.NotNil(t, custody, "it is on its way there")
	channels, err := db.ListChatDirectChannels()
	require.NoError(t, err)
	assert.Empty(t, channels)
}

// Scenario: a direct message that is written in the chat reaches the agent as a
// message does, and a reply to it is an answer in its thread.
func TestChatMail_DirectMessagesAreDelivered(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "is it green?", "key": "k"})
	again := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "is it green?", "key": "k"})
	assert.Equal(t, first.ID, again.ID)
	mail := flowtest.InboxOf(t, flowtest.ChatBob)
	require.Len(t, mail, 1, "a retry is delivered once")
	assert.Equal(t, "is it green?", mail[0].Body)
	assert.Equal(t, flowtest.ChatAnn, mail[0].FromConv)
	h.SentMail(h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+strconv.FormatInt(mail[0].ID, 10)+"/reply", map[string]any{"body": "yes"}))
	h.Send(flowtest.ChatAnn, map[string]any{"thread": first.ID, "body": "good"})
	replies := h.Direct(flowtest.ChatAnn, "bob", first.ID)
	require.Len(t, replies, 2)
	assert.Equal(t, "yes", replies[0].Body)
	assert.Equal(t, flowtest.InboxOf(t, flowtest.ChatAnn)[0].ID, flowtest.InboxOf(t, flowtest.ChatBob)[0].ParentID, "the mailbox knows what it answers")

	for i := 0; ; i++ {
		require.Less(t, i, 100)
		if rec := h.Post(flowtest.ChatAnn, "dm:bob", "more"); rec.Code != http.StatusOK {
			assert.Equal(t, http.StatusTooManyRequests, rec.Code)
			break
		}
	}
	assert.Equal(t, len(flowtest.InboxOf(t, flowtest.ChatBob)), len(h.Direct(flowtest.ChatAnn, "bob", ""))+1, "what the mailbox refuses is not in the chat")
}

// Scenario: the operator writes to an agent in the chat, with a file, and the
// agent answers with reply.
func TestChatMail_OperatorAndAgent(t *testing.T) {
	files := flowtest.NewChatFileFlow(t)
	h := files.ChatFlow
	sent, _ := files.SentFiles(files.PostFiles("", map[string]any{"channel": "dm:bob", "body": "look at this"}, flowtest.ChatTestFile{Name: "a.txt", Data: "a"}))
	mail := flowtest.InboxOf(t, flowtest.ChatBob)
	require.Len(t, mail, 1)
	id := strconv.FormatInt(mail[0].ID, 10)
	assert.True(t, db.IsOperatorAgentMessage(mail[0].ID))
	atts, err := db.ListAgentMessageAttachments(mail[0].ID)
	require.NoError(t, err)
	assert.Len(t, atts, 1)
	assert.Contains(t, agentd.MessageNudgeTextForTest(mail[0].ID), "from the human operator; delivery: inline; answer with: tclaude agent reply "+id)
	rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/messages/"+id, nil)
	assert.Contains(t, rec.Body.String(), `"replyable":true`)
	assert.Contains(t, rec.Body.String(), `"reply_to":"dm:operator"`)

	rec = h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "I see",
		"attachments": []map[string]any{{"name": "b.txt", "data": []byte("b")}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	replies := h.Direct("", "bob", sent)
	require.Len(t, replies, 1)
	assert.Equal(t, "I see", replies[0].Body)
	assert.Len(t, replies[0].Files, 1)
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "x"}).Code)

	// Mail that the operator sent otherwise is still answered nowhere.
	old, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: flowtest.ChatBob, Body: "x", OperatorAuthored: true})
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+strconv.FormatInt(old, 10)+"/reply", map[string]any{"body": "x"}).Code)
}

// Scenario: whoever was written to answers in the thread, whichever of its posts
// they name and although they cannot read the chat.
func TestChatMail_AnswerInTheThread(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	root := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:eve", "body": "q"})
	answer := h.Send(flowtest.ChatEve, map[string]any{"thread": root.ID, "body": "a1"})
	h.Send(flowtest.ChatEve, map[string]any{"thread": answer.ID, "body": "a2"})
	assert.NotZero(t, flowtest.InboxOf(t, flowtest.ChatAnn)[0].ParentID, "the mailbox knows what it answers")

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatRead, db.PermEffectDeny, "test"))
	h.MustPost("", "dm:bob", "hello")
	id := strconv.FormatInt(flowtest.InboxOf(t, flowtest.ChatBob)[0].ID, 10)
	rec := h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "x"})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Scenario: files on a reply to the operator count, and are refused, like all
// files in the chat.
func TestChatMail_ReplyFilesHaveTheChatsLimits(t *testing.T) {
	files := flowtest.NewChatFileFlow(t)
	h := files.ChatFlow
	t.Cleanup(agentd.SetAttachmentLimitsForTest(10, 15))
	h.MustPost("", "dm:bob", "hello")
	id := strconv.FormatInt(flowtest.InboxOf(t, flowtest.ChatBob)[0].ID, 10)
	reply := func() int {
		return h.Call(flowtest.ChatBob, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "x",
			"attachments": []map[string]any{{"name": "b.txt", "data": []byte("123456789")}}}).Code
	}
	assert.Equal(t, http.StatusOK, reply())
	assert.Equal(t, http.StatusRequestEntityTooLarge, reply())
}
