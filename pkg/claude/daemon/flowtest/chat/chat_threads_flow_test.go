package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: an agent asks the operator, who answers in the thread. It waits
// for the operator until then, and anybody in the group can close it.
func TestChatThreads_AskAnswerAndDone(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	q := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "Blue or green?", "ask": "operator"})
	assert.Equal(t, q.ID, q.Thread)
	assert.Equal(t, []string{"operator"}, q.Names())
	assert.Equal(t, []string{q.ID}, h.Waiting("", "?on=me"))
	assert.Equal(t, []string{q.ID}, h.Waiting(flowtest.ChatBob, "?on=operator&channel=ch:alpha"))
	assert.Empty(t, h.Waiting(flowtest.ChatBob, "?on=me"))
	assert.Empty(t, h.Waiting(flowtest.ChatEve, ""), "another group's threads are not listed")

	h.Send(flowtest.ChatBob, map[string]any{"thread": q.ID, "body": "I like green."})
	assert.Equal(t, []string{q.ID}, h.Waiting("", ""))
	answer := h.Send("", map[string]any{"thread": q.ID, "body": "Green.", "ask": "@bob"})
	assert.Equal(t, q.ID, answer.Thread)
	assert.Equal(t, []string{q.ID}, h.Waiting(flowtest.ChatBob, "?on=me"))
	assert.Equal(t, []string{q.ID}, h.Waiting("", "?on=bob"))

	_, texts := h.History(flowtest.ChatAnn, "channel=ch:alpha")
	assert.Equal(t, []string{"Blue or green?"}, texts, "answers are in the thread, not in the channel")
	rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?limit=1&post="+answer.ID, nil)
	var thread struct {
		First struct {
			Body  string
			State struct {
				Replies  int
				WaitsFor struct{ Name string } `json:"waits_for"`
			}
		}
		Replies []struct{ Body string }
		More    bool
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &thread))
	assert.Equal(t, "Blue or green?", thread.First.Body)
	assert.Equal(t, 2, thread.First.State.Replies)
	assert.Equal(t, "bob", thread.First.State.WaitsFor.Name)
	require.Len(t, thread.Replies, 1)
	assert.Equal(t, "Green.", thread.Replies[0].Body, "the newest page")
	assert.True(t, thread.More)

	done := func(conv, post string, done bool) int {
		return h.Call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": post, "done": done}).Code
	}
	assert.Equal(t, http.StatusOK, done(flowtest.ChatBob, answer.ID, true))
	assert.Empty(t, h.Waiting("", ""))
	assert.Equal(t, http.StatusNotFound, done(flowtest.ChatEve, q.ID, false))
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/threads?post="+q.ID, nil).Code)
	assert.Equal(t, http.StatusNotFound,
		h.Call(flowtest.ChatEve, http.MethodPost, "/v1/chat/posts", map[string]any{"thread": q.ID, "body": "x"}).Code)
	assert.Equal(t, http.StatusBadRequest,
		h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "x", "ask": "ann"}).Code, "nobody asks themselves")
	assert.Equal(t, http.StatusNotFound,
		h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "x", "ask": "eve"}).Code)
	h.Create(flowtest.ChatAnn, "alpha", "ui")
	assert.Equal(t, http.StatusBadRequest,
		h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:ui", "thread": q.ID, "body": "x"}).Code)

	// An agent that may read but not post cannot change a thread either.
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, done(flowtest.ChatBob, q.ID, false))
	assert.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/threads?post="+q.ID, nil).Code)
}

