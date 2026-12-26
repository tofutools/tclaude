package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type chatMailPost struct {
	ID, Thread, Author, Title, Body string
	Cut                             bool
	Earlier                         bool                    `json:"earlier_generation"`
	AlsoTo                          []struct{ Name string } `json:"also_to"`
	Files                           []struct{ Name string }
}

func (h *chatFlow) mail(conv string, body map[string]any) *httptest.ResponseRecorder {
	return h.call(conv, http.MethodPost, "/v1/messages", body)
}

func (h *chatFlow) sentMail(rec *httptest.ResponseRecorder) string {
	h.t.Helper()
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ ID int64 }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return strconv.FormatInt(out.ID, 10)
}

// direct returns the direct messages that conv has with the agent called who:
// the posts, or a thread's answers.
func (h *chatFlow) direct(conv, who, thread string) []chatMailPost {
	h.t.Helper()
	path, name := "/v1/chat/history?channel=dm:"+who, "posts"
	if thread != "" {
		path, name = "/v1/chat/threads?post="+thread, "replies"
	}
	rec := h.call(conv, http.MethodGet, path, nil)
	if rec.Code == http.StatusNotFound {
		return nil
	}
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var raw map[string]json.RawMessage
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &raw))
	var out []chatMailPost
	require.NoError(h.t, json.Unmarshal(raw[name], &out))
	return out
}

func inboxOf(t *testing.T, conv string) []*db.AgentMessage {
	t.Helper()
	got, err := db.ListAgentMessagesForConv(conv, 100)
	require.NoError(t, err)
	return got
}

// Scenario: two agents write each other with message and reply, as always. The
// same is in the chat: a message is a post, a reply is in its thread.
func TestChatMail_MessagesAndReplies(t *testing.T) {
	h := newChatFlow(t)
	first := h.sentMail(h.mail(chatAnn, map[string]any{"to": chatBob, "subject": "Build", "body": "is it green?"}))
	answer := h.sentMail(h.call(chatBob, http.MethodPost, "/v1/messages/"+first+"/reply", map[string]any{"body": "yes"}))
	h.sentMail(h.call(chatAnn, http.MethodPost, "/v1/messages/"+answer+"/reply", map[string]any{"body": "thanks", "subject": "Done"}))
	h.sentMail(h.mail(chatBob, map[string]any{"to": chatAnn, "body": "Re: something else"}))

	posts := h.direct(chatAnn, "bob", "")
	require.Len(t, posts, 2)
	assert.Equal(t, "is it green?", posts[0].Body)
	assert.Equal(t, "Build", posts[0].Title)
	assert.Equal(t, chatAgentID(t, chatAnn), posts[0].Author)
	assert.Equal(t, "Re: something else", posts[1].Body)
	replies := h.direct(chatBob, "ann", posts[0].ID)
	require.Len(t, replies, 2, "a reply to a reply is in the same thread")
	assert.Equal(t, "yes", replies[0].Body)
	assert.Empty(t, replies[0].Title, "Re: is no title")
	assert.Equal(t, "Done", replies[1].Title)

	mail := inboxOf(t, chatAnn)
	require.Len(t, mail, 2, "the mailbox has them as always")
	assert.Equal(t, http.StatusNotFound, h.call(chatEve, http.MethodGet, "/v1/chat/threads?post="+posts[0].ID, nil).Code)

	// Neither goes with the other.
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+posts[0].ID, nil).Code)
	require.Len(t, inboxOf(t, chatBob), 2)
	assert.Equal(t, "is it green?", inboxOf(t, chatBob)[1].Body)
	require.Equal(t, http.StatusOK, h.call(chatBob, http.MethodDelete, "/v1/messages/"+first, nil).Code)
	assert.Len(t, h.direct(chatBob, "ann", posts[0].ID), 2)
}

// Scenario: messages to several, with files, and one that is longer than a
// post can be.
func TestChatMail_CopiesFilesAndLength(t *testing.T) {
	files := newChatFileFlow(t)
	h := files.chatFlow
	h.f.HaveMember("alpha", chatEve)
	rec := h.mail(chatAnn, map[string]any{"to": chatBob, "cc": []string{chatEve}, "body": "for both",
		"attachments": []map[string]any{{"name": "a.txt", "data": []byte("the file")}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), `"error"`)
	toBob, toEve := h.direct(chatAnn, "bob", ""), h.direct(chatAnn, "eve", "")
	require.Len(t, toBob, 1)
	require.Len(t, toEve, 1)
	assert.Equal(t, "eve", toBob[0].AlsoTo[0].Name)
	assert.Equal(t, "bob", toEve[0].AlsoTo[0].Name)
	require.Len(t, toBob[0].Files, 1)

	// The file is there once, and stays as long as the mailbox has it.
	mail := inboxOf(t, chatBob)
	atts, err := db.ListAgentMessageAttachments(mail[0].ID)
	require.NoError(t, err)
	require.Len(t, atts, 1)
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+toBob[0].ID, nil).Code)
	assert.FileExists(t, atts[0].StoragePath)

	// It counts for its sender, with the chat's files, and for nobody else.
	t.Cleanup(agentd.SetAttachmentLimitsForTest(20, 40))
	rec = h.mail(chatAnn, map[string]any{"to": chatBob, "body": "again",
		"attachments": []map[string]any{{"name": "b.txt", "data": []byte("more than ten")}}})
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	files.sentFiles(files.postFiles(chatBob, map[string]any{"channel": "ch:alpha/main"}, chatTestFile{"c.txt", "c"}))

	h.sentMail(h.mail(chatBob, map[string]any{"to": chatAnn, "body": "\x00"}))
	posts := h.direct(chatBob, "ann", "")
	assert.Equal(t, "(blank)", posts[len(posts)-1].Body, "what a message can be, no rule of the chat stops")

	long := strings.Repeat("å", db.ChatPostMaxBytes)
	h.sentMail(h.mail(chatBob, map[string]any{"to": chatAnn, "body": long}))
	assert.Equal(t, long, inboxOf(t, chatAnn)[0].Body)
	posts = h.direct(chatBob, "ann", "")
	last := posts[len(posts)-1]
	assert.True(t, last.Cut)
	assert.Len(t, last.Body, db.ChatPostMaxBytes)
}

