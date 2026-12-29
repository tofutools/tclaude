package chat_test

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
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: chat post takes only places in the chat, a dry run posts nothing, and with the
// chat off neither becomes an ordinary message.
func TestChatParity_PostAndDryRun(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://localhost:12345"))
	out, _, rc := h.Cli(flowtest.ChatAnn, "post", "ch:alpha", "@bob hi", "--dry-run")
	assert.Zero(t, rc)
	assert.Contains(t, out, "Nothing is posted.")
	assert.Contains(t, out, "bob  it is named, offline")
	_, texts := h.History(flowtest.ChatAnn, "channel=ch:alpha")
	assert.Empty(t, texts)
	assert.Empty(t, flowtest.InboxOf(t, flowtest.ChatBob))
	_, _, rc = h.Cli(flowtest.ChatEve, "post", "ch:alpha/main", "@bob hi", "--dry-run")
	assert.NotZero(t, rc, "she cannot post there")
	h.F.HaveAliveSession(flowtest.ChatEve, "eve", "tclaude-spwn-eve", "/tmp")
	out, _, rc = h.Cli(flowtest.ChatAnn, "post", "dm:eve", "hi", "--dry-run")
	assert.NotZero(t, rc, "nor can Ann write to her")
	assert.NotContains(t, out, "eve", "nor learn whether she is online")
	out, _, rc = h.Cli(flowtest.ChatAnn, "post", "dm:bob", "hi", "--dry-run")
	assert.Zero(t, rc)
	assert.Contains(t, out, "bob  it is written to, offline")
	h.Create(flowtest.ChatAnn, "alpha", "old")
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:old", map[string]any{"archived": true}))
	assert.NotEqual(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/wakes", map[string]any{"channel": "ch:alpha/old", "body": "hi"}).Code)

	out, _, rc = h.Cli(flowtest.ChatAnn, "post", "ch:alpha", "@bob hi", "--json")
	require.Zero(t, rc)
	var post struct{ ID, URL string }
	require.NoError(t, json.Unmarshal([]byte(out), &post))
	assert.Regexp(t, `^http://localhost:12345/chat/ch_[0-9a-z]+/`+post.ID+`$`, post.URL)
	_, _, rc = h.Cli(flowtest.ChatBob, "thread", post.ID)
	require.Zero(t, rc)
	out, _, rc = h.Cli(flowtest.ChatBob, "reply", post.ID, "hello")
	require.Zero(t, rc)
	assert.Contains(t, out, "In the dashboard: "+post.URL, "an answer's link opens its thread")
	number := strconv.FormatInt(flowtest.InboxOf(t, flowtest.ChatBob)[0].ID, 10)
	out, _, rc = h.Cli(flowtest.ChatBob, "reply", number, "again")
	require.Zero(t, rc)
	assert.Contains(t, out, "Answered in ch:alpha/main")
	assert.Len(t, h.ChoiceThread(flowtest.ChatAnn, post.ID).Replies, 2)

	mails := len(flowtest.InboxOf(t, flowtest.ChatBob))
	_, errs, rc := h.Cli(flowtest.ChatAnn, "post", "bob", "hi")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "no place in the chat")
	require.NoError(t, config.Save(&config.Config{}))
	for _, args := range [][]string{{"post", "dm:bob", "hi"}, {"message", "dm:bob", "hi", "--dry-run"}, {"reply", post.ID, "hi"}} {
		_, errs, rc = h.Cli(flowtest.ChatAnn, args...)
		assert.NotZero(t, rc, args)
		assert.Contains(t, errs, "the chat is off", args)
	}
	assert.Len(t, flowtest.InboxOf(t, flowtest.ChatBob), mails)
}

// Scenario: what a member does and how much waits for it is shown to whom `agent ls` shows
// that agent. A guest from another group is only online or not.
func TestChatParity_MemberStates(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	require.Equal(t, http.StatusOK, h.Invite("", "ch:alpha", flowtest.ChatAgentID(t, flowtest.ChatEve)))
	h.F.HaveAliveSession(flowtest.ChatBob, "bob", "tclaude-spwn-bob", "/tmp")
	h.F.HaveAliveSession(flowtest.ChatEve, "eve", "tclaude-spwn-eve", "/tmp")
	h.F.SetSessionStatus(flowtest.ChatBob, "working")
	h.F.SetSessionStatus(flowtest.ChatEve, "working")
	h.SentMail(h.Mail(flowtest.ChatAnn, map[string]any{"to": flowtest.ChatBob, "body": "a secret"}))

	rows := h.MemberRows(flowtest.ChatAnn, "ch:alpha")
	require.NotNil(t, rows["bob"].State)
	assert.Equal(t, "working", rows["bob"].State.Status)
	assert.Equal(t, 1, rows["bob"].State.Waiting)
	assert.True(t, rows["eve"].Online)
	assert.Nil(t, rows["eve"].State, "she is in no group of Ann's")
	seen := h.MemberRows(flowtest.ChatEve, "ch:alpha/main")
	assert.Nil(t, seen["bob"].State, "nor is Bob in one of hers")
	assert.NotNil(t, seen["eve"].State)
	assert.NotNil(t, h.MemberRows("", "ch:alpha")["eve"].State)
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/mailboxes", nil).Code)

	out, _, rc := h.Cli(flowtest.ChatAnn, "channels", "members", "ch:alpha")
	assert.Zero(t, rc)
	assert.Regexp(t, `(?m)^.*bob.*  working  1 waiting for it$`, out)
	assert.Regexp(t, `(?m)^.*eve.*  online  added by operator$`, out)
	assert.Regexp(t, `(?m)^.*ann.*  offline$`, out)
	assert.NotContains(t, out, "secret")

	require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatAnn, agentd.PermFleetRead, db.PermEffectGrant, "", "test"))
	assert.NotNil(t, h.MemberRows(flowtest.ChatAnn, "ch:alpha")["eve"].State, "who sees the whole fleet sees her")
}

