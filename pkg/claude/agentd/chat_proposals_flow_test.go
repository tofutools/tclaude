package agentd_test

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
)

// change sends a change of a thread's state, and returns who proposes it to whom, "done" or
// "open" after it.
func (h *chatFlow) change(conv, thread string, body map[string]any) string {
	h.t.Helper()
	body["thread"] = thread
	rec := h.call(conv, http.MethodPatch, "/v1/chat/threads", body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	return proposedState(h.t, rec.Body.Bytes())
}

func proposedState(t *testing.T, raw []byte) string {
	t.Helper()
	var out struct {
		Done     bool
		Proposed *struct {
			By, To struct{ Name string }
			Post   string
		}
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	switch {
	case out.Done:
		assert.Nil(t, out.Proposed)
		return "done"
	case out.Proposed != nil:
		assert.NotEmpty(t, out.Proposed.Post)
		return out.Proposed.By.Name + " to " + out.Proposed.To.Name
	}
	return "open"
}

// state is the thread's, read anew.
func (h *chatFlow) state(thread string) string {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		First struct{ State json.RawMessage }
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	if len(out.First.State) == 0 {
		return "open"
	}
	return proposedState(h.t, out.First.State)
}

// toConfirm are the texts of the proposals that wait for conv.
func (h *chatFlow) toConfirm(conv string) []string {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/waiting?on=me", nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Confirm []struct{ Proposal struct{ Body string } }
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	texts := []string{}
	for _, c := range out.Confirm {
		texts = append(texts, c.Proposal.Body)
	}
	return texts
}

// Scenario: an agent proposes the operator's thread as done. It waits for them in a list of
// its own, and counts once; they say what is missing, and later confirm.
func TestChatPropose_TheOperatorConfirms(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	mine := h.send("", map[string]any{"channel": main, "body": "the button is broken"})
	assert.Equal(t, "ann to operator", h.change(chatAnn, mine.ID, map[string]any{"propose": true, "body": "fixed in #12"}))
	assert.Equal(t, []string{"fixed in #12"}, h.toConfirm(""))
	assert.Empty(t, h.waiting("", ""), "it is no question")
	assert.Equal(t, 1, h.marks().ForYou, "the answer and the proposal are one")
	h.read(map[string]any{"channel": main, "all": true})
	assert.Equal(t, 1, h.marks().ForYou, "seen, and not confirmed")
	h.send(chatBob, map[string]any{"thread": mine.ID, "body": "nice"})
	assert.Equal(t, "ann to operator", h.state(mine.ID), "somebody else's answer leaves it")

	bobs := len(inboxOf(t, chatBob))
	assert.Equal(t, "open", h.change("", mine.ID, map[string]any{"done": false, "body": "not on the phone"}))
	assert.Empty(t, h.toConfirm(""))
	require.NotEmpty(t, inboxOf(t, chatAnn), "Ann hears what is missing")
	assert.Greater(t, len(inboxOf(t, chatBob)), bobs)

	assert.Equal(t, "ann to operator", h.change(chatAnn, mine.ID, map[string]any{"propose": true}))
	assert.Equal(t, []string{"I think this is done."}, h.toConfirm(""))
	h.send("", map[string]any{"thread": mine.ID, "body": "let me look"})
	assert.Equal(t, "open", h.state(mine.ID), "an answer by who confirms takes it back")
	h.change(chatAnn, mine.ID, map[string]any{"propose": true})
	h.send(chatBob, map[string]any{"thread": mine.ID, "body": "which phone?", "ask": "operator"})
	assert.Equal(t, "open", h.state(mine.ID), "so does a question")
	h.change(chatAnn, mine.ID, map[string]any{"propose": true})
	assert.Empty(t, h.waiting("", ""), "a proposal ends the question")
	assert.Equal(t, "done", h.change("", mine.ID, map[string]any{"done": true}))
	assert.Empty(t, h.toConfirm(""))
	assert.Equal(t, http.StatusBadRequest, h.call(chatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": mine.ID, "propose": true}).Code, "closed already")
}

// Scenario: who confirms. Whoever began the thread; in one's own, whom the text names, or
// the last other one; or whom one asks.
func TestChatPropose_WhoConfirms(t *testing.T) {
	h := newChatFlow(t)
	alone := h.say(chatAnn, "my own")
	refused := func(conv, thread string, body map[string]any) {
		t.Helper()
		body["thread"] = thread
		assert.Equal(t, http.StatusBadRequest, h.call(conv, http.MethodPatch, "/v1/chat/threads", body).Code)
	}
	refused(chatAnn, alone.ID, map[string]any{"propose": true})
	refused(chatAnn, alone.ID, map[string]any{"propose": true, "ask": "ann"})
	refused(chatAnn, alone.ID, map[string]any{"propose": true, "done": true})
	refused(chatAnn, alone.ID, map[string]any{"done": true, "ask": "bob"})
	assert.Equal(t, "ann to bob", h.change(chatAnn, alone.ID, map[string]any{"propose": true, "body": "@bob ok?"}))
	assert.Equal(t, "bob to ann", h.change(chatBob, alone.ID, map[string]any{"propose": true}), "a new one takes its place")
	assert.Equal(t, "ann to bob", h.change(chatAnn, alone.ID, map[string]any{"propose": true}))
	assert.Equal(t, "ann to operator", h.change(chatAnn, alone.ID, map[string]any{"propose": true, "ask": "operator"}))

	last := h.send(chatAnn, map[string]any{"channel": "ch:alpha/main", "body": "another"})
	var out struct{ Proposed struct{ Post string } }
	require.NoError(t, json.Unmarshal(h.call(chatBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": last.ID, "propose": true}).Body.Bytes(), &out))
	require.Equal(t, http.StatusOK, h.call(chatBob, http.MethodDelete, "/v1/chat/posts?post="+out.Proposed.Post, nil).Code)
	assert.Equal(t, "open", h.state(last.ID), "it goes with its post")
}

// Scenario: an agent is asked to confirm. The notice and the status have the commands.
func TestChatPropose_AnAgentAndTheCommands(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveAliveSession(chatAnn, "spwn-ann", "tclaude-spwn-ann", h.f.TestCwd("ann"))
	first := h.say(chatAnn, "please move the button")
	out, errs, rc := h.cli(chatBob, "done", first.ID, "--propose", "moved")
	require.Zero(t, rc, errs)
	assert.Regexp(t, `^Posted in ch:alpha/main: #2 \(po_[0-9a-f]+\)\. The thread `+first.ID+` is proposed as done; ann confirms\.\n$`, out)
	posted := regexp.MustCompile(`\((po_[0-9a-f]+)\)`).FindStringSubmatch(out)[1]
	assert.Contains(t, h.call("", http.MethodGet, "/v1/chat/threads?post="+posted, nil).Body.String(), `"body":"moved"`)
	h.f.AssertSentContains("tclaude-spwn-ann", "tclaude agent chat confirm "+first.ID, 5*time.Second)
	out, errs, rc = h.cli(chatAnn, "waiting", "--on", "me")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "To confirm as done:")
	assert.Contains(t, out, "bob: moved")
	out, _, _ = h.cli("", "threads", "--proposed")
	assert.Contains(t, out, "bob thinks so, ann confirms")

	out, errs, rc = h.cli(chatAnn, "reopen", first.ID, "further left")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "is open")
	_, errs, rc = h.cli(chatAnn, "confirm", first.ID)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "nobody proposes")
	h.cli(chatBob, "done", first.ID, "--propose")
	out, errs, rc = h.cli(chatAnn, "confirm", first.ID)
	require.Zero(t, rc, errs)
	assert.Equal(t, "The thread "+first.ID+" is done.\n", out, "nothing was posted")
	h.cli(chatAnn, "reopen", first.ID)
	out, errs, rc = h.cli(chatAnn, "done", first.ID, "all good")
	require.Zero(t, rc, errs)
	assert.Regexp(t, `^Posted in ch:alpha/main: #\d+ \(po_[0-9a-f]+\)\. The thread `+first.ID+` is done\.\n$`, out)
	out, _, _ = h.cli("", "threads", "--proposed")
	assert.True(t, strings.HasPrefix(out, "No threads"), out)
}

// Scenario: a proposal in a direct message says so too, and has the commands.
func TestChatPropose_DirectMessage(t *testing.T) {
	h := newChatFlow(t)
	asked := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "please move the button"})
	assert.Equal(t, "bob to ann", h.change(chatBob, asked.ID, map[string]any{"propose": true, "body": "moved"}))
	mail := inboxOf(t, chatAnn)
	require.NotEmpty(t, mail)
	out, errs, rc := h.cli(chatAnn, "status")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "you confirm that it is done")
	out, errs, rc = h.cli(chatAnn, "inbox", "read", strconv.FormatInt(mail[len(mail)-1].ID, 10))
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "tclaude agent chat confirm "+asked.ID)
}

