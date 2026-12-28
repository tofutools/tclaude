package chat_test

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: an agent proposes the operator's thread as done. It waits for them in a list of
// its own, and counts once; they say what is missing, and later confirm.
func TestChatPropose_TheOperatorConfirms(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	mine := h.Send("", map[string]any{"channel": main, "body": "the button is broken"})
	assert.Equal(t, "ann to operator", h.Change(flowtest.ChatAnn, mine.ID, map[string]any{"propose": true, "body": "fixed in #12"}))
	assert.Equal(t, []string{"fixed in #12"}, h.ToConfirm(""))
	assert.Empty(t, h.Waiting("", ""), "it is no question")
	assert.Equal(t, 1, h.Marks().ForYou, "the answer and the proposal are one")
	h.Read(map[string]any{"channel": main, "all": true})
	assert.Equal(t, 1, h.Marks().ForYou, "seen, and not confirmed")
	h.Send(flowtest.ChatBob, map[string]any{"thread": mine.ID, "body": "nice"})
	assert.Equal(t, "ann to operator", h.State(mine.ID), "somebody else's answer leaves it")

	bobs := len(flowtest.InboxOf(t, flowtest.ChatBob))
	assert.Equal(t, "open", h.Change("", mine.ID, map[string]any{"done": false, "body": "not on the phone"}))
	assert.Empty(t, h.ToConfirm(""))
	require.NotEmpty(t, flowtest.InboxOf(t, flowtest.ChatAnn), "Ann hears what is missing")
	assert.Greater(t, len(flowtest.InboxOf(t, flowtest.ChatBob)), bobs)

	assert.Equal(t, "ann to operator", h.Change(flowtest.ChatAnn, mine.ID, map[string]any{"propose": true}))
	assert.Equal(t, []string{"I think this is done."}, h.ToConfirm(""))
	h.Send("", map[string]any{"thread": mine.ID, "body": "let me look"})
	assert.Equal(t, "open", h.State(mine.ID), "an answer by who confirms takes it back")
	h.Change(flowtest.ChatAnn, mine.ID, map[string]any{"propose": true})
	h.Send(flowtest.ChatBob, map[string]any{"thread": mine.ID, "body": "which phone?", "ask": "operator"})
	assert.Equal(t, "open", h.State(mine.ID), "so does a question")
	h.Change(flowtest.ChatAnn, mine.ID, map[string]any{"propose": true})
	assert.Empty(t, h.Waiting("", ""), "a proposal ends the question")
	assert.Equal(t, "done", h.Change("", mine.ID, map[string]any{"done": true}))
	assert.Empty(t, h.ToConfirm(""))
	assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": mine.ID, "propose": true}).Code, "closed already")
}

