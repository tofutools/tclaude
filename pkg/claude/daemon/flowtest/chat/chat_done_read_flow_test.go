package chat_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: the operator marks a thread as done that has answers which they never opened.
// It is read then, stays so when it is opened again, and what comes later is only quiet.
func TestChatDone_IsRead(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	own := h.Send("", map[string]any{"channel": main, "body": "which colour?"})
	h.Send(flowtest.ChatAnn, map[string]any{"thread": own.ID, "body": "@operator teal"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": own.ID, "body": "or red"})
	assert.Equal(t, "2 2 threads 1", h.Unread(main))

	h.SetDone("", own.ID, true)
	assert.Empty(t, h.Unread(main))
	assert.Empty(t, h.Quiet(main))
	assert.Zero(t, h.Marks().ForYou)
	h.SetDone("", own.ID, false)
	assert.Empty(t, h.Unread(main), "opened again, nothing of it is new")
	h.SetDone("", own.ID, true)

	late := h.Send(flowtest.ChatAnn, map[string]any{"thread": own.ID, "body": "@operator it is teal now"})
	assert.Equal(t, "0 0", h.Unread(main), "no number, and the channel is not bold")
	assert.Equal(t, map[string]int{own.ID: 1}, h.Quiet(main))
	assert.Zero(t, h.Marks().ForYou)
	post, err := db.GetChatPost(late.ID)
	require.NoError(t, err)
	waits, err := db.ChatPostWaitsUnseen(db.ChatOperator, post)
	require.NoError(t, err)
	assert.False(t, waits, "nothing is pushed")

	// A question opens it, and is as any other.
	h.Send(flowtest.ChatAnn, map[string]any{"thread": own.ID, "body": "or not?", "ask": "operator"})
	assert.Equal(t, "2 2 threads 1", h.Unread(main))
	assert.Empty(t, h.Quiet(main))
	assert.Equal(t, 1, h.Marks().Waiting)
}

// Scenario: an agent marks a thread as done. That reads nothing for the operator, nor does the
// operator's click for an agent.
func TestChatDone_IsReadForWhoDoesIt(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	own := h.Send("", map[string]any{"channel": main, "body": "which colour?"})
	answer := h.Send(flowtest.ChatAnn, map[string]any{"thread": own.ID, "body": "@bob teal?"})
	h.SetDone(flowtest.ChatAnn, own.ID, true)
	assert.Equal(t, "0 0", h.Unread(main))
	assert.Equal(t, map[string]int{own.ID: 1}, h.Quiet(main))
	h.Read(map[string]any{"post": answer.ID})
	assert.Empty(t, h.Quiet(main))

	bob, err := db.AgentIDForConv(flowtest.ChatBob)
	require.NoError(t, err)
	h.SetDone("", own.ID, true)
	post, err := db.GetChatPost(answer.ID)
	require.NoError(t, err)
	unread, err := db.ChatUnreadOf(bob, []string{post.ChannelID})
	require.NoError(t, err)
	if assert.NotNil(t, unread[post.ChannelID]) {
		assert.Equal(t, 1, unread[post.ChannelID].Named, "bob has not seen what names bob")
		assert.Empty(t, unread[post.ChannelID].Quiet)
	}
}

// Scenario: the operator confirms that a thread is done, on whichever device.
func TestChatDone_ConfirmedIsRead(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	own := h.Send("", map[string]any{"channel": main, "body": "paint it"})
	rec := h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": own.ID, "propose": true, "body": "painted"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotEmpty(t, h.Unread(main))
	rec = h.Call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": own.ID, "done": true, "confirm": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, h.Unread(main))
	assert.Empty(t, h.Quiet(main))
}

// Scenario: an agent asks the operator in a channel that they did not open. They mark the thread
// done from the page of what waits for them, so that the question is read with it.
func TestChatDone_ReadsTheFirstPost(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	asked := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which colour?", "ask": "operator"})
	require.Equal(t, "1 1", h.Unread(main))
	h.SetDone("", asked.ID, true)
	assert.Empty(t, h.Quiet(main))
	h.SetDone(flowtest.ChatAnn, asked.ID, false)
	assert.Empty(t, h.Unread(main), "nor is it new again")

	// Mark unread is still what it says.
	h.Read(map[string]any{"post": asked.ID, "unread": true})
	assert.Equal(t, "1 1", h.Unread(main))
	h.Read(map[string]any{"post": asked.ID})

	// All read, but for what names them: also when it began a thread that has answers.
	second := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "@operator look"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": second.ID, "body": "nice"})
	h.Read(map[string]any{"everything": true})
	assert.Equal(t, "2 1", h.Unread(main), "it, and the answer after it")
}

// Scenario: Hide done is on. An answer in a done thread is not said to be hidden, so that the
// posts after it can be read.
func TestChatDone_HiddenIsNotNew(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	own := h.Send("", map[string]any{"channel": main, "body": "which colour?"})
	h.SetDone("", own.ID, true)
	h.Send(flowtest.ChatAnn, map[string]any{"thread": own.ID, "body": "teal"})
	h.Say(flowtest.ChatAnn, "something else")
	post, err := db.GetChatPost(own.ID)
	require.NoError(t, err)
	hidden, _, err := db.ChatHiddenNew(post.ChannelID, db.ChatOperator, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, hidden, "the other post alone, when nothing fits")
}

// Scenario: the marks of a first post, in a channel that the operator never opened: read by its
// thread, marked as unread, and beside other marks that move.
func TestChatRead_FirstPostByItsThread(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	ask := func(text string) (first, answer flowtest.ChatSent) {
		first = h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "@operator " + text})
		return first, h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "same here"})
	}
	unread := func(post string) { h.Read(map[string]any{"post": post, "unread": true}) }
	one, oneAnswer := ask("one")
	h.Read(map[string]any{"post": oneAnswer.ID})
	assert.Empty(t, h.Unread(main))
	two, twoAnswer := ask("two")
	h.Read(map[string]any{"post": twoAnswer.ID})
	unread(two.ID)
	assert.Equal(t, "1 1", h.Unread(main), "the one before it is still read, and so is the answer")
	unread(twoAnswer.ID)
	assert.Equal(t, "2 1", h.Unread(main), "both of the thread are new")
	h.Read(map[string]any{"post": twoAnswer.ID})
	assert.Empty(t, h.Unread(main), "the thread was read again")

	// Something that names them comes before a thread that was read: the channel is marked in part.
	unread(one.ID)
	assert.Equal(t, "2 2", h.Unread(main), "what follows it is new too")
	h.Read(map[string]any{"post": twoAnswer.ID})
	assert.Equal(t, "1 1", h.Unread(main))
	h.Read(map[string]any{"everything": true})
	assert.Equal(t, "1 1", h.Unread(main), "all but the first, which names them: the second stays read")
}
