package agentd_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

type startedFor struct{ ID, Name, State, Why string }

type startPost struct {
	ID, Author, Body, Source string
	Mentions                 []struct{ ID string }
	AuthorName               string      `json:"author_name"`
	TaskFor                  *startedFor `json:"task_for"`
	Retry                    *struct{ Name, Profile string }
	Version                  int64
	State                    *struct {
		Replies int
		Start   *startedFor
	}
}

type startAnswer struct {
	Code    int
	Raw     string
	ConvID  string           `json:"conv_id"`
	AgentID string           `json:"agent_id"`
	Chat    *agent.SpawnChat `json:"chat"`
}

// spawn starts an agent in alpha as conv, "" for the operator.
func (h *chatFlow) spawn(conv string, body map[string]any) (out startAnswer) {
	h.t.Helper()
	f := h.f.AsHuman()
	if conv != "" {
		f = h.f.AsAgent(conv)
	}
	resp := f.SpawnWith("alpha", body)
	_ = json.Unmarshal(resp.Raw, &out)
	out.Code, out.Raw = resp.Code, string(resp.Raw)
	return out
}

func (h *chatFlow) mustSpawn(conv string, body map[string]any) startAnswer {
	h.t.Helper()
	out := h.spawn(conv, body)
	require.Equal(h.t, http.StatusOK, out.Code, out.Raw)
	return out
}

func (h *chatFlow) startPosts(conv, query string) []startPost {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/history?"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Posts []startPost }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Posts
}

// threadPosts are the answers in a thread.
func (h *chatFlow) threadPosts(id string) []startPost {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/threads?post="+id, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Replies []startPost }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(h.t, out.Replies, rec.Body.String())
	return out.Replies
}

func (h *chatFlow) mayStart(conv string) {
	h.t.Helper()
	require.NoError(h.t, db.GrantAgentPermission(conv, agentd.PermGroupsMembersSpawn, "test"))
}

// Scenario: the operator starts an agent with a task. The task is a thread in the group's main
// channel, by the operator and for that agent, and the agent is told where it is.
func TestSpawnChat_TheTaskIsAThread(t *testing.T) {
	h := newChatFlow(t)
	h.mayStart(chatAnn)
	out := h.mustSpawn("", map[string]any{"name": "worker", "initial_message": "Paint the shed\nin green"})
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "posted", out.Chat.State)
	assert.Equal(t, "ch:alpha/main", out.Chat.Channel)
	posts := h.startPosts("", "channel=ch:alpha")
	require.Len(t, posts, 1)
	p := posts[0]
	assert.Equal(t, out.Chat.Thread, p.ID)
	assert.Equal(t, "operator", p.Author)
	assert.Equal(t, "Paint the shed\nin green", p.Body, "word for word, and nothing else")
	assert.Equal(t, &startedFor{ID: out.AgentID, Name: "worker", State: "running"}, p.TaskFor)
	h.f.AssertSpawnInitialPrompt(out.ConvID, "tclaude agent chat thread "+p.ID, 10*time.Second)
	prompt, _ := h.f.World.SpawnInitialPrompt(out.ConvID)
	assert.NotContains(t, prompt, "in green")
	assert.Contains(t, prompt, "one command posts the result and proposes the thread as done: `tclaude agent chat done "+p.ID+" --propose \"the result\"`. Don't post it separately.")
	assert.Contains(t, prompt, "Questions and news for whoever started you: `tclaude agent message ")
	assert.Empty(t, h.f.World.Tmux.Sent(), "the post wakes nobody")

	// By an agent, it is that agent's. The CLI says for whom it is.
	out = h.mustSpawn(chatAnn, map[string]any{"name": "second", "initial_message": "Mow the lawn"})
	posts = h.startPosts(chatBob, "channel=ch:alpha")
	require.Len(t, posts, 2)
	assert.Equal(t, chatAgentID(t, chatAnn), posts[1].Author)
	stdout, stderr, rc := h.cli(chatBob, "thread", posts[1].ID)
	require.Zero(t, rc, stderr)
	assert.Contains(t, stdout, "Task for @second ("+out.AgentID+")")
}