// Scenario: who confirms. Whoever began the thread; in one's own, whom the text names, or
// the last other one; or whom one asks.
func TestChatPropose_WhoConfirms(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	alone := h.Say(flowtest.ChatAnn, "my own")
	refused := func(conv, thread string, body map[string]any) {
		t.Helper()
		body["thread"] = thread
		assert.Equal(t, http.StatusBadRequest, h.Call(conv, http.MethodPatch, "/v1/chat/threads", body).Code)
	}
	refused(flowtest.ChatAnn, alone.ID, map[string]any{"propose": true})
	refused(flowtest.ChatAnn, alone.ID, map[string]any{"propose": true, "ask": "ann"})
	refused(flowtest.ChatAnn, alone.ID, map[string]any{"propose": true, "done": true})
	refused(flowtest.ChatAnn, alone.ID, map[string]any{"done": true, "ask": "bob"})
	assert.Equal(t, "ann to bob", h.Change(flowtest.ChatAnn, alone.ID, map[string]any{"propose": true, "body": "@bob ok?"}))
	assert.Equal(t, "bob to ann", h.Change(flowtest.ChatBob, alone.ID, map[string]any{"propose": true}), "a new one takes its place")
	assert.Equal(t, "ann to bob", h.Change(flowtest.ChatAnn, alone.ID, map[string]any{"propose": true}))
	assert.Equal(t, "ann to operator", h.Change(flowtest.ChatAnn, alone.ID, map[string]any{"propose": true, "ask": "operator"}))

	last := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/main", "body": "another"})
	var out struct{ Proposed struct{ Post string } }
	require.NoError(t, json.Unmarshal(h.Call(flowtest.ChatBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": last.ID, "propose": true}).Body.Bytes(), &out))
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/posts?post="+out.Proposed.Post, nil).Code)
	assert.Equal(t, "open", h.State(last.ID), "it goes with its post")
}

// Scenario: an agent is asked to confirm. The notice and the status have the commands.
func TestChatPropose_AnAgentAndTheCommands(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.F.HaveAliveSession(flowtest.ChatAnn, "spwn-ann", "tclaude-spwn-ann", h.F.TestCwd("ann"))
	first := h.Say(flowtest.ChatAnn, "please move the button")
	out, errs, rc := h.Cli(flowtest.ChatBob, "done", first.ID, "--propose", "moved")
	require.Zero(t, rc, errs)
	assert.Regexp(t, `^Posted in ch:alpha/main: #2 \(po_[0-9a-f]+\)\. The thread `+first.ID+` is proposed as done; ann confirms\.\n$`, out)
	posted := regexp.MustCompile(`\((po_[0-9a-f]+)\)`).FindStringSubmatch(out)[1]
	assert.Contains(t, h.Call("", http.MethodGet, "/v1/chat/threads?post="+posted, nil).Body.String(), `"body":"moved"`)
	h.F.AssertSentContains("tclaude-spwn-ann", "tclaude agent chat confirm "+first.ID, 5*time.Second)
	out, errs, rc = h.Cli(flowtest.ChatAnn, "waiting", "--on", "me")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "To confirm as done:")
	assert.Contains(t, out, "bob: moved")
	out, _, _ = h.Cli("", "threads", "--proposed")
	assert.Contains(t, out, "bob thinks so, ann confirms")

	out, errs, rc = h.Cli(flowtest.ChatAnn, "reopen", first.ID, "further left")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "is open")
	_, errs, rc = h.Cli(flowtest.ChatAnn, "confirm", first.ID)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "nobody proposes")
	h.Cli(flowtest.ChatBob, "done", first.ID, "--propose")
	out, errs, rc = h.Cli(flowtest.ChatAnn, "confirm", first.ID)
	require.Zero(t, rc, errs)
	assert.Equal(t, "The thread "+first.ID+" is done.\n", out, "nothing was posted")
	h.Cli(flowtest.ChatAnn, "reopen", first.ID)
	out, errs, rc = h.Cli(flowtest.ChatAnn, "done", first.ID, "all good")
	require.Zero(t, rc, errs)
	assert.Regexp(t, `^Posted in ch:alpha/main: #\d+ \(po_[0-9a-f]+\)\. The thread `+first.ID+` is done\.\n$`, out)
	out, _, _ = h.Cli("", "threads", "--proposed")
	assert.True(t, strings.HasPrefix(out, "No threads"), out)
}

// Scenario: a proposal in a direct message says so too, and has the commands.
func TestChatPropose_DirectMessage(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	asked := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "please move the button"})
	assert.Equal(t, "bob to ann", h.Change(flowtest.ChatBob, asked.ID, map[string]any{"propose": true, "body": "moved"}))
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.NotEmpty(t, mail)
	out, errs, rc := h.Cli(flowtest.ChatAnn, "status")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "you confirm that it is done")
	out, errs, rc = h.Cli(flowtest.ChatAnn, "inbox", "read", strconv.FormatInt(mail[len(mail)-1].ID, 10))
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "tclaude agent chat confirm "+asked.ID)
}