// Scenario: a post names those it means to and nobody else, and its author
// learns which names were not understood.
func TestChatMentions(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	const dave, twin1, twin2 = "chat-dave-aaaa-bbbb-cccc-000000000004", "chat-twin-aaaa-bbbb-cccc-000000000005", "chat-twin-aaaa-bbbb-cccc-000000000006"
	for conv, title := range map[string]string{dave: "bob the builder", twin1: "twin", twin2: "twin"} {
		h.F.HaveConvWithTitle(conv, title)
		h.F.HaveMember("alpha", conv)
	}
	bobID, eveID := flowtest.ChatAgentID(t, flowtest.ChatBob), flowtest.ChatAgentID(t, flowtest.ChatEve)
	for text, want := range map[string]struct{ named, unresolved []string }{
		"@bob, look":                       {named: []string{"bob"}},
		"(@BOB) and @operator.":            {named: []string{"bob", "operator"}},
		"@bob the builder: hi":             {named: []string{"bob the builder"}},
		"@bob-2 @bobby":                    {unresolved: []string{"@bob-2", "@bobby"}},
		"@" + bobID + " again @bob":        {named: []string{"bob"}},
		"@twin":                            {unresolved: []string{"@twin"}},
		"@eve @" + eveID:                   {unresolved: []string{"@eve", "@" + eveID}},
		"mail bob@operator.com or x@bob":   {},
		"see `@bob` and\n```\n@bob\n```\n": {},
		"a ` tick\n\n@bob and ` one":       {named: []string{"bob"}},
		"a ` tick, @bob":                   {named: []string{"bob"}},
		"@ann talks to herself":            {},
		"@channel stop":                    {unresolved: []string{"@channel"}},
		"```x := 1``` @bob please":         {named: []string{"bob"}},
		"```go\n@bob\n``` x\n@bob\n```":    {},
		"~~~\n@bob\n~~~\n@operator":        {named: []string{"operator"}},
		"@media rule":                      {unresolved: []string{"@media"}},
	} {
		got := h.Say(flowtest.ChatAnn, "so\n"+text)
		assert.ElementsMatch(t, want.named, got.Names(), text)
		assert.ElementsMatch(t, want.unresolved, got.Unresolved, text)
	}
	assert.Equal(t, http.StatusNotFound,
		h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "x", "ask": "carl"}).Code)
	assert.Equal(t, http.StatusConflict,
		h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "x", "ask": "twin"}).Code)

	// A guest who can read the channel is named by id.
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatEve, agentd.PermChatRead, db.PermEffectGrant, `{"group":["alpha"]}`, "test"))
	assert.Equal(t, []string{"eve"}, h.Say(flowtest.ChatAnn, "hi @"+eveID).Names())
	// @channel takes a permission, which owners have.
	assert.Equal(t, []string{"channel"}, h.Say("", "hi @channel").Names())
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, flowtest.ChatAnn, "test"))
	assert.Equal(t, []string{"channel"}, h.Say(flowtest.ChatAnn, "hi @channel").Names())
	// A new agent has the name it was started with.
	const fresh = "chat-fresh-aaaa-bbbb-cccc-000000000008"
	h.F.HaveMember("alpha", fresh)
	require.NoError(t, db.SetAgentPendingName(flowtest.ChatAgentID(t, fresh), "zed"))
	assert.Equal(t, []string{"zed"}, h.Say(flowtest.ChatAnn, "hi @zed").Names())
	h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "x", "ask": "zed"})
	assert.Contains(t, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/waiting", nil).Body.String(), `"name":"zed"`)
	// An agent of that name does not take it over.
	const mimic = "chat-mimic-aaaa-bbbb-cccc-000000000007"
	h.F.HaveConvWithTitle(mimic, "channel")
	h.F.HaveMember("alpha", mimic)
	all := h.Say("", "hi @channel")
	require.Len(t, all.Mentioned, 1)
	assert.Equal(t, "channel", all.Mentioned[0].ID)
	// The same name many times is one question, and a text that is too long
	// is refused before its names are looked at.
	started := time.Now()
	assert.Equal(t, []string{"bob"}, h.Say(flowtest.ChatAnn, "so "+strings.Repeat("@bob ", 13000)).Names())
	assert.Equal(t, http.StatusBadRequest, h.Post(flowtest.ChatAnn, "ch:alpha", strings.Repeat("@bob ", 14000)).Code)
	assert.Less(t, time.Since(started), 10*time.Second)
	// Whoever cannot read the channel is not named in it.
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatRead, db.PermEffectDeny, "test"))
	assert.Equal(t, []string{"@bob"}, h.Say(flowtest.ChatAnn, "hi @bob").Unresolved)
}

