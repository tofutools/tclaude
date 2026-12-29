package chat_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: the operator starts an agent with a task. The task is a thread in the group's main
// channel, by the operator and for that agent, and the agent is told where it is.
func TestSpawnChat_TheTaskIsAThread(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MayStart(flowtest.ChatAnn)
	out := h.MustSpawn("", map[string]any{"name": "worker", "initial_message": "Paint the shed\nin green"})
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "posted", out.Chat.State)
	assert.Equal(t, "ch:alpha/main", out.Chat.Channel)
	posts := h.StartPosts("", "channel=ch:alpha")
	require.Len(t, posts, 1)
	p := posts[0]
	assert.Equal(t, out.Chat.Thread, p.ID)
	assert.Equal(t, "operator", p.Author)
	assert.Equal(t, "Paint the shed\nin green", p.Body, "word for word, and nothing else")
	assert.Equal(t, &flowtest.StartedFor{ID: out.AgentID, Name: "worker", State: "running"}, p.TaskFor)
	h.F.AssertSpawnInitialPrompt(out.ConvID, "tclaude agent chat thread "+p.ID, 10*time.Second)
	prompt, _ := h.F.World.SpawnInitialPrompt(out.ConvID)
	assert.NotContains(t, prompt, "in green")
	assert.Contains(t, prompt, "one command posts the result and proposes the thread as done: `tclaude agent chat done "+p.ID+" --propose \"the result\"`. Don't post it separately.")
	assert.Contains(t, prompt, "Questions and news for whoever started you: `tclaude agent message ")
	assert.Empty(t, h.F.World.Tmux.Sent(), "the post wakes nobody")

	// By an agent, it is that agent's. The CLI says for whom it is.
	out = h.MustSpawn(flowtest.ChatAnn, map[string]any{"name": "second", "initial_message": "Mow the lawn"})
	posts = h.StartPosts(flowtest.ChatBob, "channel=ch:alpha")
	require.Len(t, posts, 2)
	assert.Equal(t, flowtest.ChatAgentID(t, flowtest.ChatAnn), posts[1].Author)
	stdout, stderr, rc := h.Cli(flowtest.ChatBob, "thread", posts[1].ID)
	require.Zero(t, rc, stderr)
	assert.Contains(t, stdout, "Task for @second ("+out.AgentID+")")
}

// Scenario: a new thread in a channel in no group takes the rights to post there and to let
// agents in, and nothing else opens such a channel.
func TestSpawnChat_InNoGroup(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MayStart(flowtest.ChatAnn)
	h.MayStart(flowtest.ChatBob)
	free := h.MakeChannel("", map[string]any{"name": "release", "no_group": true, "members": []string{flowtest.ChatAgentID(t, flowtest.ChatBob)}})
	task := func(channel string) map[string]any {
		return map[string]any{"name": "w", "initial_message": "do it", "chat_channel": channel}
	}
	out := h.MustSpawn("", task(free.ID))
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "ch:/release", out.Chat.Channel)
	code, _ := h.History(out.ConvID, "channel=ch:/release")
	assert.Equal(t, http.StatusOK, code, "the agent was let in")

	started := len(h.F.ListGroupMembers("alpha"))
	// Ann is not in it, and hears what she hears of one that is not there.
	unread, nowhere := h.Spawn(flowtest.ChatAnn, task("ch:/release")), h.Spawn(flowtest.ChatAnn, task("ch:/nothing"))
	assert.Equal(t, http.StatusNotFound, unread.Code)
	assert.Equal(t, strings.ReplaceAll(nowhere.Raw, "nothing", "release"), unread.Raw)
	// Bob may post there, but not let anybody in. Then it is the other way round.
	assert.Equal(t, http.StatusForbidden, h.Spawn(flowtest.ChatBob, task("ch:/release")).Code)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/chat/admins", map[string]any{"channel": free.ID, "agent": flowtest.ChatAgentID(t, flowtest.ChatBob)}).Code)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, h.Spawn(flowtest.ChatBob, task("ch:/release")).Code)
	assert.Len(t, h.F.ListGroupMembers("alpha"), started, "what is refused starts nobody")
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectGrant, "test"))
	assert.NotNil(t, h.MustSpawn(flowtest.ChatBob, task("ch:/release")).Chat)

	assert.Equal(t, http.StatusBadRequest, h.Spawn("", task("ch:beta/main")).Code, "a group that has nothing to do with it")
	assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": free.ID}).Code, "not for all tasks of a group")
	rec := h.Call("", http.MethodGet, "/v1/chat/places?group=alpha", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), free.ID)
}