// Scenario: a new thread in a channel in no group takes the rights to post there and to let
// agents in, and nothing else opens such a channel.
func TestSpawnChat_InNoGroup(t *testing.T) {
	h := newChatFlow(t)
	h.mayStart(chatAnn)
	h.mayStart(chatBob)
	free := h.makeChannel("", map[string]any{"name": "release", "no_group": true, "members": []string{chatAgentID(t, chatBob)}})
	task := func(channel string) map[string]any {
		return map[string]any{"name": "w", "initial_message": "do it", "chat_channel": channel}
	}
	out := h.mustSpawn("", task(free.ID))
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "ch:/release", out.Chat.Channel)
	code, _ := h.history(out.ConvID, "channel=ch:/release")
	assert.Equal(t, http.StatusOK, code, "the agent was let in")

	started := len(h.f.ListGroupMembers("alpha"))
	// Ann is not in it, and hears what she hears of one that is not there.
	unread, nowhere := h.spawn(chatAnn, task("ch:/release")), h.spawn(chatAnn, task("ch:/nothing"))
	assert.Equal(t, http.StatusNotFound, unread.Code)
	assert.Equal(t, strings.ReplaceAll(nowhere.Raw, "nothing", "release"), unread.Raw)
	// Bob may post there, but not let anybody in. Then it is the other way round.
	assert.Equal(t, http.StatusForbidden, h.spawn(chatBob, task("ch:/release")).Code)
	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/chat/admins", map[string]any{"channel": free.ID, "agent": chatAgentID(t, chatBob)}).Code)
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, h.spawn(chatBob, task("ch:/release")).Code)
	assert.Len(t, h.f.ListGroupMembers("alpha"), started, "what is refused starts nobody")
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatPost, db.PermEffectGrant, "test"))
	assert.NotNil(t, h.mustSpawn(chatBob, task("ch:/release")).Chat)

	assert.Equal(t, http.StatusBadRequest, h.spawn("", task("ch:beta/main")).Code, "a group that has nothing to do with it")
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": free.ID}).Code, "not for all tasks of a group")
	rec := h.call("", http.MethodGet, "/v1/chat/places?group=alpha", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), free.ID)
}

