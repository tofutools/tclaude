package agentd_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Scenario: chat post takes only places in the chat, a dry run posts nothing, and with the
// chat off neither becomes an ordinary message.
func TestChatParity_PostAndDryRun(t *testing.T) {
	h := newChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://localhost:12345"))
	out, _, rc := h.cli(chatAnn, "post", "ch:alpha", "@bob hi", "--dry-run")
	assert.Zero(t, rc)
	assert.Contains(t, out, "Nothing is posted.")
	assert.Contains(t, out, "bob  it is named, offline")
	_, texts := h.history(chatAnn, "channel=ch:alpha")
	assert.Empty(t, texts)
	assert.Empty(t, inboxOf(t, chatBob))
	_, _, rc = h.cli(chatEve, "post", "ch:alpha/main", "@bob hi", "--dry-run")
	assert.NotZero(t, rc, "she cannot post there")
	h.f.HaveAliveSession(chatEve, "eve", "tclaude-spwn-eve", "/tmp")
	out, _, rc = h.cli(chatAnn, "post", "dm:eve", "hi", "--dry-run")
	assert.NotZero(t, rc, "nor can Ann write to her")
	assert.NotContains(t, out, "eve", "nor learn whether she is online")
	out, _, rc = h.cli(chatAnn, "post", "dm:bob", "hi", "--dry-run")
	assert.Zero(t, rc)
	assert.Contains(t, out, "bob  it is written to, offline")
	h.create(chatAnn, "alpha", "old")
	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:old", map[string]any{"archived": true}))
	assert.NotEqual(t, http.StatusOK, h.call(chatAnn, http.MethodPost, "/v1/chat/wakes", map[string]any{"channel": "ch:alpha/old", "body": "hi"}).Code)

	out, _, rc = h.cli(chatAnn, "post", "ch:alpha", "@bob hi", "--json")
	require.Zero(t, rc)
	var post struct{ ID, URL string }
	require.NoError(t, json.Unmarshal([]byte(out), &post))
	assert.Regexp(t, `^http://localhost:12345/chat/ch_[0-9a-z]+/`+post.ID+`$`, post.URL)
	out, _, rc = h.cli(chatBob, "reply", post.ID, "hello")
	require.Zero(t, rc)
	assert.Contains(t, out, "In the dashboard: "+post.URL, "an answer's link opens its thread")
	number := strconv.FormatInt(inboxOf(t, chatBob)[0].ID, 10)
	out, _, rc = h.cli(chatBob, "reply", number, "again")
	require.Zero(t, rc)
	assert.Contains(t, out, "Answered in ch:alpha/main")
	assert.Len(t, h.choiceThread(chatAnn, post.ID).Replies, 2)

	mails := len(inboxOf(t, chatBob))
	_, errs, rc := h.cli(chatAnn, "post", "bob", "hi")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "no place in the chat")
	require.NoError(t, config.Save(&config.Config{}))
	for _, args := range [][]string{{"post", "dm:bob", "hi"}, {"message", "dm:bob", "hi", "--dry-run"}, {"reply", post.ID, "hi"}} {
		_, errs, rc = h.cli(chatAnn, args...)
		assert.NotZero(t, rc, args)
		assert.Contains(t, errs, "the chat is off", args)
	}
	assert.Len(t, inboxOf(t, chatBob), mails)
}

type chatMemberRow struct {
	Name   string
	Online bool
	Owner  bool
	State  *struct {
		Status  string
		Waiting int
	}
}

func (h *chatFlow) memberRows(conv, channel string) map[string]chatMemberRow {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/members?state=1&channel="+channel, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Members []chatMemberRow }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	rows := map[string]chatMemberRow{}
	for _, m := range out.Members {
		rows[m.Name] = m
	}
	return rows
}