// Scenario: where the thread goes: nowhere, another channel, one that cannot be had, and the
// group's own setting.
func TestSpawnChat_Where(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MayStart(flowtest.ChatAnn)
	h.MayStart(flowtest.ChatBob)
	ops := h.Create(flowtest.ChatAnn, "alpha", "ops")
	task := func(more map[string]any) map[string]any {
		body := map[string]any{"name": "w", "initial_message": "do it"}
		for k, v := range more {
			body[k] = v
		}
		return body
	}
	out := h.MustSpawn("", task(map[string]any{"chat_channel": "none"}))
	assert.Nil(t, out.Chat)
	h.F.AssertSpawnInitialPrompt(out.ConvID, "do it", 10*time.Second)
	assert.Nil(t, h.MustSpawn("", map[string]any{"name": "idle"}).Chat, "no task, no thread")
	assert.Equal(t, "ch:alpha/ops", h.MustSpawn(flowtest.ChatAnn, task(map[string]any{"chat_channel": "ops"})).Chat.Channel)

	started := len(h.F.ListGroupMembers("alpha"))
	for _, bad := range []map[string]any{{"chat_channel": "ch:beta/main"}, {"chat_channel": "ch:alpha/nowhere"},
		{"chat_thread": "po_nothing"}, {"chat_channel": ops, "chat_thread": "po_nothing"}} {
		assert.GreaterOrEqual(t, h.Spawn(flowtest.ChatAnn, task(bad)).Code, 400, bad)
	}
	assert.Equal(t, http.StatusBadRequest, h.Spawn("", task(map[string]any{"chat_channel": "ch:beta/main"})).Code, "alpha has no link to beta")

	// Only who may let somebody into a private channel can start an agent there.
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "hush", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, h.Spawn(flowtest.ChatBob, task(map[string]any{"chat_channel": "ch:alpha/hush"})).Code)
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:alpha/hush", "agent": flowtest.ChatAgentID(t, flowtest.ChatBob)}).Code)
	assert.Equal(t, http.StatusForbidden, h.Spawn(flowtest.ChatBob, task(map[string]any{"chat_channel": "ch:alpha/hush"})).Code)
	assert.Len(t, h.F.ListGroupMembers("alpha"), started, "what is refused starts nobody")
	assert.Empty(t, h.StartPosts(flowtest.ChatAnn, "channel=ch:alpha/hush"), "and makes no thread")
	out = h.MustSpawn(flowtest.ChatAnn, task(map[string]any{"chat_channel": "ch:alpha/hush"}))
	code, _ := h.History(out.ConvID, "channel=ch:alpha/hush")
	assert.Equal(t, http.StatusOK, code, "the agent was let in")

	set := func(to string) int {
		return h.Call("", http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": to}).Code
	}
	require.Equal(t, http.StatusOK, set("ops"))
	assert.Equal(t, "ch:alpha/ops", h.MustSpawn("", task(nil)).Chat.Channel)
	require.Equal(t, http.StatusOK, set("none"))
	assert.Nil(t, h.MustSpawn("", task(nil)).Chat)
	assert.GreaterOrEqual(t, set("ch:alpha/nowhere"), 400)

	// Who cannot read the group's channel gets the text directly, and nowhere hears its name.
	rec = h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "veiled", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, http.StatusOK, set("ch:alpha/veiled"))
	out = h.MustSpawn(flowtest.ChatBob, task(nil))
	assert.Equal(t, "direct", out.Chat.State)
	require.NoError(t, db.GrantAgentPermission(flowtest.ChatBob, agentd.PermGroupsSettingsRead, "test"))
	show := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/groups/alpha", nil)
	require.Equal(t, http.StatusOK, show.Code, show.Body.String())
	assert.Contains(t, show.Body.String(), "a channel that you cannot read")
	assert.NotContains(t, show.Body.String()+out.Raw, "veiled")
	require.Equal(t, http.StatusOK, set("none"))

	// Setting it takes the right of that name, and no other.
	asBob := func() int {
		return h.Call(flowtest.ChatBob, http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": "none"}).Code
	}
	require.NoError(t, db.GrantAgentPermission(flowtest.ChatBob, agentd.PermGroupsSettingsDefaultContext, "test"))
	assert.Equal(t, http.StatusForbidden, asBob())
	require.NoError(t, db.GrantAgentPermission(flowtest.ChatBob, agentd.PermGroupsSettingsTaskChannel, "test"))
	assert.Equal(t, http.StatusOK, asBob())

	// With the chat off everything is as it was; who asks for a channel is told.
	require.NoError(t, config.Save(&config.Config{}))
	assert.Nil(t, h.MustSpawn("", task(nil)).Chat)
	out = h.MustSpawn("", task(map[string]any{"chat_channel": "ops"}))
	assert.Equal(t, "direct", out.Chat.State)
	assert.Contains(t, out.Chat.Reason, "the chat is off")
	h.F.AssertSpawnInitialPrompt(out.ConvID, "do it", 10*time.Second)
}