// Scenario: the list says who owns the channel's group, for as long as they do. Who owns
// another group is no owner here.
func TestChatParity_MembersSayOwner(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	beta, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(alpha.ID, flowtest.ChatBob, "test"))
	require.NoError(t, db.AddAgentGroupOwner(beta.ID, flowtest.ChatEve, "test"))
	require.Equal(t, http.StatusOK, h.Invite("", "ch:alpha", flowtest.ChatAgentID(t, flowtest.ChatEve)))
	rows := h.MemberRows(flowtest.ChatAnn, "ch:alpha")
	assert.True(t, rows["bob"].Owner)
	assert.False(t, rows["ann"].Owner)
	assert.False(t, rows["eve"].Owner)
	out, _, rc := h.Cli(flowtest.ChatAnn, "channels", "members", "ch:alpha")
	assert.Zero(t, rc)
	assert.Regexp(t, `(?m)^  bob \(agt_\w+\)  owner  offline$`, out)
	h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "hi"})
	assert.False(t, h.MemberRows(flowtest.ChatAnn, "dm:bob")["bob"].Owner, "a direct message has no group")

	_, err = db.RemoveAgentGroupOwner(alpha.ID, flowtest.ChatBob)
	require.NoError(t, err)
	assert.False(t, h.MemberRows(flowtest.ChatAnn, "ch:alpha")["bob"].Owner)
}

// Scenario: Bob stops following a thread. He hears of it again when the operator writes in
// it, or when somebody asks him there.
func TestChatParity_Unfollow(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "a topic")
	// answer reports whether the answer is told to Bob.
	answer := func(conv, text string) bool {
		t.Helper()
		_, why := h.Wakes(conv, "/v1/chat/posts", map[string]any{"thread": first.ID, "body": text})
		return why["bob"] != ""
	}
	unread := func() string {
		t.Helper()
		out, _, rc := h.Cli(flowtest.ChatBob, "unread")
		require.Zero(t, rc)
		return out
	}
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "I am in"})
	require.True(t, answer(flowtest.ChatAnn, "one"))
	_, errs, rc := h.Cli(flowtest.ChatBob, "unfollow", first.ID)
	require.Zero(t, rc, errs)
	h.History(flowtest.ChatBob, "channel=ch:alpha")

	assert.False(t, answer(flowtest.ChatAnn, "two"))
	assert.Contains(t, unread(), "Nothing new.")
	assert.True(t, answer("", "the operator"))
	assert.NotContains(t, unread(), "Nothing new.")
	assert.False(t, answer(flowtest.ChatAnn, "still not"))
	assert.True(t, answer(flowtest.ChatAnn, "@bob you"))
	assert.True(t, answer(flowtest.ChatAnn, "and more"), "he was named, so he follows it again")

	for _, back := range []func(){
		func() { h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "me again"}) },
		func() { _, _, rc = h.Cli(flowtest.ChatBob, "follow", first.ID); require.Zero(t, rc) },
	} {
		_, _, rc = h.Cli(flowtest.ChatBob, "unfollow", first.ID)
		require.Zero(t, rc)
		assert.False(t, answer(flowtest.ChatAnn, "x"))
		back()
		assert.True(t, answer(flowtest.ChatAnn, "y"))
	}

	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": first.ID, "follow": false}).Code)
	assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": first.ID}).Code)
	// An edit tells nobody. One that names him anew is new for him, and he follows again.
	_, _, rc = h.Cli(flowtest.ChatBob, "unfollow", first.ID)
	require.Zero(t, rc)
	late := h.Send(flowtest.ChatAnn, map[string]any{"thread": first.ID, "body": "look"})
	edit := func(text string) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": late.ID, "body": text}).Code)
	}
	edit("look!")
	assert.False(t, answer(flowtest.ChatAnn, "no"))
	edit("@bob look")
	assert.Contains(t, unread(), "1 for you")
	assert.True(t, answer(flowtest.ChatAnn, "yes"))
	_, _, rc = h.Cli(flowtest.ChatBob, "unfollow", first.ID)
	require.Zero(t, rc)
	edit("@bob look here")
	assert.False(t, answer(flowtest.ChatAnn, "he was named before"))

	other := h.Say(flowtest.ChatAnn, "not his")
	_, errs, rc = h.Cli(flowtest.ChatBob, "follow", other.ID)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "you are not in this thread")
	direct := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "just us"})
	_, _, rc = h.Cli(flowtest.ChatBob, "unfollow", direct.ID)
	assert.NotZero(t, rc)
}