// Scenario: a script repeats a question after the one it asks has left. It
// gets its first post back.
func TestChatRetryOfAQuestionOutlivesTheOneAsked(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	body := map[string]any{"channel": "ch:alpha", "body": "Ready @bob?", "ask": "bob", "key": "k1"}
	first := h.Send(flowtest.ChatAnn, body)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatRead, db.PermEffectDeny, "test"))
	again := h.Send(flowtest.ChatAnn, body)
	assert.Equal(t, first.ID, again.ID)
	body["ask"] = "operator"
	assert.Equal(t, http.StatusConflict, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", body).Code, "another question is no retry")
	body["ask"], body["key"] = "bob", "k2"
	assert.NotEqual(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", body).Code)
}

// Scenario: the answer to a post was lost, and the post is deleted before it is
// sent again. The retry says so, or its sender would take it for posted.
func TestChatRetryOfADeletedPostSaysSo(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	body := map[string]any{"channel": "ch:alpha", "body": "once", "key": "k1"}
	deleted := func() any {
		t.Helper()
		rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out["deleted_at"]
	}
	assert.Nil(t, deleted())
	assert.Nil(t, deleted(), "a plain retry")
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+h.Send(flowtest.ChatAnn, body).ID, nil).Code)
	assert.NotEmpty(t, deleted())
}