// Scenario: an agent that may spawn into a group that it is not in. That brings no right to
// post there: its agent has the text, until the operator lets it post in the group's channels.
func TestSpawnChat_TheRightToSpawnIsNoRightToPost(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	prev := agentd.SpawnGroupRestriction
	agentd.SpawnGroupRestriction = false
	t.Cleanup(func() { agentd.SpawnGroupRestriction = prev })
	require.NoError(t, db.GrantAgentPermission(flowtest.ChatEve, agentd.PermGroupsMembersSpawn, "test"))
	out := h.MustSpawn(flowtest.ChatEve, map[string]any{"name": "one", "initial_message": "do it"})
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "direct", out.Chat.State)
	h.F.AssertSpawnInitialPrompt(out.ConvID, "do it", 10*time.Second)
	assert.Empty(t, h.StartPosts("", "channel=ch:alpha"))
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatEve, agentd.PermChatPost, db.PermEffectGrant, `{"group":["alpha"]}`, "test"))
	assert.Equal(t, "posted", h.MustSpawn(flowtest.ChatEve, map[string]any{"name": "two", "initial_message": "do it"}).Chat.State)
}

// Scenario: the start fails. The thread stays and says so, whoever started it is told, and
// another agent can be started in it.
func TestSpawnChat_AFailedStartKeepsTheThread(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MayStart(flowtest.ChatAnn)
	h.MustSpawn("", map[string]any{"name": "warm-up"})
	rec := flowtest.RecordSpawnArgs(t)
	rec.Fail = errors.New("cannot run /home/me/secret TOKEN=abc")
	out := h.Spawn(flowtest.ChatAnn, map[string]any{"name": "worker", "initial_message": "Paint the shed"})
	require.GreaterOrEqual(t, out.Code, 400)
	posts := h.StartPosts("", "channel=ch:alpha")
	require.Len(t, posts, 1)
	root := posts[0]
	var refusal agentwire.SpawnRefusal
	require.NoError(t, json.Unmarshal([]byte(out.Raw), &refusal))
	require.NotNil(t, refusal.Chat)
	assert.Equal(t, root.ID, refusal.Chat.Thread)
	assert.NotEmpty(t, refusal.Code)
	assert.NotContains(t, refusal.Error, root.ID, "what a person reads has no words for the API")
	assert.Equal(t, "failed", root.TaskFor.State)
	require.NotNil(t, root.State)
	assert.Equal(t, "failed", root.State.Start.State)
	thread := h.ThreadPosts(root.ID)
	entry := thread[len(thread)-1]
	assert.Equal(t, "tclaude", entry.AuthorName)
	assert.Regexp(t, "^worker couldn't be started: ", entry.Body)
	assert.NotContains(t, entry.Body, "secret")
	assert.NotContains(t, entry.Body, "TOKEN")
	require.Len(t, entry.Mentions, 1)
	assert.Equal(t, flowtest.ChatAgentID(t, flowtest.ChatAnn), entry.Mentions[0].ID)
	require.NotNil(t, entry.Retry, "the operator can try again")
	assert.Equal(t, "worker", entry.Retry.Name)

	seen := max(h.StartPosts("", "channel=ch:alpha")[0].Version, entry.Version)
	rec.Fail = nil
	again := h.MustSpawn(flowtest.ChatAnn, map[string]any{"name": "next", "chat_thread": root.ID})
	assert.Equal(t, root.ID, again.Chat.Thread)
	h.F.AssertSpawnInitialPrompt(again.ConvID, "tclaude agent chat thread "+root.ID, 10*time.Second)
	root = h.StartPosts("", "channel=ch:alpha")[0]
	assert.Equal(t, "worker", root.TaskFor.Name, "what was stays")
	assert.Equal(t, "failed", root.TaskFor.State)
	next := &flowtest.StartedFor{ID: again.AgentID, Name: "next", State: "running"}
	assert.Equal(t, next, root.State.Start, "the mark goes")
	thread = h.ThreadPosts(root.ID)
	for _, p := range thread {
		assert.Nil(t, p.Retry, "another one was started")
	}
	open := h.ThreadPosts(fmt.Sprintf("%s&changed_after=%d", root.ID, seen))
	assert.True(t, slices.ContainsFunc(open, func(p flowtest.StartPost) bool { return p.ID == entry.ID }), "an open thread hears of it")
	assert.Equal(t, next, thread[len(thread)-1].TaskFor)
}