// Scenario: the message or its post cannot be stored. Then neither is, and the
// sender hears of it.
func TestChatMail_BothOrNeither(t *testing.T) {
	h := newChatFlow(t)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`CREATE TRIGGER no_posts BEFORE INSERT ON chat_posts BEGIN SELECT RAISE(ABORT, 'no room'); END`)
	require.NoError(t, err)
	rec := h.mail(chatAnn, map[string]any{"to": chatBob, "body": "lost?"})
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "no room")
	assert.Empty(t, inboxOf(t, chatBob))
	_, err = d.Exec(`DROP TRIGGER no_posts`)
	require.NoError(t, err)

	sent := 0
	for ; sent < 100; sent++ {
		if rec = h.mail(chatAnn, map[string]any{"to": chatBob, "body": "more"}); rec.Code != http.StatusOK {
			break
		}
	}
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, "the mailbox is full")
	assert.Len(t, h.direct(chatAnn, "bob", ""), sent)
}

// Scenario: what does not go into the chat, and what does not hinder a message.
func TestChatMail_OnlyBetweenAgents(t *testing.T) {
	h := newChatFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermChatPost, db.PermEffectDeny, "test"))
	h.sentMail(h.mail(chatAnn, map[string]any{"to": chatBob, "body": "the right to message decides"}))
	assert.Len(t, h.direct(chatBob, "ann", ""), 1)

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodPost, "/api/message",
		map[string]any{"from": chatAnn, "to": chatBob, "body": "the operator wrote this"}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, h.direct(chatBob, "ann", ""), 1)
	assert.Len(t, inboxOf(t, chatBob), 2)

	require.NoError(t, config.Save(&config.Config{}))
	before := h.sentMail(h.mail(chatAnn, map[string]any{"to": chatBob, "body": "the chat is off"}))
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}}))
	h.sentMail(h.call(chatBob, http.MethodPost, "/v1/messages/"+before+"/reply", map[string]any{"body": "on again"}))
	posts := h.direct(chatBob, "ann", "")
	require.Len(t, posts, 2)
	assert.Equal(t, "on again", posts[1].Body, "an answer to what is not here starts anew")
}

// Scenario: a message to an earlier generation is among the agent's direct
// messages, and says so. One to an own earlier generation is not in the chat.
func TestChatMail_EarlierGeneration(t *testing.T) {
	h := newChatFlow(t)
	const next = "chat-bob-aaaa-bbbb-cccc-000000000022"
	h.f.HaveConvWithTitle(next, "bob")
	_, err := db.RotateAgentConv(chatBob, next, "reincarnate")
	require.NoError(t, err)
	h.sentMail(h.mail(chatAnn, map[string]any{"to": next, "gen": chatBob, "body": "to the past"}))
	h.sentMail(h.mail(chatAnn, map[string]any{"to": next, "body": "to the head"}))
	posts := h.direct(next, "ann", "")
	require.Len(t, posts, 2)
	assert.True(t, posts[0].Earlier)
	assert.False(t, posts[1].Earlier)
	h.sentMail(h.mail(next, map[string]any{"to": next, "gen": chatBob, "body": "to myself"}))
	channels, err := db.ListChatDirectChannels()
	require.NoError(t, err)
	assert.Len(t, channels, 1)
}

