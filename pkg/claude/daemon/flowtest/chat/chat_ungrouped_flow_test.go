package chat_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: the operator makes a channel in no group, and lets agents of two groups in.
func TestChatUngrouped(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	made := h.MakeChannel("", map[string]any{"name": "release", "no_group": true})
	assert.Equal(t, "ch:/release", made.Address)
	assert.Equal(t, []bool{true, true, false, false}, []bool{made.NoGroup, made.Private, made.ReadOnly, made.Deleted})
	assert.Empty(t, made.Group)

	// Nobody sees it who was not let in, by no address.
	for _, ref := range []string{"ch:/release", "ch:release", made.ID} {
		code, _ := h.History(flowtest.ChatAnn, "channel="+ref)
		assert.Equal(t, http.StatusNotFound, code, ref)
	}
	assert.NotContains(t, h.Channels(flowtest.ChatAnn, ""), "ch:/release")
	assert.Contains(t, h.Channels("", ""), "ch:/release")
	h.MustPost("", "ch:/release", "before anybody came")
	for _, conv := range []string{flowtest.ChatAnn, flowtest.ChatEve} {
		require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:/release", "agent": h.AgentID(conv)}).Code)
	}
	for _, ref := range []string{"ch:/release", "ch:release", made.ID} {
		code, texts := h.History(flowtest.ChatEve, "channel="+ref)
		assert.Equal(t, http.StatusOK, code, ref)
		assert.Equal(t, []string{"before anybody came"}, texts)
	}
	assert.Contains(t, h.Channels(flowtest.ChatEve, ""), "ch:/release")
	members, _ := h.MembersOf(flowtest.ChatEve, "ch:/release")
	assert.Len(t, members, 3)
	for _, m := range members {
		assert.False(t, m.Guest, "there is no group to be a guest of")
	}
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatEve, "dm:"+h.AgentID(flowtest.ChatAnn), "psst").Code, "no right to message the others")

	// A post there is unread, and names lead to it.
	h.MustPost(flowtest.ChatEve, "ch:/release", "@ann and @operator, see #/release")
	out, errs, rc := h.Cli(flowtest.ChatAnn, "history", "ch:/release", "--unread")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "#/release (ch:/release)")
	var list struct {
		Channels []struct {
			Address string
			Unread  *struct{ Posts, Named int }
		}
	}
	require.NoError(t, json.Unmarshal(h.Call("", http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &list))
	for _, c := range list.Channels {
		if c.Address == "ch:/release" && assert.NotNil(t, c.Unread) {
			assert.Equal(t, 1, c.Unread.Named)
		}
	}

	// A channel of a group with the same name is another one.
	h.Create(flowtest.ChatAnn, "alpha", "release")
	code, _ := h.History(flowtest.ChatAnn, "channel=ch:release")
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, http.StatusConflict, h.Call("", http.MethodPost, "/v1/chat/channels", map[string]any{"name": "release", "no_group": true}).Code)
	assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodPost, "/v1/chat/channels", map[string]any{"name": "x", "no_group": true, "group": "alpha"}).Code)

	// It is no remnant of a deleted group, and outlives groups.
	kept, err := db.ListChatDeletedGroupChannels()
	require.NoError(t, err)
	assert.Empty(t, kept)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPatch, "/v1/chat/channels", map[string]any{"channel": "ch:/release", "archived": true}).Code)
	assert.NotContains(t, h.Channels("", ""), "ch:/release")
	assert.Contains(t, h.Channels(flowtest.ChatEve, "?archived=1"), made.ID)
	assert.NotEqual(t, http.StatusOK, h.Post(flowtest.ChatEve, made.ID, "late").Code)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPatch, "/v1/chat/channels", map[string]any{"channel": made.ID, "archived": false}).Code)
	h.MustPost(flowtest.ChatEve, "ch:/release", "again")
}