// Scenario: the daemon stopped while an agent was starting. The next one says what came of it.
func TestSpawnChat_ABrokenOffStartIsSettled(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	c, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	start := func(id string) {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: db.ChatOperator, Body: "for " + id, Start: &db.ChatStart{Agent: id, Name: "w"}})
		require.NoError(t, err)
	}
	start(db.NewAgentID())
	h.F.HaveAliveSession(flowtest.ChatBob, "bob", "tclaude-bob", t.TempDir())
	start(flowtest.ChatAgentID(t, flowtest.ChatBob))
	start(flowtest.ChatAgentID(t, flowtest.ChatAnn)) // in its group, but nothing has been seen of its process
	agentd.RunPendingSpawnSweepForTest()
	agentd.RunPendingSpawnSweepForTest()
	posts := h.StartPosts("", "channel=ch:alpha")
	require.Len(t, posts, 3)
	assert.Equal(t, "starting", posts[2].TaskFor.State)
	assert.Equal(t, "failed", posts[0].TaskFor.State)
	assert.Equal(t, 1, posts[0].State.Replies, "said once")
	assert.Equal(t, "running", posts[1].TaskFor.State)
}

// Scenario: a schedule starts an agent. Nobody asked for it just now, so nothing is posted: it
// would stand in the channel in the operator's name, whoever wrote the schedule.
func TestSpawnChat_AScheduleStartsNoThread(t *testing.T) {
	f, job := flowtest.CronSpawnFixture(t, db.CronConcurrencyAllow, 2)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}}))
	require.Equal(t, "spawned", flowtest.RunCronNow(t, f, job.ID))
	h := &flowtest.ChatFlow{T: t, F: f}
	assert.Empty(t, h.StartPosts("", "channel=ch:alpha"))
}

// Scenario: a form asks where the task can go. It gets what the caller may choose.
func TestChatPlaces_WhatTheCallerMayChoose(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Create(flowtest.ChatAnn, "alpha", "ops")
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "hush", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	places := func(conv, group string) (code int, standard string, names []string) {
		rec := h.Call(conv, http.MethodGet, "/v1/chat/places?group="+group, nil)
		var out struct {
			Default string
			Places  []struct {
				ID, Address string
				Linked      bool
			}
		}
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		}
		standard = out.Default
		for _, p := range out.Places {
			name := p.Address
			if p.Linked {
				name += " linked"
			}
			names = append(names, name)
			if p.ID == standard {
				standard = p.Address
			}
		}
		return rec.Code, standard, names
	}
	_, standard, names := places(flowtest.ChatAnn, "alpha")
	assert.Equal(t, "ch:alpha/main", standard)
	assert.Equal(t, []string{"ch:alpha/main", "ch:alpha/hush", "ch:alpha/ops"}, names)
	_, _, names = places(flowtest.ChatBob, "alpha")
	assert.Equal(t, []string{"ch:alpha/main", "ch:alpha/ops"}, names, "not the private one")
	code, _, _ := places(flowtest.ChatEve, "alpha")
	assert.Equal(t, http.StatusNotFound, code)
	code, _, _ = places("", "nowhere")
	assert.Equal(t, http.StatusNotFound, code)

	a, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	b, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	_, err = db.InsertAgentGroupLink(a.ID, b.ID, db.LinkModeMembersToMembers, "", true)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": "none"}).Code)
	_, standard, names = places("", "alpha")
	assert.Equal(t, "none", standard)
	assert.Contains(t, names, "ch:beta/main linked")
}

