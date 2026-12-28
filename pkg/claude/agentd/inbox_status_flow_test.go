package agentd_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Scenario: an agent asks what waits for it. The list is oldest first, with one line
// for all that is new in a thread, and stays the same until the agent reads something.
// The command that a line names reads it.
func TestInboxStatus_ChatPosts(t *testing.T) {
	h := newChatFlow(t)
	root := h.Say(chatAnn, "the plan")
	h.Send(chatBob, map[string]any{"thread": root.ID, "body": "one"})
	h.MustPost(chatBob, "dm:ann", "just us")
	h.Send(chatBob, map[string]any{"thread": root.ID, "body": "is it two?", "ask": "ann"})
	h.Say(chatBob, "for everybody")

	st, text := h.Status(chatAnn)
	require.Len(t, st.Waiting, 2, text)
	thread, direct := st.Waiting[0], st.Waiting[1]
	assert.Equal(t, "thread", thread.Kind)
	assert.Equal(t, root.ID, thread.Thread)
	assert.Equal(t, 2, thread.Posts)
	assert.True(t, thread.AsksYou)
	assert.Equal(t, "direct", direct.Kind)
	assert.Contains(t, text, root.ID+"  asks you  2 new since ")
	assert.Less(t, strings.Index(text, root.ID), strings.Index(text, "direct with bob"), text)
	require.Len(t, st.Channels, 1)
	assert.Equal(t, "ch:alpha/main", st.Channels[0].Channel)

	_, again := h.Status(chatAnn)
	assert.Equal(t, text, again)
	for _, m := range inboxOf(t, chatAnn) {
		assert.True(t, m.ReadAt.IsZero(), "asking marks nothing as read")
	}

	read, isChat := strings.CutPrefix(thread.Read, "tclaude agent chat ")
	require.True(t, isChat, thread.Read)
	out, errs, rc := h.Cli(chatAnn, strings.Fields(read)...)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "is it two?")
	st, text = h.Status(chatAnn)
	require.Len(t, st.Waiting, 1, text)
	assert.Equal(t, "direct", st.Waiting[0].Kind)
}