// Scenario: an agent makes one only with the permission for just that, and up to a number.
func TestChatUngrouped_AgentsNeedThePermission(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	make := func(name string) int {
		return h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"name": name, "no_group": true}).Code
	}
	for _, slug := range []string{agentd.PermChatChannelsCreate, agentd.PermChatChannelsManage, agentd.PermGroupsAdmin, agentd.PermResourcesWrite} {
		require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, slug, db.PermEffectGrant, "test"))
	}
	require.NoError(t, db.AddAgentGroupOwner(mustGroup(t, "alpha"), flowtest.ChatAnn, "test"))
	assert.Equal(t, http.StatusForbidden, make("one"), "no other grant covers it")

	require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatAnn, agentd.PermChatChannelsCreateUngrouped, db.PermEffectGrant, `{"max":["2"]}`, "test"))
	assert.Equal(t, http.StatusOK, make("one"))
	assert.Equal(t, http.StatusOK, make("two"))
	assert.Equal(t, http.StatusConflict, make("three"))
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermChatChannelsCreateUngrouped, db.PermEffectGrant, "test"))
	for _, name := range []string{"three", "four", "five"} {
		assert.Equal(t, http.StatusOK, make(name))
	}
	assert.Equal(t, http.StatusConflict, make("six"), "a grant without a number has the config's, 5")

	members, _ := h.MembersOf(flowtest.ChatAnn, "ch:/one")
	assert.Equal(t, []flowtest.ChatMemberSeen{{ID: h.AgentID(flowtest.ChatAnn), Invited: true, Admin: true}}, members)
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:/one", "agent": "bob"}).Code)
	assert.NotEqual(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:/one", "agent": h.AgentID(flowtest.ChatEve)}).Code, "whom she may not message")

	// What the operator says there somebody hears.
	h.MustPost("", "ch:/one", "how is it going?")
	assert.NotEmpty(t, flowtest.InboxOf(t, flowtest.ChatAnn))
}

// Scenario: members and groups are chosen as a channel is made.
func TestChatChannelCreate_WithMembers(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	made := h.MakeChannel("", map[string]any{"name": "all", "no_group": true, "members": []string{"ann", "nobody-here", "ann"}, "groups": []string{"alpha", "beta", "gamma"}})
	added := []string{}
	for _, a := range made.Added {
		added = append(added, a.Name)
	}
	assert.ElementsMatch(t, []string{"ann", "bob", "eve"}, added)
	require.Len(t, made.NotAdded, 2)
	assert.Equal(t, "nobody-here", made.NotAdded[0].Agent)
	assert.Equal(t, "gamma", made.NotAdded[1].Group)
	assert.Equal(t, 1, len(flowtest.InboxOf(t, flowtest.ChatEve)), "told once")
	members, _ := h.MembersOf(flowtest.ChatBob, "ch:/all")
	assert.Len(t, members, 4)

	// An agent can name only its own groups, and only whom it may message.
	out, errs, rc := h.Cli(flowtest.ChatAnn, "channels", "create", "plans", "--private", "--member", "bob", "--member", h.AgentID(flowtest.ChatEve), "--members-of", "beta")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Added bob")
	assert.NotContains(t, out, "eve")
	assert.Contains(t, errs, "you may not message the agent")
	assert.NotContains(t, errs, "eve", "it learns no name")
	assert.Contains(t, errs, "the group beta: you are in no such group")

	// In an open channel the group's own agents are in anyway.
	open := h.MakeChannel("", map[string]any{"name": "open", "group": "alpha", "groups": []string{"alpha", "beta"}})
	require.Len(t, open.Added, 1)
	assert.Equal(t, "eve", open.Added[0].Name)
	code, _ := h.History(flowtest.ChatEve, "channel=ch:alpha/open")
	assert.Equal(t, http.StatusOK, code)
}

