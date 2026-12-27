package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type chatMarks struct {
	Waiting int
	ForYou  int  `json:"for_you"`
	Clicks  bool `json:"click_opens_thread"`
	Tasks   bool `json:"click_opens_task"`
	Undo    int  `json:"undo_seconds"`
	Folds   bool `json:"fold_long"`
	Formats bool `json:"format_on_phone"`
	Smileys bool `json:"smileys"`
	Unread  struct{ Posts, Named int }
	Groups  map[string]struct{ Posts, Named int }
	Agents  map[string]struct {
		Posts, Named          int
		Channel, Thread, Post string
	}
}

// marks is the snapshot's part of the chat, nil without one.
func (h *chatFlow) marks() *chatMarks {
	h.t.Helper()
	h.t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(h.t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Chat *chatMarks }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Chat
}

// of is an agent's mark as "posts named post thread".
func (m *chatMarks) of(t *testing.T, conv string) string {
	a, ok := m.Agents[chatAgentID(t, conv)]
	if !ok {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%d %d %s %s", a.Posts, a.Named, a.Post, a.Thread))
}

type chatUnreadWindow struct {
	Rows []struct {
		Channel     string
		ChannelName string `json:"channel_name"`
		Thread      string
		Post        struct {
			ID, Body   string
			AuthorName string `json:"author_name"`
		}
		New          int
		Named, Waits bool
	}
	Channels []map[string]any
	Main     string
}

func (h *chatFlow) window(query string) (out chatUnreadWindow) {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/unread?"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (w chatUnreadWindow) rows() []string {
	out := []string{}
	for _, r := range w.Rows {
		line := fmt.Sprintf("%s: %s %d", r.ChannelName, r.Post.Body, r.New)
		if r.Named {
			line += " named"
		}
		if r.Waits {
			line += " waits"
		}
		out = append(out, line)
	}
	return out
}

// Scenario: the operator turns one of the chat's switches off and one on while the dashboard is open. The next
// snapshot says so.
func TestChatMarks_Switches(t *testing.T) {
	h := newChatFlow(t)
	require.NotNil(t, h.marks())
	assert.True(t, h.marks().Clicks, "on by default")
	assert.False(t, h.marks().Formats, "off by default")
	assert.False(t, h.marks().Tasks, "off by default")
	assert.False(t, h.marks().Folds, "off by default")
	assert.Equal(t, 3, h.marks().Undo)
	assert.True(t, h.marks().Smileys, "on by default")
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Chat = &config.ChatConfig{ClickOpensThread: new(bool), ClickOpensTask: true, FoldLong: true, FormatOnPhone: true, UndoSeconds: new(int), Smileys: new(bool)}
	require.NoError(t, config.Save(cfg))
	assert.False(t, h.marks().Clicks, "an explicit false is kept")
	assert.True(t, h.marks().Formats)
	assert.True(t, h.marks().Tasks)
	assert.True(t, h.marks().Folds)
	assert.False(t, h.marks().Smileys)
	assert.Zero(t, h.marks().Undo, "0 is no Undo, and not the default")
	*cfg.Chat.UndoSeconds = 31
	assert.Contains(t, config.Validate(cfg), "chat.undo_seconds must be a whole number from 0 to 30, not 31")
}

// Scenario: agents of two groups write while the operator is in the Groups tab.
// Each group and each agent's row gets its own mark, and a click on an agent's
// leads to the newest post, one that names the operator before others.
func TestChatMarks_GroupsAndAgents(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	m := h.marks()
	require.NotNil(t, m)
	assert.Empty(t, m.Groups)
	assert.Empty(t, m.Agents)

	first := h.say(chatAnn, "one")
	h.create(chatAnn, "alpha", "bug")
	h.mustPost(chatBob, "ch:alpha/bug", "found it")
	h.mustPost(chatEve, "ch:beta/main", "hello")
	asked := h.send(chatAnn, map[string]any{"thread": first.ID, "body": "which?", "ask": "operator"})
	last := h.say(chatAnn, "never mind the time")
	m = h.marks()
	assert.Equal(t, struct{ Posts, Named int }{4, 1}, m.Groups["alpha"])
	assert.Equal(t, struct{ Posts, Named int }{1, 0}, m.Groups["beta"])
	assert.Equal(t, struct{ Posts, Named int }{5, 1}, m.Unread)
	assert.Equal(t, "3 1 "+asked.ID+" "+first.ID, m.of(t, chatAnn), "the question before the newer post")
	assert.Equal(t, []int{1, 1}, []int{m.Waiting, m.ForYou}, "a new question names the operator and waits: once")

	// The channel was open: the question in the thread is all that is left.
	h.read(map[string]any{"channel": main})
	m = h.marks()
	assert.Equal(t, "0 1 "+asked.ID+" "+first.ID, m.of(t, chatAnn))
	assert.Equal(t, struct{ Posts, Named int }{1, 1}, m.Groups["alpha"])
	h.read(map[string]any{"post": asked.ID})
	m = h.marks()
	assert.Empty(t, m.of(t, chatAnn), "seen, though not answered")
	assert.Equal(t, []int{0, 1, 1}, []int{m.Unread.Named, m.Waiting, m.ForYou}, "it still waits")
	h.read(map[string]any{"post": last.ID, "unread": true})
	assert.Equal(t, "1 0 "+last.ID, h.marks().of(t, chatAnn))

	// A direct message is the agent's and in the total, but no group's.
	before := h.marks()
	h.mustPost(chatEve, "dm:operator", "psst")
	m = h.marks()
	assert.Equal(t, before.Groups, m.Groups)
	assert.Equal(t, before.Unread.Named+1, m.Unread.Named)
	assert.True(t, strings.HasPrefix(m.of(t, chatEve), "2 1 "), m.of(t, chatEve))
	assert.Equal(t, []int{1, 1, 2}, []int{m.Unread.Named, m.Waiting, m.ForYou}, "a seen question and a new direct message are two")
	h.send("", map[string]any{"thread": first.ID, "body": "the blue one"})
	m = h.marks()
	assert.Equal(t, []int{0, 1}, []int{m.Waiting, m.ForYou}, "answered")

	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/groups/beta/rename", map[string]any{"new_name": "gamma"}).Code)
	m = h.marks()
	assert.Equal(t, before.Groups["beta"], m.Groups["gamma"], "a renamed group keeps its mark")
	assert.NotContains(t, m.Groups, "beta")

	require.NoError(t, config.Save(&config.Config{}))
	assert.Nil(t, h.marks(), "the chat is off")
}

// Scenario: the operator opens the small window on a group's mark, and marks
// all of it read while another post comes in.
func TestChatMarks_GroupWindow(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	first := h.say(chatAnn, "plan")
	h.create(chatAnn, "alpha", "bug")
	h.mustPost(chatBob, "ch:alpha/bug", "found it")
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "fine"})
	h.say(chatBob, "lunch")
	h.send(chatAnn, map[string]any{"channel": main, "body": "which one?", "ask": "operator"})
	h.say(chatAnn, strings.Repeat("å", 400))
	h.mustPost(chatEve, "ch:beta/main", "elsewhere")

	w := h.window("group=alpha&limit=20")
	long := strings.Repeat("å", 300) + "…"
	assert.Equal(t, []string{"alpha: which one? 1 named waits", "alpha: " + long + " 1", "alpha: lunch 1", "alpha: fine 2", "bug: found it 1"}, w.rows(),
		"what names the operator first, a thread once")
	assert.Equal(t, first.ID, w.Rows[3].Thread)
	assert.Empty(t, w.Rows[0].Thread)
	assert.Len(t, h.window("group=alpha").Rows, 3)
	require.Len(t, w.Channels, 2, "every channel with something new")
	assert.Equal(t, w.Rows[0].Channel, w.Main)

	h.say(chatBob, "meanwhile")
	for _, c := range w.Channels {
		c["all"] = true
		h.read(c)
	}
	assert.Equal(t, []string{"alpha: meanwhile 1"}, h.window("group=alpha").rows())

	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodGet, "/v1/chat/unread?group=alpha", nil).Code)
	assert.Equal(t, http.StatusNotFound, h.call("", http.MethodGet, "/v1/chat/unread?group=nope", nil).Code)
	for _, bad := range []string{"0", "21", "x"} {
		assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodGet, "/v1/chat/unread?group=alpha&limit="+bad, nil).Code, bad)
	}
}