// Scenario: the same with the chat switched off, for plain messages. A line is cut
// where the JSON is not.
func TestInboxStatus_ChatOff(t *testing.T) {
	f := newFlow(t)
	h := &chatFlow{T: t, F: f}
	f.HaveGroup("alpha")
	for conv, name := range map[string]string{chatAnn: "ann", chatBob: "bob"} {
		f.HaveConvWithTitle(conv, name)
		f.HaveMember("alpha", conv)
	}
	_, text := h.Status(chatAnn)
	assert.Contains(t, text, "Nothing waits for you.")

	long := strings.Repeat("release ", 20) + "end"
	for _, body := range []map[string]any{{"to": chatAnn, "subject": long, "body": "x"}, {"to": chatAnn, "body": "no subject here"}} {
		rec := postMessage(t, f, chatBob, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	st, text := h.Status(chatAnn)
	require.Len(t, st.Waiting, 2, text)
	assert.Equal(t, long, st.Waiting[0].Subject)
	assert.NotContains(t, text, long)
	assert.Contains(t, text, "bob ("+chatAgentID(t, chatBob)[:len("agt_")+8]+") in alpha: \"release release")
	assert.Contains(t, text, "\"no subject here\"  → ")
	for _, item := range st.Waiting {
		assert.Equal(t, "message", item.Kind)
		require.Len(t, item.Messages, 1)
		assert.Equal(t, fmt.Sprintf("tclaude agent inbox read %d", item.Messages[0]), item.Read)
	}
	assert.Less(t, st.Waiting[0].Messages[0], st.Waiting[1].Messages[0], "oldest first")
	assert.Empty(t, st.Channels)
}

// Scenario: much is new in a channel that is not meant for the agent. It is told in which
// threads, with those that it has to do with first.
func TestInboxStatus_ThreadsOfAChannel(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	mine := h.Say(chatBob, "Which colour?\nA long story")
	task := h.Say(chatBob, "The kettle leaks")
	rec := h.Call(chatAnn, http.MethodPost, "/v1/groups/alpha/taskboard/tasks", map[string]any{"title": "Mend it", "thread": task.ID})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	h.Send(chatAnn, map[string]any{"thread": mine.ID, "body": "blue"})
	_, errs, rc := h.Cli(chatAnn, "read", "--all")
	require.Zero(t, rc, errs)
	_, text := h.Status(chatAnn)
	assert.NotContains(t, text, main)

	h.Send(chatBob, map[string]any{"thread": task.ID, "body": "still"})
	st, text := h.Status(chatAnn)
	require.Len(t, st.Channels, 1, text)
	require.Len(t, st.Channels[0].Threads, 1)
	one := st.Channels[0].Threads[0]
	assert.Equal(t, "The kettle leaks", one.Title)
	assert.NotEmpty(t, one.Task)
	assert.False(t, one.Wrote)
	assert.Contains(t, text, "ch:alpha/main  1 new  → ")
	assert.Contains(t, text, task.ID+"  1 new  your task "+one.Task+"  “The kettle leaks”")

	var last chatSent
	for _, name := range []string{"one", "two", "three"} {
		last = h.Say(chatBob, name)
	}
	h.Send(chatBob, map[string]any{"thread": last.ID, "body": "more"})
	require.Equal(t, http.StatusOK, h.Call(chatBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": last.ID, "name": "The third"}).Code)
	h.Send(chatBob, map[string]any{"thread": mine.ID, "body": "or green"})
	st, text = h.Status(chatAnn)
	require.Len(t, st.Channels[0].Threads, 3)
	assert.Equal(t, 5, st.Channels[0].ThreadCount)
	assert.Equal(t, 2, st.Channels[0].ThreadsWithYou)
	assert.Equal(t, 6, st.Channels[0].Posts)
	assert.Contains(t, text, "ch:alpha/main  6 new in 5 threads, 2 with you in it  → ")
	first := st.Channels[0].Threads[0]
	assert.Equal(t, "Which colour?", first.Title)
	assert.True(t, first.Wrote)
	assert.Contains(t, text, "  2 new  “The third”\n    … and 2 more")
	_, again := h.Status(chatAnn)
	assert.Equal(t, text, again)

	out, errs, rc := h.Cli(chatAnn, strings.Fields(strings.TrimPrefix(one.Read, "tclaude agent chat "))...)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "still")
	// Following the commands, also that of a new first post, one gets to the end of the list.
	for range 5 {
		if st, _ = h.Status(chatAnn); len(st.Channels) == 0 {
			break
		}
		out, errs, rc = h.Cli(chatAnn, strings.Fields(strings.TrimPrefix(st.Channels[0].Threads[0].Read, "tclaude agent chat "))...)
		require.Zero(t, rc, errs)
		assert.NotContains(t, out, "No answers that you have not read")
	}
	assert.Empty(t, st.Channels)
}

// Scenario: an agent comes back after a long time. What it is sent does not grow with the threads
// that are new, nor with how long their first lines are.
func TestInboxStatus_AfterALongTime(t *testing.T) {
	h := newChatFlow(t)
	size := func(threads int) int {
		t.Helper()
		raw, errs, rc := h.Cli(chatAnn, "status", "--json")
		require.Zero(t, rc, errs)
		st, _ := h.Status(chatAnn)
		require.Len(t, st.Channels, 1)
		assert.Equal(t, threads, st.Channels[0].ThreadCount)
		assert.Len(t, st.Channels[0].Threads, 3)
		assert.LessOrEqual(t, len([]rune(st.Channels[0].Threads[0].Title)), 80)
		return len(raw)
	}
	line := strings.Repeat("a long first line ", 40)
	for range 5 {
		h.Say(chatBob, line)
	}
	few := size(5)
	for range 30 {
		h.Say(chatBob, line)
	}
	assert.InDelta(t, few, size(35), 10)
}

// Scenario: Cat may look at Ann's inbox, but hears nothing of a private channel that only Ann and
// Bob are in.
func TestInboxStatus_PrivateChannelOfAnother(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.Private(chatBob, "hush")
	require.Equal(t, http.StatusOK, h.Invite(chatBob, "ch:alpha/hush", "ann"))
	h.MustPost(chatBob, "ch:alpha/hush", "the secret plan")
	h.Say(chatBob, "for everybody")
	_, text := h.Status(chatAnn)
	assert.Contains(t, text, "the secret plan")

	require.NoError(t, db.GrantAgentPermission(chatCat, agentd.PermAgentInboxWatch, "test"))
	raw, errs, rc := h.Cli(chatCat, "status", "--target", chatAnn, "--json")
	require.Zero(t, rc, errs)
	assert.Contains(t, raw, "for everybody")
	assert.NotContains(t, raw, "secret")
	assert.NotContains(t, raw, "hush")
}

// Scenario: Eve uses alpha's channel only by a link. Of its threads she is told those that name
// her, ask her, or answer in hers, and in her own group's channel of all.
func TestInboxStatus_ChannelByALink(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	h.LinkGroups("beta", "alpha", db.LinkModeMembersToMembers)
	hers := h.Send(chatEve, map[string]any{"channel": main, "body": "Which port?"})
	h.Say(chatBob, "for alpha")
	other := h.Say(chatBob, "of alpha's own")
	h.Send(chatAnn, map[string]any{"thread": other.ID, "body": "indeed"})
	h.MustPost("", "ch:beta/main", "for beta")
	st, text := h.Status(chatEve)
	assert.Empty(t, st.Waiting, text)
	require.Len(t, st.Channels, 1, text)
	assert.Equal(t, "ch:beta/main", st.Channels[0].Channel)
	assert.NotContains(t, text, main)

	h.LinkGroups("alpha", "beta", db.LinkModeMembersToMembers) // else Bob may not name her
	named := h.Say(chatBob, "see here @eve")
	asked := h.Send(chatBob, map[string]any{"channel": main, "body": "Done?", "ask": "eve"})
	h.Send(chatBob, map[string]any{"thread": hers.ID, "body": "Port 80."})
	st, text = h.Status(chatEve)
	threads := []string{}
	for _, w := range st.Waiting {
		threads = append(threads, w.Thread)
	}
	assert.Equal(t, []string{named.ID, asked.ID, hers.ID}, threads, text)
	require.Len(t, st.Channels, 1, text)
	assert.NotContains(t, text, other.ID)
	assert.NotContains(t, text, "for alpha")
}
