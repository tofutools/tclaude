package chat_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: the operator turns one of the chat's switches off and one on while the dashboard is open. The next
// snapshot says so.
func TestChatMarks_Switches(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	require.NotNil(t, h.Marks())
	assert.True(t, h.Marks().Clicks, "on by default")
	assert.False(t, h.Marks().Formats, "off by default")
	assert.False(t, h.Marks().Tasks, "off by default")
	assert.False(t, h.Marks().Folds, "off by default")
	assert.Equal(t, 3, h.Marks().Undo)
	assert.True(t, h.Marks().Smileys, "on by default")
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Chat = &config.ChatConfig{ClickOpensThread: new(bool), ClickOpensTask: true, FoldLong: true, FormatOnPhone: true, UndoSeconds: new(int), Smileys: new(bool)}
	require.NoError(t, config.Save(cfg))
	assert.False(t, h.Marks().Clicks, "an explicit false is kept")
	assert.True(t, h.Marks().Formats)
	assert.True(t, h.Marks().Tasks)
	assert.True(t, h.Marks().Folds)
	assert.False(t, h.Marks().Smileys)
	assert.Zero(t, h.Marks().Undo, "0 is no Undo, and not the default")
	*cfg.Chat.UndoSeconds = 31
	assert.Contains(t, config.Validate(cfg), "chat.undo_seconds must be a whole number from 0 to 30, not 31")
}

// Scenario: agents of two groups write while the operator is in the Groups tab.
// Each group and each agent's row gets its own mark, and a click on an agent's
// leads to the newest post, one that names the operator before others.
func TestChatMarks_GroupsAndAgents(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	m := h.Marks()
	require.NotNil(t, m)
	assert.Empty(t, m.Groups)
	assert.Empty(t, m.Agents)

	first := h.Say(flowtest.ChatAnn, "one")
	h.Create(flowtest.ChatAnn, "alpha", "bug")
	h.MustPost(flowtest.ChatBob, "ch:alpha/bug", "found it")
	h.MustPost(flowtest.ChatEve, "ch:beta/main", "hello")
	asked := h.Send(flowtest.ChatAnn, map[string]any{"thread": first.ID, "body": "which?", "ask": "operator"})
	last := h.Say(flowtest.ChatAnn, "never mind the time")
	m = h.Marks()
	assert.Equal(t, struct{ Posts, Named int }{4, 1}, m.Groups["alpha"])
	assert.Equal(t, struct{ Posts, Named int }{1, 0}, m.Groups["beta"])
	assert.Equal(t, struct{ Posts, Named int }{5, 1}, m.Unread)
	assert.Equal(t, "3 1 "+asked.ID+" "+first.ID, m.Of(t, flowtest.ChatAnn), "the question before the newer post")
	assert.Equal(t, []int{1, 1}, []int{m.Waiting, m.ForYou}, "a new question names the operator and waits: once")

	// The channel was open: the question in the thread is all that is left.
	h.Read(map[string]any{"channel": main})
	m = h.Marks()
	assert.Equal(t, "0 1 "+asked.ID+" "+first.ID, m.Of(t, flowtest.ChatAnn))
	assert.Equal(t, struct{ Posts, Named int }{1, 1}, m.Groups["alpha"])
	h.Read(map[string]any{"post": asked.ID})
	m = h.Marks()
	assert.Empty(t, m.Of(t, flowtest.ChatAnn), "seen, though not answered")
	assert.Equal(t, []int{0, 1, 1}, []int{m.Unread.Named, m.Waiting, m.ForYou}, "it still waits")
	h.Read(map[string]any{"post": last.ID, "unread": true})
	assert.Equal(t, "1 0 "+last.ID, h.Marks().Of(t, flowtest.ChatAnn))

	// A direct message is the agent's and in the total, but no group's.
	before := h.Marks()
	h.MustPost(flowtest.ChatEve, "dm:operator", "psst")
	m = h.Marks()
	assert.Equal(t, before.Groups, m.Groups)
	assert.Equal(t, before.Unread.Named+1, m.Unread.Named)
	assert.True(t, strings.HasPrefix(m.Of(t, flowtest.ChatEve), "2 1 "), m.Of(t, flowtest.ChatEve))
	assert.Equal(t, []int{1, 1, 2}, []int{m.Unread.Named, m.Waiting, m.ForYou}, "a seen question and a new direct message are two")
	h.Send("", map[string]any{"thread": first.ID, "body": "the blue one"})
	m = h.Marks()
	assert.Equal(t, []int{0, 1}, []int{m.Waiting, m.ForYou}, "answered")

	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/groups/beta/rename", map[string]any{"new_name": "gamma"}).Code)
	m = h.Marks()
	assert.Equal(t, before.Groups["beta"], m.Groups["gamma"], "a renamed group keeps its mark")
	assert.NotContains(t, m.Groups, "beta")

	require.NoError(t, config.Save(&config.Config{}))
	assert.Nil(t, h.Marks(), "the chat is off")
}