// The counts are kept until something changes, so a post that is stored behind
// the store's back does not show, and one that is stored as usual does.
func TestChatMarks_CountedAgainOnlyAfterAChange(t *testing.T) {
	h := newChatFlow(t)
	p := h.say(chatAnn, "one")
	require.Equal(t, 1, h.marks().Unread.Posts)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE chat_posts SET deleted_at = 1 WHERE id = ?`, p.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, h.marks().Unread.Posts)
	h.say(chatAnn, "two")
	assert.Equal(t, 1, h.marks().Unread.Posts)
}

// Scenario: several tabs list the channels, and the snapshot has its marks. What is new is
// worked out once for all of them, and anew after a post and after a read mark.
func TestChatMarks_WorkedOutOnceForAll(t *testing.T) {
	h := newChatFlow(t)
	h.say(chatAnn, "one")
	count, restore := agentd.CountChatUnreadForTest()
	t.Cleanup(restore)
	unread := func() int {
		t.Helper()
		var out struct {
			Channels []struct {
				Address string
				Unread  struct{ Posts int }
			}
		}
		rec := h.call("", http.MethodGet, "/v1/chat/channels", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		for _, c := range out.Channels {
			if c.Address == "ch:alpha/main" {
				return c.Unread.Posts
			}
		}
		t.Fatal("no main channel")
		return 0
	}
	look := func(posts int) {
		t.Helper()
		before := count()
		for range 3 {
			assert.Equal(t, posts, unread())
			assert.Equal(t, posts, h.marks().Groups["alpha"].Posts)
		}
		assert.LessOrEqual(t, count()-before, int64(1))
	}
	look(1)
	last := h.say(chatBob, "two")
	look(2)
	p, err := db.GetChatPost(last.ID)
	require.NoError(t, err)
	require.NoError(t, db.SetChatRead(db.ChatOperator, db.ChatReading{ChannelID: p.ChannelID, Seq: p.Seq}))
	look(0)
}