// Scenario: the proposal is gone before the answer to it. Confirming is refused, and what is
// missing is said without taking the question back that came meanwhile.
func TestChatPropose_Meanwhile(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "please move the button")
	h.change(chatBob, first.ID, map[string]any{"propose": true, "body": "moved"})
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "or left?", "ask": "operator"})
	for _, body := range []map[string]any{{"done": true, "confirm": true}, {"done": true, "confirm": true, "body": "fine"}} {
		body["thread"] = first.ID
		assert.Equal(t, http.StatusConflict, h.call(chatAnn, http.MethodPatch, "/v1/chat/threads", body).Code)
	}
	assert.Equal(t, "open", h.change(chatAnn, first.ID, map[string]any{"done": false, "body": "further"}))
	assert.Equal(t, []string{first.ID}, h.waiting("", ""), "the question stays")

	h.change(chatBob, first.ID, map[string]any{"propose": true})
	for range 2 {
		assert.Equal(t, "done", h.change(chatAnn, first.ID, map[string]any{"done": true, "confirm": true, "body": "fine", "key": "k1"}), "a retry gets the same")
	}
	assert.Equal(t, "done", h.change(chatAnn, first.ID, map[string]any{"done": true, "confirm": true}))
}

// Scenario: the operator's phone tells of a proposal like of any answer in their thread.
func TestChatPropose_Push(t *testing.T) {
	h := newChatFlow(t)
	p := newPushFixtureOn(t, h.f)
	p.svc.subscribe(t, p.dashboard, "phone")
	mine := h.send("", map[string]any{"channel": "ch:alpha/main", "body": "please move the button"})
	h.change(chatAnn, mine.ID, map[string]any{"propose": true, "body": "moved"})
	p.advance(2 * time.Minute)
	agentd.DrainPushForTest()
	got := p.svc.pushes()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann thinks a thread is done", got[0].Payload.Title)
}