// Scenario: a reader that keeps up sees an edit of an older post and a new
// answer under it, and a name in a text can be found after a rename.
func TestChatChangesSinceAVersion(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	type answer struct {
		Channel struct{ Version int64 }
		Posts   []struct {
			Body     string
			Mentions []struct{ ID, Name string }
			State    struct{ Replies int }
		}
		Replies []struct{ Body string }
		More    bool
		Next    int64 `json:"next_changed_after"`
	}
	get := func(path string) (out answer) {
		t.Helper()
		rec := h.Call(flowtest.ChatBob, http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	since := func(v int64) answer { return get(fmt.Sprintf("/v1/chat/history?channel=ch:alpha&changed_after=%d", v)) }
	p := h.Say(flowtest.ChatAnn, "old @bob")
	h.Say(flowtest.ChatAnn, "other")
	got := since(0)
	assert.Len(t, got.Posts, 2)
	assert.Equal(t, got.Channel.Version, got.Next)
	last := got.Next
	h.F.HaveConvWithTitle(flowtest.ChatBob, "robert")
	h.Send(flowtest.ChatBob, map[string]any{"thread": p.ID, "body": "answer"})
	got = since(last)
	require.Len(t, got.Posts, 1)
	assert.Equal(t, 1, got.Posts[0].State.Replies)
	require.Len(t, got.Posts[0].Mentions, 1)
	assert.Equal(t, "bob", got.Posts[0].Mentions[0].Name, "as the text has it")
	named := func(text string) string {
		t.Helper()
		rec := h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": p.ID, "body": text})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out flowtest.ChatSent
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		assert.Empty(t, out.Unresolved)
		require.Len(t, out.Mentioned, 1)
		assert.Equal(t, flowtest.ChatAgentID(t, flowtest.ChatBob), out.Mentioned[0].ID)
		return out.Mentioned[0].Name
	}
	// An edit keeps whom the text named, also when somebody else has the
	// name by now.
	h.F.HaveConvWithTitle("chat-new-bob-aaaa-bbbb-cccc-000000000009", "bob")
	h.F.HaveMember("alpha", "chat-new-bob-aaaa-bbbb-cccc-000000000009")
	assert.Equal(t, "bob", named("typo fixed, @bob"))
	assert.Equal(t, "robert", named("now @robert"))
	// An agent called operator is named by its id only, also after that, and
	// never shown under that name.
	h.F.HaveConvWithTitle(flowtest.ChatBob, "operator")
	assert.Equal(t, "robert", named("hi @"+flowtest.ChatAgentID(t, flowtest.ChatBob)))
	rec := h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": p.ID, "body": "hi @operator"})
	assert.Contains(t, rec.Body.String(), `"mentioned":[{"id":"operator"`)
	thread := get(fmt.Sprintf("/v1/chat/threads?post=%s&changed_after=%d", p.ID, last))
	require.Len(t, thread.Replies, 1)
	assert.Equal(t, "answer", thread.Replies[0].Body)
	assert.Len(t, since(got.Next).Posts, 1, "the edits")
	for _, bad := range []string{"changed_after=x", "changed_after=-1", "changed_after=1&after=1"} {
		assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha&"+bad, nil).Code, bad)
	}
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/history?channel=ch:alpha&changed_after=0", nil).Code)
}

// Scenario: an author corrects a post and later removes it. Others cannot,
// except that the operator can remove any.
func TestChatEditAndDeletePosts(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	p := h.Say(flowtest.ChatAnn, "wrong word")
	h.Send(flowtest.ChatBob, map[string]any{"thread": p.ID, "body": "an answer"})
	edit := func(conv, id, text string) int {
		return h.Call(conv, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": id, "body": text}).Code
	}
	remove := func(conv, id string) int {
		return h.Call(conv, http.MethodDelete, "/v1/chat/posts?post="+id, nil).Code
	}
	assert.Equal(t, http.StatusForbidden, edit(flowtest.ChatBob, p.ID, "x"))
	assert.Equal(t, http.StatusForbidden, edit("", p.ID, "x"), "the operator puts no words in an agent's mouth")
	assert.Equal(t, http.StatusNotFound, edit(flowtest.ChatEve, p.ID, "x"))
	assert.Equal(t, http.StatusOK, edit(flowtest.ChatAnn, p.ID, "right word"))
	_, texts := h.History(flowtest.ChatBob, "channel=ch:alpha")
	assert.Equal(t, []string{"right word"}, texts)

	assert.Equal(t, http.StatusForbidden, remove(flowtest.ChatBob, p.ID))
	assert.Equal(t, http.StatusOK, remove(flowtest.ChatAnn, p.ID))
	assert.Equal(t, http.StatusBadRequest, edit(flowtest.ChatAnn, p.ID, "back"))
	_, texts = h.History(flowtest.ChatBob, "channel=ch:alpha")
	assert.Equal(t, []string{""}, texts, "a marker stays")
	rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/threads?post="+p.ID, nil)
	assert.Contains(t, rec.Body.String(), "an answer")
	second := h.Say(flowtest.ChatBob, "spam")
	assert.Equal(t, http.StatusOK, remove("", second.ID))
}

// Scenario: agents work a thread through the CLI.
func TestChatThreads_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	out, errs, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha/main", "Ready @bob? @nobody", "--ask", "operator")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "It names bob, operator.\n")
	assert.Contains(t, out, "@nobody names nobody")
	id := regexp.MustCompile(`po_\w+`).FindString(out)
	out, _, rc = h.Cli("", "waiting", "--on", "me")
	require.Zero(t, rc)
	assert.Contains(t, out, id+"  ch:alpha/main  waits for operator since ")
	out, _, _ = h.Cli(flowtest.ChatBob, "waiting", "--on", "me")
	assert.Equal(t, "No thread waits for an answer.\n", out)
	for _, text := range []string{"one", "two"} {
		_, errs, rc = h.Cli(flowtest.ChatBob, "message", "ch:alpha/main", "--thread", id, "--force", text)
		require.Zero(t, rc, errs)
	}
	out, _, rc = h.Cli(flowtest.ChatBob, "thread", id, "--limit", "1")
	require.Zero(t, rc)
	assert.Contains(t, out, "2 replies  waits for operator")
	assert.Contains(t, out, "(older answers left out)")
	assert.Contains(t, out, "; older: tclaude agent chat thread "+id+" --before 3 --limit 1\n")
	assert.Contains(t, out, "Answer: tclaude agent message ch:alpha/main --thread "+id)
	out, _, rc = h.Cli("", "message", "ch:alpha/main", "yes", "--thread", id, "--done")
	require.Zero(t, rc, out)
	out, _, _ = h.Cli(flowtest.ChatBob, "history", "ch:alpha/main")
	assert.Contains(t, out, "3 replies  done")
	out, _, _ = h.Cli(flowtest.ChatBob, "reopen", id)
	assert.Equal(t, "The thread "+id+" is open.\n", out)
	out, _, _ = h.Cli(flowtest.ChatBob, "done", id)
	assert.Equal(t, "The thread "+id+" is done.\n", out)
	out, _, rc = h.Cli(flowtest.ChatAnn, "edit", id, "Ready?")
	require.Zero(t, rc)
	assert.True(t, strings.HasPrefix(out, "Changed #1 ("+id+") in ch:alpha/main.\n"), out)
	_, _, rc = h.Cli(flowtest.ChatBob, "delete", id)
	assert.NotZero(t, rc)
	out, _, rc = h.Cli(flowtest.ChatAnn, "delete", id)
	require.Zero(t, rc)
	assert.Equal(t, "Deleted #1 ("+id+").\n", out)
	out, _, _ = h.Cli(flowtest.ChatBob, "thread", id, "--json")
	assert.True(t, json.Valid([]byte(out)))
	_, errs, rc = h.Cli(flowtest.ChatAnn, "message", "bob", "hi", "--thread", id)
	assert.Equal(t, 3, rc)
	assert.Contains(t, errs, "--thread is only valid with a chat channel")
}