// Scenario: the proposal is gone before the answer to it. Confirming is refused, and what is
// missing is said without taking the question back that came meanwhile.
func TestChatPropose_Meanwhile(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "please move the button")
	h.Change(flowtest.ChatBob, first.ID, map[string]any{"propose": true, "body": "moved"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "or left?", "ask": "operator"})
	for _, body := range []map[string]any{{"done": true, "confirm": true}, {"done": true, "confirm": true, "body": "fine"}} {
		body["thread"] = first.ID
		assert.Equal(t, http.StatusConflict, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads", body).Code)
	}
	assert.Equal(t, "open", h.Change(flowtest.ChatAnn, first.ID, map[string]any{"done": false, "body": "further"}))
	assert.Equal(t, []string{first.ID}, h.Waiting("", ""), "the question stays")

	h.Change(flowtest.ChatBob, first.ID, map[string]any{"propose": true})
	for range 2 {
		assert.Equal(t, "done", h.Change(flowtest.ChatAnn, first.ID, map[string]any{"done": true, "confirm": true, "body": "fine", "key": "k1"}), "a retry gets the same")
	}
	assert.Equal(t, "done", h.Change(flowtest.ChatAnn, first.ID, map[string]any{"done": true, "confirm": true}))
}

// Scenario: the operator's phone tells of a proposal like of any answer in their thread.
func TestChatPropose_Push(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	mine := h.Send("", map[string]any{"channel": "ch:alpha/main", "body": "please move the button"})
	h.Change(flowtest.ChatAnn, mine.ID, map[string]any{"propose": true, "body": "moved"})
	p.Advance(2 * time.Minute)
	agentd.DrainPushForTest()
	got := p.Svc.Pushes()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann thinks a thread is done", got[0].Payload.Title)
}

// Scenario: several threads are confirmed in one go, each as it was when it was read. One
// that got an answer meanwhile, or whose proposal or first post was changed, stays open;
// read again, it can be confirmed.
func TestChatPropose_ConfirmsWhatWasRead(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	type row struct {
		Thread   string
		Version  int64
		First    struct{ Version int64 }
		Proposal struct {
			ID, Body string
			Version  int64
		}
		Last *struct{ Body string }
	}
	read := func(path, key, thread string) row {
		t.Helper()
		rec := h.Call("", http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		var rows []row
		require.NoError(t, json.Unmarshal(out[key], &rows))
		for _, r := range rows {
			if r.Thread == thread {
				return r
			}
		}
		require.Fail(t, "no such thread in "+path)
		return row{}
	}
	seen := func(r row) int64 { return max(r.Version, r.First.Version, r.Proposal.Version) }
	confirm := func(thread string, seen int64) int {
		return h.Call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": thread, "done": true, "confirm": true, "seen": seen}).Code
	}
	const waiting, listed = "/v1/chat/waiting?on=me", "/v1/chat/threads?state=proposed"
	for name, change := range map[string]func(r row){
		"an answer": func(r row) { h.Send(flowtest.ChatBob, map[string]any{"thread": r.Thread, "body": "not for me"}) },
		"the proposal": func(r row) {
			h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": r.Proposal.ID, "body": "half of it"})
		},
		"the question": func(r row) {
			h.Call("", http.MethodPatch, "/v1/chat/posts", map[string]any{"post": r.Thread, "body": "and the door"})
		},
	} {
		mine := h.Send("", map[string]any{"channel": "ch:alpha/main", "body": "paint the wall"})
		h.Change(flowtest.ChatAnn, mine.ID, map[string]any{"propose": true, "body": "painted"})
		was := read(waiting, "confirm", mine.ID)
		assert.Equal(t, seen(was), seen(read(listed, "threads", mine.ID)), "both lists say the same")
		assert.Nil(t, was.Last, "nothing came after the proposal")
		assert.Equal(t, "painted", read(listed, "threads", mine.ID).Proposal.Body)
		change(was)
		assert.Equal(t, http.StatusConflict, confirm(mine.ID, seen(was)), name)
		assert.Equal(t, "ann to operator", h.State(mine.ID), name)
		now := read(waiting, "confirm", mine.ID)
		if name == "an answer" && assert.NotNil(t, now.Last, "who confirms sees it") {
			assert.Equal(t, "not for me", now.Last.Body)
		}
		assert.Equal(t, http.StatusOK, confirm(mine.ID, seen(now)), name)
		assert.Equal(t, "done", h.State(mine.ID), name)
		assert.Equal(t, http.StatusOK, confirm(mine.ID, seen(was)), "done already")
	}
}