// Scenario: the form finds an open thread of the group by its name or its first line.
func TestChatPlaces_FindsThreads(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Create(flowtest.ChatAnn, "alpha", "ops")
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "hush", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	thread := func(conv, channel, body string) string {
		id := h.Send(conv, map[string]any{"channel": channel, "body": body}).ID
		h.Send(conv, map[string]any{"thread": id, "body": "an answer about zebras"})
		return id
	}
	shed := thread(flowtest.ChatAnn, "ch:alpha/main", "Paint the *Shed*\nin a shade of crimson")
	named := thread(flowtest.ChatAnn, "ch:alpha/ops", "Something else")
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": named, "name": "Release the shed"}).Code)
	hush := thread(flowtest.ChatAnn, "ch:alpha/hush", "A hushed shed")
	done := thread(flowtest.ChatAnn, "ch:alpha/main", "A finished shed")
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": done, "done": true}).Code)
	h.MustPost(flowtest.ChatAnn, "ch:alpha/main", "A shed that nobody answered")

	find := func(conv, q string) (ids, titles []string, more bool) {
		rec := h.Call(conv, http.MethodGet, "/v1/chat/places/threads?"+url.Values{"group": {"alpha"}, "q": {q}}.Encode(), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Threads []struct{ ID, Title string }
			More    bool
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		for _, one := range out.Threads {
			ids, titles = append(ids, one.ID), append(titles, one.Title)
		}
		return ids, titles, out.More
	}
	ids, titles, more := find(flowtest.ChatAnn, "")
	assert.Equal(t, []string{hush, named, shed}, ids, "the newest first, open ones only")
	assert.Equal(t, []string{"A hushed shed", "Release the shed", "Paint the *Shed*"}, titles)
	assert.False(t, more)
	ids, _, _ = find(flowtest.ChatBob, "SHED")
	assert.Equal(t, []string{named, shed}, ids, "not in a private channel that he is not in")
	ids, _, _ = find(flowtest.ChatAnn, "shed paint")
	assert.Equal(t, []string{shed}, ids)
	ids, _, _ = find(flowtest.ChatAnn, shed)
	assert.Equal(t, []string{shed}, ids, "by its id")
	ids, _, _ = find(flowtest.ChatAnn, done)
	assert.Equal(t, []string{done}, ids, "so also a done one, to show its name")
	ids, _, _ = find(flowtest.ChatBob, hush)
	assert.Empty(t, ids)
	for _, q := range []string{"crimson", "zebras", "something"} {
		ids, _, _ = find(flowtest.ChatAnn, q)
		assert.Empty(t, ids, "%s stands elsewhere in it", q)
	}
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/places/threads?group=alpha", nil).Code)

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatRead, db.PermEffectDeny, "test"))
	for _, q := range []string{"", "shed", shed} {
		rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/places/threads?"+url.Values{"group": {"alpha"}, "q": {q}}.Encode(), nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, "who must not read is told no names, though he may post")
	}
	fence := thread(flowtest.ChatAnn, "ch:alpha/main", "```go\nfmt.Println()\n```\nWhy does it print")
	_, titles, _ = find(flowtest.ChatAnn, fence)
	assert.Equal(t, []string{"fmt.Println()"}, titles)

	for range 9 {
		thread(flowtest.ChatAnn, "ch:alpha/main", "One of many")
	}
	ids, _, more = find(flowtest.ChatAnn, "")
	assert.Len(t, ids, 10)
	assert.True(t, more)
}

// Scenario: an agent in a sandbox that keeps it from the daemon could not follow a pointer to
// the chat. It gets its task directly, and starting it in a thread is refused.
func TestSpawnChat_AnAgentThatCannotRunTclaudeGetsItsTask(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MayStart(flowtest.ChatAnn)
	for _, mode := range []string{harness.SandboxReadOnly, harness.SandboxWorkspaceWrite} {
		out := h.MustSpawn("", map[string]any{"name": mode, "harness": "codex", "sandbox": mode, "initial_message": "Paint the shed"})
		require.NotNil(t, out.Chat, out.Raw)
		assert.Equal(t, "direct", out.Chat.State, mode)
		assert.Contains(t, out.Chat.Reason, "cannot run tclaude")
	}
	assert.Empty(t, h.StartPosts("", "channel=ch:alpha"))
	out := h.MustSpawn("", map[string]any{"name": "managed", "harness": "codex", "sandbox": harness.SandboxManagedProfile, "initial_message": "Paint the shed"})
	require.Equal(t, "posted", out.Chat.State, out.Raw)
	refused := h.Spawn("", map[string]any{"name": "again", "harness": "codex", "sandbox": harness.SandboxReadOnly, "chat_thread": out.Chat.Thread})
	assert.Equal(t, http.StatusBadRequest, refused.Code, refused.Raw)
}