// Scenario: the operator opens the small window on a group's mark, and marks
// all of it read while another post comes in.
func TestChatMarks_GroupWindow(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "plan")
	h.Create(flowtest.ChatAnn, "alpha", "bug")
	h.MustPost(flowtest.ChatBob, "ch:alpha/bug", "found it")
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "fine"})
	h.Say(flowtest.ChatBob, "lunch")
	h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which one?", "ask": "operator"})
	h.Say(flowtest.ChatAnn, strings.Repeat("å", 400))
	h.MustPost(flowtest.ChatEve, "ch:beta/main", "elsewhere")

	w := h.Window("group=alpha&limit=20")
	long := strings.Repeat("å", 300) + "…"
	assert.Equal(t, []string{"alpha: which one? 1 named waits", "alpha: " + long + " 1", "alpha: lunch 1", "alpha: fine 2", "bug: found it 1"}, w.Lines(),
		"what names the operator first, a thread once")
	assert.Equal(t, first.ID, w.Rows[3].Thread)
	assert.Empty(t, w.Rows[0].Thread)
	assert.Len(t, h.Window("group=alpha").Rows, 3)
	require.Len(t, w.Channels, 2, "every channel with something new")
	assert.Equal(t, w.Rows[0].Channel, w.Main)

	h.Say(flowtest.ChatBob, "meanwhile")
	for _, c := range w.Channels {
		c["all"] = true
		h.Read(c)
	}
	assert.Equal(t, []string{"alpha: meanwhile 1"}, h.Window("group=alpha").Lines())

	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/unread?group=alpha", nil).Code)
	assert.Equal(t, http.StatusNotFound, h.Call("", http.MethodGet, "/v1/chat/unread?group=nope", nil).Code)
	for _, bad := range []string{"0", "21", "x"} {
		assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodGet, "/v1/chat/unread?group=alpha&limit="+bad, nil).Code, bad)
	}
}

// The counts are kept until something changes, so a post that is stored behind
// the store's back does not show, and one that is stored as usual does.
func TestChatMarks_CountedAgainOnlyAfterAChange(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	p := h.Say(flowtest.ChatAnn, "one")
	require.Equal(t, 1, h.Marks().Unread.Posts)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE chat_posts SET deleted_at = 1 WHERE id = ?`, p.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, h.Marks().Unread.Posts)
	h.Say(flowtest.ChatAnn, "two")
	assert.Equal(t, 1, h.Marks().Unread.Posts)
}

// Scenario: several tabs list the channels, and the snapshot has its marks. What is new is
// worked out once for all of them, and anew after a post and after a read mark.
func TestChatMarks_WorkedOutOnceForAll(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Say(flowtest.ChatAnn, "one")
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
		rec := h.Call("", http.MethodGet, "/v1/chat/channels", nil)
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
			assert.Equal(t, posts, h.Marks().Groups["alpha"].Posts)
		}
		assert.LessOrEqual(t, count()-before, int64(1))
	}
	look(1)
	last := h.Say(flowtest.ChatBob, "two")
	look(2)
	p, err := db.GetChatPost(last.ID)
	require.NoError(t, err)
	require.NoError(t, db.SetChatRead(db.ChatOperator, db.ChatReading{ChannelID: p.ChannelID, Seq: p.Seq}))
	look(0)
}