// Scenario: marking everything as read leaves what names Bob, and says so. By its name a
// channel is read to its end. His mail and the question to him stay.
func TestChatParity_Read(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	mine := h.Say(flowtest.ChatBob, "mine")
	h.Say(flowtest.ChatAnn, "nothing special")
	h.Say(flowtest.ChatAnn, "@bob look")
	h.Say(flowtest.ChatAnn, "after it")
	h.Send(flowtest.ChatAnn, map[string]any{"thread": mine.ID, "body": "an answer"})
	asked := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "Well?", "ask": "bob"})
	texts := func() string {
		t.Helper()
		out, _, rc := h.Cli(flowtest.ChatBob, "unread")
		require.Zero(t, rc)
		return out
	}
	out, _, rc := h.Cli(flowtest.ChatBob, "read", "--all")
	require.Zero(t, rc)
	assert.Contains(t, out, "Everything is read but 2 posts that are for you")
	assert.Contains(t, out, "2 in ch:alpha/main  → tclaude agent chat history ch:alpha/main --unread")
	assert.Contains(t, texts(), "3 new, 2 for you")

	out, _, rc = h.Cli(flowtest.ChatBob, "read", "ch:alpha")
	require.Zero(t, rc)
	assert.Equal(t, "ch:alpha is read.\n", out)
	assert.Contains(t, texts(), "Nothing new.")
	out, _, _ = h.Cli(flowtest.ChatBob, "read", "--all")
	assert.Equal(t, "Everything is read.\n", out)
	out, _, _ = h.Cli(flowtest.ChatBob, "waiting", "--on", "me")
	assert.Contains(t, out, asked.ID)
	for _, m := range flowtest.InboxOf(t, flowtest.ChatBob) {
		assert.True(t, m.ReadAt.IsZero(), "his mailbox stays as it was")
	}

	h.Send(flowtest.ChatAnn, map[string]any{"thread": mine.ID, "body": "@bob there"})
	out, _, _ = h.Cli(flowtest.ChatBob, "read", "--all")
	assert.Contains(t, out, "tclaude agent chat thread "+mine.ID+" --unread")
	_, _, rc = h.Cli(flowtest.ChatBob, "read", mine.ID)
	require.Zero(t, rc)
	assert.Contains(t, texts(), "Nothing new.")

	start := h.Say(flowtest.ChatAnn, "@bob a new topic")
	out, _, rc = h.Cli(flowtest.ChatBob, "read", start.ID)
	require.Zero(t, rc)
	assert.Contains(t, out, "still new:\n  tclaude agent chat history ch:alpha/main --unread")

	for _, what := range []string{"ch:alpha/main", mine.ID} {
		_, _, rc = h.Cli(flowtest.ChatEve, "read", what)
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
	skill, err := os.ReadFile("../../../agent/skills/agent-chat/SKILL.md")
	require.NoError(t, err)
	h := flowtest.NewChatFileFlow(t)
	h.F.HaveGroup("web")
	h.F.HaveConvWithTitle(me, "mia")
	for _, conv := range []string{me, flowtest.ChatAnn, flowtest.ChatBob} {
		h.F.HaveMember("web", conv)
	}
	t.Chdir(t.TempDir())
	for _, name := range []string{"a.png", "b.png"} {
		require.NoError(t, os.WriteFile(name, []byte("picture"), 0o600))
	}
	asked := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:web/main", "body": "Blue or green?", "ask": "mia"})
	number := strconv.FormatInt(flowtest.InboxOf(t, me)[0].ID, 10)
	reported := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:web/main", "body": "The button is on the right."})

	_, _, rc := h.Cli(me, "thread", asked.ID)
	require.Zero(t, rc)
	ran := 0
	for i, block := range strings.Split(string(skill), "```") {
		commands, isBash := strings.CutPrefix(block, "bash\n")
		if i%2 == 0 || !isBash {
			continue
		}
		commands = strings.NewReplacer("\\\n", " ", "po_12ab34cd", asked.ID, "po_56ef78ab", reported.ID, "62200", number, "1123", seqOf(t, asked.ID)).Replace(commands)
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
			_, errs, rc := h.Cli(me, args...)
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