// Scenario: what a member does and how much waits for it is shown to whom `agent ls` shows
// that agent. A guest from another group is only online or not.
func TestChatParity_MemberStates(t *testing.T) {
	h := newChatFlow(t)
	require.Equal(t, http.StatusOK, h.invite("", "ch:alpha", chatAgentID(t, chatEve)))
	h.f.HaveAliveSession(chatBob, "bob", "tclaude-spwn-bob", "/tmp")
	h.f.HaveAliveSession(chatEve, "eve", "tclaude-spwn-eve", "/tmp")
	h.f.SetSessionStatus(chatBob, "working")
	h.f.SetSessionStatus(chatEve, "working")
	h.sentMail(h.mail(chatAnn, map[string]any{"to": chatBob, "body": "a secret"}))

	rows := h.memberRows(chatAnn, "ch:alpha")
	require.NotNil(t, rows["bob"].State)
	assert.Equal(t, "working", rows["bob"].State.Status)
	assert.Equal(t, 1, rows["bob"].State.Waiting)
	assert.True(t, rows["eve"].Online)
	assert.Nil(t, rows["eve"].State, "she is in no group of Ann's")
	seen := h.memberRows(chatEve, "ch:alpha/main")
	assert.Nil(t, seen["bob"].State, "nor is Bob in one of hers")
	assert.NotNil(t, seen["eve"].State)
	assert.NotNil(t, h.memberRows("", "ch:alpha")["eve"].State)
	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodGet, "/v1/chat/mailboxes", nil).Code)

	out, _, rc := h.cli(chatAnn, "channels", "members", "ch:alpha")
	assert.Zero(t, rc)
	assert.Regexp(t, `(?m)^.*bob.*  working  1 waiting for it$`, out)
	assert.Regexp(t, `(?m)^.*eve.*  online  added by operator$`, out)
	assert.Regexp(t, `(?m)^.*ann.*  offline$`, out)
	assert.NotContains(t, out, "secret")

	require.NoError(t, db.SetAgentPermissionOverrideWithScope(chatAnn, agentd.PermFleetRead, db.PermEffectGrant, "", "test"))
	assert.NotNil(t, h.memberRows(chatAnn, "ch:alpha")["eve"].State, "who sees the whole fleet sees her")
}

// Scenario: the list says who owns the channel's group, for as long as they do. Who owns
// another group is no owner here.
func TestChatParity_MembersSayOwner(t *testing.T) {
	h := newChatFlow(t)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	beta, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(alpha.ID, chatBob, "test"))
	require.NoError(t, db.AddAgentGroupOwner(beta.ID, chatEve, "test"))
	require.Equal(t, http.StatusOK, h.invite("", "ch:alpha", chatAgentID(t, chatEve)))
	rows := h.memberRows(chatAnn, "ch:alpha")
	assert.True(t, rows["bob"].Owner)
	assert.False(t, rows["ann"].Owner)
	assert.False(t, rows["eve"].Owner)
	out, _, rc := h.cli(chatAnn, "channels", "members", "ch:alpha")
	assert.Zero(t, rc)
	assert.Regexp(t, `(?m)^  bob \(agt_\w+\)  owner  offline$`, out)
	h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "hi"})
	assert.False(t, h.memberRows(chatAnn, "dm:bob")["bob"].Owner, "a direct message has no group")

	_, err = db.RemoveAgentGroupOwner(alpha.ID, chatBob)
	require.NoError(t, err)
	assert.False(t, h.memberRows(chatAnn, "ch:alpha")["bob"].Owner)
}