// Scenario: where the thread goes: nowhere, another channel, one that cannot be had, and the
// group's own setting.
func TestSpawnChat_Where(t *testing.T) {
	h := newChatFlow(t)
	h.mayStart(chatAnn)
	h.mayStart(chatBob)
	ops := h.create(chatAnn, "alpha", "ops")
	task := func(more map[string]any) map[string]any {
		body := map[string]any{"name": "w", "initial_message": "do it"}
		for k, v := range more {
			body[k] = v
		}
		return body
	}
	out := h.mustSpawn("", task(map[string]any{"chat_channel": "none"}))
	assert.Nil(t, out.Chat)
	h.f.AssertSpawnInitialPrompt(out.ConvID, "do it", 10*time.Second)
	assert.Nil(t, h.mustSpawn("", map[string]any{"name": "idle"}).Chat, "no task, no thread")
	assert.Equal(t, "ch:alpha/ops", h.mustSpawn(chatAnn, task(map[string]any{"chat_channel": "ops"})).Chat.Channel)

	started := len(h.f.ListGroupMembers("alpha"))
	for _, bad := range []map[string]any{{"chat_channel": "ch:beta/main"}, {"chat_channel": "ch:alpha/nowhere"},
		{"chat_thread": "po_nothing"}, {"chat_channel": ops, "chat_thread": "po_nothing"}} {
		assert.GreaterOrEqual(t, h.spawn(chatAnn, task(bad)).Code, 400, bad)
	}
	assert.Equal(t, http.StatusBadRequest, h.spawn("", task(map[string]any{"chat_channel": "ch:beta/main"})).Code, "alpha has no link to beta")

	// Only who may let somebody into a private channel can start an agent there.
	rec := h.call(chatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "hush", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, h.spawn(chatBob, task(map[string]any{"chat_channel": "ch:alpha/hush"})).Code)
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:alpha/hush", "agent": chatAgentID(t, chatBob)}).Code)
	assert.Equal(t, http.StatusForbidden, h.spawn(chatBob, task(map[string]any{"chat_channel": "ch:alpha/hush"})).Code)
	assert.Len(t, h.f.ListGroupMembers("alpha"), started, "what is refused starts nobody")
	assert.Empty(t, h.startPosts(chatAnn, "channel=ch:alpha/hush"), "and makes no thread")
	out = h.mustSpawn(chatAnn, task(map[string]any{"chat_channel": "ch:alpha/hush"}))
	code, _ := h.history(out.ConvID, "channel=ch:alpha/hush")
	assert.Equal(t, http.StatusOK, code, "the agent was let in")

	set := func(to string) int {
		return h.call("", http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": to}).Code
	}
	require.Equal(t, http.StatusOK, set("ops"))
	assert.Equal(t, "ch:alpha/ops", h.mustSpawn("", task(nil)).Chat.Channel)
	require.Equal(t, http.StatusOK, set("none"))
	assert.Nil(t, h.mustSpawn("", task(nil)).Chat)
	assert.GreaterOrEqual(t, set("ch:alpha/nowhere"), 400)

	// Who cannot read the group's channel gets the text directly, and nowhere hears its name.
	rec = h.call(chatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "veiled", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, http.StatusOK, set("ch:alpha/veiled"))
	out = h.mustSpawn(chatBob, task(nil))
	assert.Equal(t, "direct", out.Chat.State)
	require.NoError(t, db.GrantAgentPermission(chatBob, agentd.PermGroupsSettingsRead, "test"))
	show := h.call(chatBob, http.MethodGet, "/v1/groups/alpha", nil)
	require.Equal(t, http.StatusOK, show.Code, show.Body.String())
	assert.Contains(t, show.Body.String(), "a channel that you cannot read")
	assert.NotContains(t, show.Body.String()+out.Raw, "veiled")
	require.Equal(t, http.StatusOK, set("none"))

	// Setting it takes the right of that name, and no other.
	asBob := func() int {
		return h.call(chatBob, http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": "none"}).Code
	}
	require.NoError(t, db.GrantAgentPermission(chatBob, agentd.PermGroupsSettingsDefaultContext, "test"))
	assert.Equal(t, http.StatusForbidden, asBob())
	require.NoError(t, db.GrantAgentPermission(chatBob, agentd.PermGroupsSettingsTaskChannel, "test"))
	assert.Equal(t, http.StatusOK, asBob())

	// With the chat off everything is as it was; who asks for a channel is told.
	require.NoError(t, config.Save(&config.Config{}))
	assert.Nil(t, h.mustSpawn("", task(nil)).Chat)
	out = h.mustSpawn("", task(map[string]any{"chat_channel": "ops"}))
	assert.Equal(t, "direct", out.Chat.State)
	assert.Contains(t, out.Chat.Reason, "the chat is off")
	h.f.AssertSpawnInitialPrompt(out.ConvID, "do it", 10*time.Second)
}

// Scenario: an agent that may spawn into a group that it is not in. That brings no right to
// post there: its agent has the text, until the operator lets it post in the group's channels.
func TestSpawnChat_TheRightToSpawnIsNoRightToPost(t *testing.T) {
	h := newChatFlow(t)
	prev := agentd.SpawnGroupRestriction
	agentd.SpawnGroupRestriction = false
	t.Cleanup(func() { agentd.SpawnGroupRestriction = prev })
	require.NoError(t, db.GrantAgentPermission(chatEve, agentd.PermGroupsMembersSpawn, "test"))
	out := h.mustSpawn(chatEve, map[string]any{"name": "one", "initial_message": "do it"})
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "direct", out.Chat.State)
	h.f.AssertSpawnInitialPrompt(out.ConvID, "do it", 10*time.Second)
	assert.Empty(t, h.startPosts("", "channel=ch:alpha"))
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(chatEve, agentd.PermChatPost, db.PermEffectGrant, `{"group":["alpha"]}`, "test"))
	assert.Equal(t, "posted", h.mustSpawn(chatEve, map[string]any{"name": "two", "initial_message": "do it"}).Chat.State)
}