// Scenario: the operator attaches files in the form. They are on the post with the task, and the
// agent is told to take them from there. What the dashboard did not upload is never read.
func TestSpawnChat_AttachedFilesAreOnThePost(t *testing.T) {
	h := flowtest.NewChatFileFlow(t)
	h.MayStart(flowtest.ChatAnn)
	h.Upload("one", "shot.png")
	h.Upload("two", "notes.md")
	shot, notes := filepath.Join(h.Staging, "one", "shot.png"), filepath.Join(h.Staging, "two", "notes.md")
	agentd.RegisterDaemonStagedAttachmentForTest(shot)
	agentd.RegisterDaemonStagedAttachmentForTest(notes)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("secret"), 0o600))
	thread := func(id string) string {
		return h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/threads?post="+id, nil).Body.String()
	}
	prompt := func(out flowtest.StartAnswer, has string) string {
		h.F.AssertSpawnInitialPrompt(out.ConvID, has, 10*time.Second)
		p, _ := h.F.World.SpawnInitialPrompt(out.ConvID)
		return p
	}

	out := h.MustSpawn("", map[string]any{"name": "one", "initial_message": "Look at this", "attachments": []string{shot, notes}})
	require.Equal(t, "posted", out.Chat.State, out.Raw)
	assert.Contains(t, thread(out.Chat.Post), `"filename":"shot.png"`)
	assert.Contains(t, thread(out.Chat.Post), `"filename":"notes.md"`)
	assert.NotContains(t, prompt(out, "tclaude agent chat files "+out.Chat.Post), shot, "not a second time")
	assert.FileExists(t, shot, "the form can be sent again")

	only := h.MustSpawn("", map[string]any{"name": "two", "attachments": []string{shot}})
	require.NotNil(t, only.Chat, only.Raw)
	assert.Equal(t, "posted", only.Chat.State, "files alone are a task")
	assert.Contains(t, thread(only.Chat.Post), `"filename":"shot.png"`)

	stored := h.InStore()
	other := h.MustSpawn("", map[string]any{"name": "three", "initial_message": "Read it", "attachments": []string{shot, secret}})
	assert.NotContains(t, thread(other.Chat.Post), "filename")
	prompt(other, secret)
	mine := h.MustSpawn(flowtest.ChatAnn, map[string]any{"name": "four", "initial_message": "Read it", "attachments": []string{shot}})
	assert.NotContains(t, thread(mine.Chat.Post), "filename", "an agent only names a path")
	prompt(mine, shot)
	direct := h.MustSpawn("", map[string]any{"name": "five", "initial_message": "Read it", "chat_channel": "none", "attachments": []string{shot}})
	prompt(direct, shot)
	photo := h.MustSpawn("", map[string]any{"name": "six", "initial_message": "", "chat_channel": "none", "attachments": []string{shot}})
	assert.NotContains(t, prompt(photo, "Your task is in the attached files"), "wait for the first instruction")
	prompt(photo, shot)
	assert.Equal(t, stored, h.InStore())
}

// Scenario: whether an agent can run tclaude depends on the operator's settings. By default it
// gets its task directly; whoever names a place gets the thread. Where no thread was wanted,
// nothing is said of one.
func TestSpawnChat_AnAgentThatPerhapsRunsTclaude(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	ask := map[string]any{"name": "one", "approval": "dontAsk", "sandbox": "off", "initial_message": "Paint the shed"}
	out := h.MustSpawn("", ask)
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "direct", out.Chat.State)
	assert.Contains(t, out.Chat.Reason, "your settings")
	ask["name"], ask["chat_channel"] = "two", "ch:alpha/main"
	named := h.MustSpawn("", ask)
	require.Equal(t, "posted", named.Chat.State, named.Raw)
	delete(ask, "chat_channel")
	ask["name"], ask["chat_thread"] = "three", named.Chat.Thread
	assert.Equal(t, "posted", h.MustSpawn("", ask).Chat.State)

	raw := map[string]any{"name": "four", "harness": "codex", "sandbox": harness.SandboxReadOnly, "initial_message": "Paint the shed", "chat_channel": "none"}
	assert.Nil(t, h.MustSpawn("", raw).Chat)
}