// Scenario: Bob stops following a thread. He hears of it again when the operator writes in
// it, or when somebody asks him there.
func TestChatParity_Unfollow(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "a topic")
	// answer reports whether the answer is told to Bob.
	answer := func(conv, text string) bool {
		t.Helper()
		_, why := h.wakes(conv, "/v1/chat/posts", map[string]any{"thread": first.ID, "body": text})
		return why["bob"] != ""
	}
	unread := func() string {
		t.Helper()
		out, _, rc := h.cli(chatBob, "unread")
		require.Zero(t, rc)
		return out
	}
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "I am in"})
	require.True(t, answer(chatAnn, "one"))
	_, errs, rc := h.cli(chatBob, "unfollow", first.ID)
	require.Zero(t, rc, errs)
	h.history(chatBob, "channel=ch:alpha")

	assert.False(t, answer(chatAnn, "two"))
	assert.Contains(t, unread(), "Nothing new.")
	assert.True(t, answer("", "the operator"))
	assert.NotContains(t, unread(), "Nothing new.")
	assert.False(t, answer(chatAnn, "still not"))
	assert.True(t, answer(chatAnn, "@bob you"))
	assert.True(t, answer(chatAnn, "and more"), "he was named, so he follows it again")

	for _, back := range []func(){
		func() { h.send(chatBob, map[string]any{"thread": first.ID, "body": "me again"}) },
		func() { _, _, rc = h.cli(chatBob, "follow", first.ID); require.Zero(t, rc) },
	} {
		_, _, rc = h.cli(chatBob, "unfollow", first.ID)
		require.Zero(t, rc)
		assert.False(t, answer(chatAnn, "x"))
		back()
		assert.True(t, answer(chatAnn, "y"))
	}

	assert.Equal(t, http.StatusNotFound, h.call(chatEve, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": first.ID, "follow": false}).Code)
	assert.Equal(t, http.StatusBadRequest, h.call(chatBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": first.ID}).Code)
	// An edit tells nobody. One that names him anew is new for him, and he follows again.
	_, _, rc = h.cli(chatBob, "unfollow", first.ID)
	require.Zero(t, rc)
	late := h.send(chatAnn, map[string]any{"thread": first.ID, "body": "look"})
	edit := func(text string) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": late.ID, "body": text}).Code)
	}
	edit("look!")
	assert.False(t, answer(chatAnn, "no"))
	edit("@bob look")
	assert.Contains(t, unread(), "1 for you")
	assert.True(t, answer(chatAnn, "yes"))
	_, _, rc = h.cli(chatBob, "unfollow", first.ID)
	require.Zero(t, rc)
	edit("@bob look here")
	assert.False(t, answer(chatAnn, "he was named before"))

	other := h.say(chatAnn, "not his")
	_, errs, rc = h.cli(chatBob, "follow", other.ID)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "you are not in this thread")
	direct := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "just us"})
	_, _, rc = h.cli(chatBob, "unfollow", direct.ID)
	assert.NotZero(t, rc)
}

// Scenario: marking everything as read leaves what names Bob, and says so. By its name a
// channel is read to its end. His mail and the question to him stay.
func TestChatParity_Read(t *testing.T) {
	h := newChatFlow(t)
	mine := h.say(chatBob, "mine")
	h.say(chatAnn, "nothing special")
	h.say(chatAnn, "@bob look")
	h.say(chatAnn, "after it")
	h.send(chatAnn, map[string]any{"thread": mine.ID, "body": "an answer"})
	asked := h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "Well?", "ask": "bob"})
	texts := func() string {
		t.Helper()
		out, _, rc := h.cli(chatBob, "unread")
		require.Zero(t, rc)
		return out
	}
	out, _, rc := h.cli(chatBob, "read", "--all")
	require.Zero(t, rc)
	assert.Contains(t, out, "Everything is read but 2 posts that are for you")
	assert.Contains(t, out, "2 in ch:alpha/main  → tclaude agent chat history ch:alpha/main --unread")
	assert.Contains(t, texts(), "3 new, 2 for you")

	out, _, rc = h.cli(chatBob, "read", "ch:alpha")
	require.Zero(t, rc)
	assert.Equal(t, "ch:alpha is read.\n", out)
	assert.Contains(t, texts(), "Nothing new.")
	out, _, _ = h.cli(chatBob, "read", "--all")
	assert.Equal(t, "Everything is read.\n", out)
	out, _, _ = h.cli(chatBob, "waiting", "--on", "me")
	assert.Contains(t, out, asked.ID)
	for _, m := range inboxOf(t, chatBob) {
		assert.True(t, m.ReadAt.IsZero(), "his mailbox stays as it was")
	}

	h.send(chatAnn, map[string]any{"thread": mine.ID, "body": "@bob there"})
	out, _, _ = h.cli(chatBob, "read", "--all")
	assert.Contains(t, out, "tclaude agent chat thread "+mine.ID+" --unread")
	_, _, rc = h.cli(chatBob, "read", mine.ID)
	require.Zero(t, rc)
	assert.Contains(t, texts(), "Nothing new.")

	start := h.say(chatAnn, "@bob a new topic")
	out, _, rc = h.cli(chatBob, "read", start.ID)
	require.Zero(t, rc)
	assert.Contains(t, out, "still new:\n  tclaude agent chat history ch:alpha/main --unread")

	for _, what := range []string{"ch:alpha/main", mine.ID} {
		_, _, rc = h.cli(chatEve, "read", what)
		assert.NotZero(t, rc, what)
	}
}