// Scenario: the start fails. The thread stays and says so, whoever started it is told, and
// another agent can be started in it.
func TestSpawnChat_AFailedStartKeepsTheThread(t *testing.T) {
	h := newChatFlow(t)
	h.mayStart(chatAnn)
	h.mustSpawn("", map[string]any{"name": "warm-up"})
	rec := recordSpawnArgs(t)
	rec.fail = errors.New("cannot run /home/me/secret TOKEN=abc")
	out := h.spawn(chatAnn, map[string]any{"name": "worker", "initial_message": "Paint the shed"})
	require.GreaterOrEqual(t, out.Code, 400)
	posts := h.startPosts("", "channel=ch:alpha")
	require.Len(t, posts, 1)
	root := posts[0]
	var refusal agent.SpawnRefusal
	require.NoError(t, json.Unmarshal([]byte(out.Raw), &refusal))
	require.NotNil(t, refusal.Chat)
	assert.Equal(t, root.ID, refusal.Chat.Thread)
	assert.NotEmpty(t, refusal.Code)
	assert.NotContains(t, refusal.Error, root.ID, "what a person reads has no words for the API")
	assert.Equal(t, "failed", root.TaskFor.State)
	require.NotNil(t, root.State)
	assert.Equal(t, "failed", root.State.Start.State)
	thread := h.threadPosts(root.ID)
	entry := thread[len(thread)-1]
	assert.Equal(t, "tclaude", entry.AuthorName)
	assert.Regexp(t, "^worker couldn't be started: ", entry.Body)
	assert.NotContains(t, entry.Body, "secret")
	assert.NotContains(t, entry.Body, "TOKEN")
	require.Len(t, entry.Mentions, 1)
	assert.Equal(t, chatAgentID(t, chatAnn), entry.Mentions[0].ID)
	require.NotNil(t, entry.Retry, "the operator can try again")
	assert.Equal(t, "worker", entry.Retry.Name)

	seen := max(h.startPosts("", "channel=ch:alpha")[0].Version, entry.Version)
	rec.fail = nil
	again := h.mustSpawn(chatAnn, map[string]any{"name": "next", "chat_thread": root.ID})
	assert.Equal(t, root.ID, again.Chat.Thread)
	h.f.AssertSpawnInitialPrompt(again.ConvID, "tclaude agent chat thread "+root.ID, 10*time.Second)
	root = h.startPosts("", "channel=ch:alpha")[0]
	assert.Equal(t, "worker", root.TaskFor.Name, "what was stays")
	assert.Equal(t, "failed", root.TaskFor.State)
	next := &startedFor{ID: again.AgentID, Name: "next", State: "running"}
	assert.Equal(t, next, root.State.Start, "the mark goes")
	thread = h.threadPosts(root.ID)
	for _, p := range thread {
		assert.Nil(t, p.Retry, "another one was started")
	}
	open := h.threadPosts(fmt.Sprintf("%s&changed_after=%d", root.ID, seen))
	assert.True(t, slices.ContainsFunc(open, func(p startPost) bool { return p.ID == entry.ID }), "an open thread hears of it")
	assert.Equal(t, next, thread[len(thread)-1].TaskFor)
}

// Scenario: the daemon stopped while an agent was starting. The next one says what came of it.
func TestSpawnChat_ABrokenOffStartIsSettled(t *testing.T) {
	h := newChatFlow(t)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	c, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	start := func(id string) {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: db.ChatOperator, Body: "for " + id, Start: &db.ChatStart{Agent: id, Name: "w"}})
		require.NoError(t, err)
	}
	start(db.NewAgentID())
	h.f.HaveAliveSession(chatBob, "bob", "tclaude-bob", t.TempDir())
	start(chatAgentID(t, chatBob))
	start(chatAgentID(t, chatAnn)) // in its group, but nothing has been seen of its process
	agentd.RunPendingSpawnSweepForTest()
	agentd.RunPendingSpawnSweepForTest()
	posts := h.startPosts("", "channel=ch:alpha")
	require.Len(t, posts, 3)
	assert.Equal(t, "starting", posts[2].TaskFor.State)
	assert.Equal(t, "failed", posts[0].TaskFor.State)
	assert.Equal(t, 1, posts[0].State.Replies, "said once")
	assert.Equal(t, "running", posts[1].TaskFor.State)
}