// Scenario: the Steward is in channels as such, and hands over.
func TestChatSteward_IsTheRole(t *testing.T) {
	s := flowtest.NewStewardHandoverFlow(t)
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Features == nil {
		cfg.Features = &config.FeaturesConfig{}
	}
	cfg.Features.Chat = true
	require.NoError(t, config.Save(cfg))
	h := &flowtest.ChatFlow{T: t, F: s.F}
	first := s.Summon()
	next := flowtest.HandoverWorker

	made := h.MakeChannel("", map[string]any{"name": "release", "no_group": true, "members": []string{"steward"}})
	require.Len(t, made.Added, 1)
	assert.Equal(t, "steward", made.Added[0].ID)
	both := h.MakeChannel("", map[string]any{"name": "both", "no_group": true, "members": []string{"steward", h.AgentID(first)}})
	require.Len(t, both.Added, 2)
	later := h.MakeChannel("", map[string]any{"name": "later", "no_group": true, "members": []string{h.AgentID(first), "steward"}})
	require.Len(t, later.Added, 2, "in either order")
	h.F.HaveGroup("web")
	plans := h.MakeChannel("", map[string]any{"name": "plans", "group": "web", "members": []string{"steward"}})
	h.Create("", "web", "other")
	h.MustPost("", "ch:/release", "an old post")

	reads := func(conv, channel string) int {
		code, _ := h.History(conv, "channel="+channel)
		return code
	}
	in := func(conv string) {
		t.Helper()
		members, steward := h.MembersOf("", "ch:/release")
		assert.True(t, steward)
		found := false
		for _, m := range members {
			if m.ID == h.AgentID(conv) {
				found = true
				assert.Equal(t, []bool{true, false}, []bool{m.Steward, m.Invited})
			}
		}
		assert.True(t, found)
		assert.Len(t, members, 2)
		assert.Equal(t, http.StatusOK, reads(conv, "ch:web/plans"), "as a guest")
		assert.Equal(t, http.StatusNotFound, reads(conv, "ch:web/other"), "nowhere else in the group")
		assert.Contains(t, h.Channels(conv, ""), "ch:web/plans")
		assert.Contains(t, h.Channels(conv, ""), "ch:/release")
	}
	in(first)
	assert.Equal(t, http.StatusNotFound, reads(next, "ch:/release"))
	members, _ := h.MembersOf("", both.ID)
	assert.Len(t, members, 2, "the same agent once")
	assert.Equal(t, http.StatusConflict, h.Call(first, http.MethodDelete, "/v1/chat/members?channel="+made.ID+"&agent=me", nil).Code)
	added := h.MakeChannel("", map[string]any{"name": "added", "no_group": true, "members": []string{"steward"}})
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/chat/members", map[string]any{"channel": added.ID, "agent": h.AgentID(first)}).Code)
	heard := len(flowtest.InboxOf(t, first))
	h.MustPost("", added.ID, "somebody hears it")
	assert.Len(t, flowtest.InboxOf(t, first), heard+1)
	c, err := db.GetChatChannel(made.ID)
	require.NoError(t, err)

	s.MustHandover(next, "keep")
	// Before it reads anything, and with nothing sent to it: what reaches its pane counts as read.
	unread, err := db.ChatUnreadOf(h.AgentID(next), []string{made.ID})
	require.NoError(t, err)
	if u := unread[made.ID]; u != nil {
		assert.Zero(t, u.Posts, "what was there before it took the seat is not new")
	}
	code, texts := h.History(next, "channel=ch:/release")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"an old post"}, texts, "it reads what was written before")
	in(next)
	for _, ref := range []string{"ch:/release", made.ID, "ch:web/plans", plans.ID} {
		assert.Equal(t, http.StatusNotFound, reads(first, ref), ref)
	}
	for _, id := range []string{both.ID, later.ID, added.ID} {
		assert.Equal(t, http.StatusOK, reads(first, id), "it is in that one as itself too")
	}
	now, err := db.GetChatChannel(made.ID)
	require.NoError(t, err)
	assert.Greater(t, now.MembersVersion, c.MembersVersion, "open pages read the members again")

	// A name reaches who has the seat.
	before, old := len(flowtest.InboxOf(t, next)), len(flowtest.InboxOf(t, first))
	h.MustPost("", "ch:/release", "@steward, please look")
	assert.Len(t, flowtest.InboxOf(t, next), before+1)
	assert.Len(t, flowtest.InboxOf(t, first), old)

	assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodPost, "/v1/chat/invitations", map[string]any{"channel": made.ID, "agent": "steward"}).Code)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodDelete, "/v1/chat/members?channel="+made.ID+"&agent=steward", nil).Code)
	assert.Equal(t, http.StatusNotFound, reads(next, "ch:/release"))
}