// The skill is no documentation for the selector: it is part of the package agent, whose
// changes run these tests.
//
//ci:reads none

// Scenario: an agent does all that the skill shows, in the order it shows it.
func TestChatParity_SkillCommandsWork(t *testing.T) {
	const me = "chat-mia-aaaa-bbbb-cccc-000000000009"
	skill, err := os.ReadFile("../agent/skills/agent-chat/SKILL.md")
	require.NoError(t, err)
	h := newChatFileFlow(t)
	h.f.HaveGroup("web")
	h.f.HaveConvWithTitle(me, "mia")
	for _, conv := range []string{me, chatAnn, chatBob} {
		h.f.HaveMember("web", conv)
	}
	t.Chdir(t.TempDir())
	for _, name := range []string{"a.png", "b.png"} {
		require.NoError(t, os.WriteFile(name, []byte("picture"), 0o600))
	}
	asked := h.send(chatAnn, map[string]any{"channel": "ch:web/main", "body": "Blue or green?", "ask": "mia"})
	number := strconv.FormatInt(inboxOf(t, me)[0].ID, 10)
	reported := h.send(chatAnn, map[string]any{"channel": "ch:web/main", "body": "The button is on the right."})

	ran := 0
	for i, block := range strings.Split(string(skill), "```") {
		commands, isBash := strings.CutPrefix(block, "bash\n")
		if i%2 == 0 || !isBash {
			continue
		}
		commands = strings.NewReplacer("\\\n", " ", "po_12ab34cd", asked.ID, "po_56ef78ab", reported.ID, "62200", number).Replace(commands)
		for line := range strings.Lines(commands) {
			args := skillWords(line)
			if len(args) == 0 {
				continue
			}
			require.Greater(t, len(args), 3, line)
			require.Equal(t, []string{"tclaude", "agent"}, args[:2], line)
			args = args[2:]
			switch args[0] {
			case "chat", "reply":
				if args[0] == "chat" {
					args = args[1:]
				}
			case "message", "inbox":
			default:
				t.Fatalf("this test cannot run %q", line)
			}
			_, errs, rc := h.cli(me, args...)
			assert.Zero(t, rc, "%s: %s", line, errs)
			ran++
		}
	}
	assert.Greater(t, ran, 20)
}

// skillWords splits a line as a shell does, as far as the skill needs it.
func skillWords(line string) []string {
	var words []string
	word, in, quote := "", false, rune(0)
	for _, r := range line + "\n" {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word += string(r)
		case r == '"' || r == '\'':
			quote, in = r, true
		case r == '#' && !in:
			return words
		case r == ' ' || r == '\n':
			if in {
				words = append(words, word)
			}
			word, in = "", false
		default:
			word, in = word+string(r), true
		}
	}
	return words
}