// Scenario: the other agent is away on another machine. The message goes there,
// and is not in the chat, where its answers would be missing.
func TestChatMail_AgentIsAway(t *testing.T) {
	h := newChatFlow(t)
	bob := chatAgentID(t, chatBob)
	const home = "this node" // without federation
	require.NoError(t, db.DepartFederationIdentity(chatBob, home, "elsewhere", "away",
		db.FederationIdentity{Agent: bob, Home: home, Hops: 1, Mail: true, Proofs: map[string]string{home: "nonce"}}))
	id := h.sentMail(h.mail(chatAnn, map[string]any{"to": bob, "body": "good trip"}))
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
	h := newChatFlow(t)
	first := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "is it green?", "key": "k"})
	again := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "is it green?", "key": "k"})
	assert.Equal(t, first.ID, again.ID)
	mail := inboxOf(t, chatBob)
	require.Len(t, mail, 1, "a retry is delivered once")
	assert.Equal(t, "is it green?", mail[0].Body)
	assert.Equal(t, chatAnn, mail[0].FromConv)
	h.sentMail(h.call(chatBob, http.MethodPost, "/v1/messages/"+strconv.FormatInt(mail[0].ID, 10)+"/reply", map[string]any{"body": "yes"}))
	h.send(chatAnn, map[string]any{"thread": first.ID, "body": "good"})
	replies := h.direct(chatAnn, "bob", first.ID)
	require.Len(t, replies, 2)
	assert.Equal(t, "yes", replies[0].Body)
	assert.Equal(t, inboxOf(t, chatAnn)[0].ID, inboxOf(t, chatBob)[0].ParentID, "the mailbox knows what it answers")

	for i := 0; ; i++ {
		require.Less(t, i, 100)
		if rec := h.post(chatAnn, "dm:bob", "more"); rec.Code != http.StatusOK {
			assert.Equal(t, http.StatusTooManyRequests, rec.Code)
			break
		}
	}
	assert.Equal(t, len(inboxOf(t, chatBob)), len(h.direct(chatAnn, "bob", ""))+1, "what the mailbox refuses is not in the chat")
}

// Scenario: the operator writes to an agent in the chat, with a file, and the
// agent answers with reply.
func TestChatMail_OperatorAndAgent(t *testing.T) {
	files := newChatFileFlow(t)
	h := files.chatFlow
	sent, _ := files.sentFiles(files.postFiles("", map[string]any{"channel": "dm:bob", "body": "look at this"}, chatTestFile{"a.txt", "a"}))
	mail := inboxOf(t, chatBob)
	require.Len(t, mail, 1)
	id := strconv.FormatInt(mail[0].ID, 10)
	assert.True(t, db.IsOperatorAgentMessage(mail[0].ID))
	atts, err := db.ListAgentMessageAttachments(mail[0].ID)
	require.NoError(t, err)
	assert.Len(t, atts, 1)
	assert.Contains(t, agentd.MessageNudgeTextForTest(mail[0].ID), "from the human operator; delivery: inline; answer with: tclaude agent reply "+id)
	rec := h.call(chatBob, http.MethodGet, "/v1/messages/"+id, nil)
	assert.Contains(t, rec.Body.String(), `"replyable":true`)
	assert.Contains(t, rec.Body.String(), `"reply_to":"dm:operator"`)

	rec = h.call(chatBob, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "I see",
		"attachments": []map[string]any{{"name": "b.txt", "data": []byte("b")}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	replies := h.direct("", "bob", sent)
	require.Len(t, replies, 1)
	assert.Equal(t, "I see", replies[0].Body)
	assert.Len(t, replies[0].Files, 1)
	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "x"}).Code)

	// Mail that the operator sent otherwise is still answered nowhere.
	old, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: chatBob, Body: "x", OperatorAuthored: true})
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, h.call(chatBob, http.MethodPost, "/v1/messages/"+strconv.FormatInt(old, 10)+"/reply", map[string]any{"body": "x"}).Code)
}

// Scenario: whoever was written to answers in the thread, whichever of its posts
// they name and although they cannot read the chat.
func TestChatMail_AnswerInTheThread(t *testing.T) {
	h := newChatFlowWithCat(t)
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	root := h.send(chatAnn, map[string]any{"channel": "dm:eve", "body": "q"})
	answer := h.send(chatEve, map[string]any{"thread": root.ID, "body": "a1"})
	h.send(chatEve, map[string]any{"thread": answer.ID, "body": "a2"})
	assert.NotZero(t, inboxOf(t, chatAnn)[0].ParentID, "the mailbox knows what it answers")

	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatRead, db.PermEffectDeny, "test"))
	h.mustPost("", "dm:bob", "hello")
	id := strconv.FormatInt(inboxOf(t, chatBob)[0].ID, 10)
	rec := h.call(chatBob, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "x"})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Scenario: files on a reply to the operator count, and are refused, like all
// files in the chat.
func TestChatMail_ReplyFilesHaveTheChatsLimits(t *testing.T) {
	files := newChatFileFlow(t)
	h := files.chatFlow
	t.Cleanup(agentd.SetAttachmentLimitsForTest(10, 15))
	h.mustPost("", "dm:bob", "hello")
	id := strconv.FormatInt(inboxOf(t, chatBob)[0].ID, 10)
	reply := func() int {
		return h.call(chatBob, http.MethodPost, "/v1/messages/"+id+"/reply", map[string]any{"body": "x",
			"attachments": []map[string]any{{"name": "b.txt", "data": []byte("123456789")}}}).Code
	}
	assert.Equal(t, http.StatusOK, reply())
	assert.Equal(t, http.StatusRequestEntityTooLarge, reply())
}