// Scenario: several threads are confirmed in one go, each as it was when it was read. One
// that got an answer meanwhile, or whose proposal or first post was changed, stays open;
// read again, it can be confirmed.
func TestChatPropose_ConfirmsWhatWasRead(t *testing.T) {
	h := newChatFlow(t)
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
		rec := h.call("", http.MethodGet, path, nil)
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
		return h.call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": thread, "done": true, "confirm": true, "seen": seen}).Code
	}
	const waiting, listed = "/v1/chat/waiting?on=me", "/v1/chat/threads?state=proposed"
	for name, change := range map[string]func(r row){
		"an answer": func(r row) { h.send(chatBob, map[string]any{"thread": r.Thread, "body": "not for me"}) },
		"the proposal": func(r row) {
			h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": r.Proposal.ID, "body": "half of it"})
		},
		"the question": func(r row) {
			h.call("", http.MethodPatch, "/v1/chat/posts", map[string]any{"post": r.Thread, "body": "and the door"})
		},
	} {
		mine := h.send("", map[string]any{"channel": "ch:alpha/main", "body": "paint the wall"})
		h.change(chatAnn, mine.ID, map[string]any{"propose": true, "body": "painted"})
		was := read(waiting, "confirm", mine.ID)
		assert.Equal(t, seen(was), seen(read(listed, "threads", mine.ID)), "both lists say the same")
		assert.Nil(t, was.Last, "nothing came after the proposal")
		assert.Equal(t, "painted", read(listed, "threads", mine.ID).Proposal.Body)
		change(was)
		assert.Equal(t, http.StatusConflict, confirm(mine.ID, seen(was)), name)
		assert.Equal(t, "ann to operator", h.state(mine.ID), name)
		now := read(waiting, "confirm", mine.ID)
		if name == "an answer" && assert.NotNil(t, now.Last, "who confirms sees it") {
			assert.Equal(t, "not for me", now.Last.Body)
		}
		assert.Equal(t, http.StatusOK, confirm(mine.ID, seen(now)), name)
		assert.Equal(t, "done", h.state(mine.ID), name)
		assert.Equal(t, http.StatusOK, confirm(mine.ID, seen(was)), "done already")
	}
}