// Scenario: a schedule starts an agent. Nobody asked for it just now, so nothing is posted: it
// would stand in the channel in the operator's name, whoever wrote the schedule.
func TestSpawnChat_AScheduleStartsNoThread(t *testing.T) {
	f, job := cronSpawnFixture(t, db.CronConcurrencyAllow, 2)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}}))
	require.Equal(t, "spawned", runCronNow(t, f, job.ID))
	h := &chatFlow{t, f}
	assert.Empty(t, h.startPosts("", "channel=ch:alpha"))
}

// Scenario: a form asks where the task can go. It gets what the caller may choose.
func TestChatPlaces_WhatTheCallerMayChoose(t *testing.T) {
	h := newChatFlow(t)
	h.create(chatAnn, "alpha", "ops")
	rec := h.call(chatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "hush", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	places := func(conv, group string) (code int, standard string, names []string) {
		rec := h.call(conv, http.MethodGet, "/v1/chat/places?group="+group, nil)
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
	_, standard, names := places(chatAnn, "alpha")
	assert.Equal(t, "ch:alpha/main", standard)
	assert.Equal(t, []string{"ch:alpha/main", "ch:alpha/hush", "ch:alpha/ops"}, names)
	_, _, names = places(chatBob, "alpha")
	assert.Equal(t, []string{"ch:alpha/main", "ch:alpha/ops"}, names, "not the private one")
	code, _, _ := places(chatEve, "alpha")
	assert.Equal(t, http.StatusNotFound, code)
	code, _, _ = places("", "nowhere")
	assert.Equal(t, http.StatusNotFound, code)

	a, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	b, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	_, err = db.InsertAgentGroupLink(a.ID, b.ID, db.LinkModeMembersToMembers, "", true)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, h.call("", http.MethodPatch, "/v1/groups/alpha", map[string]any{"chat_start_channel": "none"}).Code)
	_, standard, names = places("", "alpha")
	assert.Equal(t, "none", standard)
	assert.Contains(t, names, "ch:beta/main linked")
}

// Scenario: an agent in a sandbox that keeps it from the daemon could not follow a pointer to
// the chat. It gets its task directly, and starting it in a thread is refused.
func TestSpawnChat_AnAgentThatCannotRunTclaudeGetsItsTask(t *testing.T) {
	h := newChatFlow(t)
	h.mayStart(chatAnn)
	for _, mode := range []string{harness.SandboxReadOnly, harness.SandboxWorkspaceWrite} {
		out := h.mustSpawn("", map[string]any{"name": mode, "harness": "codex", "sandbox": mode, "initial_message": "Paint the shed"})
		require.NotNil(t, out.Chat, out.Raw)
		assert.Equal(t, "direct", out.Chat.State, mode)
		assert.Contains(t, out.Chat.Reason, "cannot run tclaude")
	}
	assert.Empty(t, h.startPosts("", "channel=ch:alpha"))
	out := h.mustSpawn("", map[string]any{"name": "managed", "harness": "codex", "sandbox": harness.SandboxManagedProfile, "initial_message": "Paint the shed"})
	require.Equal(t, "posted", out.Chat.State, out.Raw)
	refused := h.spawn("", map[string]any{"name": "again", "harness": "codex", "sandbox": harness.SandboxReadOnly, "chat_thread": out.Chat.Thread})
	assert.Equal(t, http.StatusBadRequest, refused.Code, refused.Raw)
}

// Scenario: the operator attaches files in the form. They are on the post with the task, and the
// agent is told to take them from there. What the dashboard did not upload is never read.
func TestSpawnChat_AttachedFilesAreOnThePost(t *testing.T) {
	h := newChatFileFlow(t)
	h.mayStart(chatAnn)
	h.upload("one", "shot.png")
	h.upload("two", "notes.md")
	shot, notes := filepath.Join(h.staging, "one", "shot.png"), filepath.Join(h.staging, "two", "notes.md")
	agentd.RegisterDaemonStagedAttachmentForTest(shot)
	agentd.RegisterDaemonStagedAttachmentForTest(notes)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("secret"), 0o600))
	thread := func(id string) string {
		return h.call(chatBob, http.MethodGet, "/v1/chat/threads?post="+id, nil).Body.String()
	}
	prompt := func(out startAnswer, has string) string {
		h.f.AssertSpawnInitialPrompt(out.ConvID, has, 10*time.Second)
		p, _ := h.f.World.SpawnInitialPrompt(out.ConvID)
		return p
	}

	out := h.mustSpawn("", map[string]any{"name": "one", "initial_message": "Look at this", "attachments": []string{shot, notes}})
	require.Equal(t, "posted", out.Chat.State, out.Raw)
	assert.Contains(t, thread(out.Chat.Post), `"filename":"shot.png"`)
	assert.Contains(t, thread(out.Chat.Post), `"filename":"notes.md"`)
	assert.NotContains(t, prompt(out, "tclaude agent chat files "+out.Chat.Post), shot, "not a second time")
	assert.FileExists(t, shot, "the form can be sent again")

	only := h.mustSpawn("", map[string]any{"name": "two", "attachments": []string{shot}})
	require.NotNil(t, only.Chat, only.Raw)
	assert.Equal(t, "posted", only.Chat.State, "files alone are a task")
	assert.Contains(t, thread(only.Chat.Post), `"filename":"shot.png"`)

	stored := h.inStore()
	other := h.mustSpawn("", map[string]any{"name": "three", "initial_message": "Read it", "attachments": []string{shot, secret}})
	assert.NotContains(t, thread(other.Chat.Post), "filename")
	prompt(other, secret)
	mine := h.mustSpawn(chatAnn, map[string]any{"name": "four", "initial_message": "Read it", "attachments": []string{shot}})
	assert.NotContains(t, thread(mine.Chat.Post), "filename", "an agent only names a path")
	prompt(mine, shot)
	direct := h.mustSpawn("", map[string]any{"name": "five", "initial_message": "Read it", "chat_channel": "none", "attachments": []string{shot}})
	prompt(direct, shot)
	photo := h.mustSpawn("", map[string]any{"name": "six", "initial_message": "", "chat_channel": "none", "attachments": []string{shot}})
	assert.NotContains(t, prompt(photo, "Your task is in the attached files"), "wait for the first instruction")
	prompt(photo, shot)
	assert.Equal(t, stored, h.inStore())
}

// Scenario: whether an agent can run tclaude depends on the operator's settings. By default it
// gets its task directly; whoever names a place gets the thread. Where no thread was wanted,
// nothing is said of one.
func TestSpawnChat_AnAgentThatPerhapsRunsTclaude(t *testing.T) {
	h := newChatFlow(t)
	ask := map[string]any{"name": "one", "approval": "dontAsk", "sandbox": "off", "initial_message": "Paint the shed"}
	out := h.mustSpawn("", ask)
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "direct", out.Chat.State)
	assert.Contains(t, out.Chat.Reason, "your settings")
	ask["name"], ask["chat_channel"] = "two", "ch:alpha/main"
	named := h.mustSpawn("", ask)
	require.Equal(t, "posted", named.Chat.State, named.Raw)
	delete(ask, "chat_channel")
	ask["name"], ask["chat_thread"] = "three", named.Chat.Thread
	assert.Equal(t, "posted", h.mustSpawn("", ask).Chat.State)

	raw := map[string]any{"name": "four", "harness": "codex", "sandbox": harness.SandboxReadOnly, "initial_message": "Paint the shed", "chat_channel": "none"}
	assert.Nil(t, h.mustSpawn("", raw).Chat)
}
