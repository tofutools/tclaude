package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type chatMadeChannel struct {
	ID, Address string
	Group       string
	NoGroup     bool `json:"no_group"`
	Private     bool
	ReadOnly    bool `json:"read_only"`
	Deleted     bool `json:"group_deleted"`
	Added       []struct{ ID, Name string }
	NotAdded    []struct{ Agent, Name, Group, Reason string } `json:"not_added"`
}

func (h *chatFlow) makeChannel(conv string, body map[string]any) chatMadeChannel {
	h.t.Helper()
	rec := h.call(conv, http.MethodPost, "/v1/chat/channels", body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out chatMadeChannel
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

type chatMemberSeen struct {
	ID                             string
	Invited, Guest, Admin, Steward bool
}

func (h *chatFlow) membersOf(conv, channel string) (members []chatMemberSeen, steward bool) {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/members?channel="+channel, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Members []chatMemberSeen
		Steward bool
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Members, out.Steward
}

// Scenario: the operator makes a channel in no group, and lets agents of two groups in.
func TestChatUngrouped(t *testing.T) {
	h := newChatFlow(t)
	made := h.makeChannel("", map[string]any{"name": "release", "no_group": true})
	assert.Equal(t, "ch:/release", made.Address)
	assert.Equal(t, []bool{true, true, false, false}, []bool{made.NoGroup, made.Private, made.ReadOnly, made.Deleted})
	assert.Empty(t, made.Group)

	// Nobody sees it who was not let in, by no address.
	for _, ref := range []string{"ch:/release", "ch:release", made.ID} {
		code, _ := h.history(chatAnn, "channel="+ref)
		assert.Equal(t, http.StatusNotFound, code, ref)
	}
	assert.NotContains(t, h.channels(chatAnn, ""), "ch:/release")
	assert.Contains(t, h.channels("", ""), "ch:/release")
	h.mustPost("", "ch:/release", "before anybody came")
	for _, conv := range []string{chatAnn, chatEve} {
		require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:/release", "agent": h.agentID(conv)}).Code)
	}
	for _, ref := range []string{"ch:/release", "ch:release", made.ID} {
		code, texts := h.history(chatEve, "channel="+ref)
		assert.Equal(t, http.StatusOK, code, ref)
		assert.Equal(t, []string{"before anybody came"}, texts)
	}
	assert.Contains(t, h.channels(chatEve, ""), "ch:/release")
	members, _ := h.membersOf(chatEve, "ch:/release")
	assert.Len(t, members, 3)
	for _, m := range members {
		assert.False(t, m.Guest, "there is no group to be a guest of")
	}
	assert.Equal(t, http.StatusForbidden, h.post(chatEve, "dm:"+h.agentID(chatAnn), "psst").Code, "no right to message the others")

	// A post there is unread, and names lead to it.
	h.mustPost(chatEve, "ch:/release", "@ann and @operator, see #/release")
	out, errs, rc := h.cli(chatAnn, "history", "ch:/release", "--unread")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "#/release (ch:/release)")
	var list struct {
		Channels []struct {
			Address string
			Unread  *struct{ Posts, Named int }
		}
	}
	require.NoError(t, json.Unmarshal(h.call("", http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &list))
	for _, c := range list.Channels {
		if c.Address == "ch:/release" && assert.NotNil(t, c.Unread) {
			assert.Equal(t, 1, c.Unread.Named)
		}
	}

	// A channel of a group with the same name is another one.
	h.create(chatAnn, "alpha", "release")
	code, _ := h.history(chatAnn, "channel=ch:release")
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, http.StatusConflict, h.call("", http.MethodPost, "/v1/chat/channels", map[string]any{"name": "release", "no_group": true}).Code)
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodPost, "/v1/chat/channels", map[string]any{"name": "x", "no_group": true, "group": "alpha"}).Code)

	// It is no remnant of a deleted group, and outlives groups.
	kept, err := db.ListChatDeletedGroupChannels()
	require.NoError(t, err)
	assert.Empty(t, kept)
	require.Equal(t, http.StatusOK, h.call("", http.MethodPatch, "/v1/chat/channels", map[string]any{"channel": "ch:/release", "archived": true}).Code)
	assert.NotContains(t, h.channels("", ""), "ch:/release")
	assert.Contains(t, h.channels(chatEve, "?archived=1"), made.ID)
	assert.NotEqual(t, http.StatusOK, h.post(chatEve, made.ID, "late").Code)
	require.Equal(t, http.StatusOK, h.call("", http.MethodPatch, "/v1/chat/channels", map[string]any{"channel": made.ID, "archived": false}).Code)
	h.mustPost(chatEve, "ch:/release", "again")
}

// Scenario: an agent makes one only with the permission for just that, and up to a number.
func TestChatUngrouped_AgentsNeedThePermission(t *testing.T) {
	h := newChatFlow(t)
	make := func(name string) int {
		return h.call(chatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"name": name, "no_group": true}).Code
	}
	for _, slug := range []string{agentd.PermChatChannelsCreate, agentd.PermChatChannelsManage, agentd.PermGroupsAdmin, agentd.PermResourcesWrite} {
		require.NoError(t, db.SetAgentPermissionOverride(chatAnn, slug, db.PermEffectGrant, "test"))
	}
	require.NoError(t, db.AddAgentGroupOwner(mustGroup(t, "alpha"), chatAnn, "test"))
	assert.Equal(t, http.StatusForbidden, make("one"), "no other grant covers it")

	require.NoError(t, db.SetAgentPermissionOverrideWithScope(chatAnn, agentd.PermChatChannelsCreateUngrouped, db.PermEffectGrant, `{"max":["2"]}`, "test"))
	assert.Equal(t, http.StatusOK, make("one"))
	assert.Equal(t, http.StatusOK, make("two"))
	assert.Equal(t, http.StatusConflict, make("three"))
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermChatChannelsCreateUngrouped, db.PermEffectGrant, "test"))
	for _, name := range []string{"three", "four", "five"} {
		assert.Equal(t, http.StatusOK, make(name))
	}
	assert.Equal(t, http.StatusConflict, make("six"), "a grant without a number has the config's, 5")

	members, _ := h.membersOf(chatAnn, "ch:/one")
	assert.Equal(t, []chatMemberSeen{{ID: h.agentID(chatAnn), Invited: true, Admin: true}}, members)
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:/one", "agent": "bob"}).Code)
	assert.NotEqual(t, http.StatusOK, h.call(chatAnn, http.MethodPost, "/v1/chat/members", map[string]any{"channel": "ch:/one", "agent": h.agentID(chatEve)}).Code, "whom she may not message")

	// What the operator says there somebody hears.
	h.mustPost("", "ch:/one", "how is it going?")
	assert.NotEmpty(t, inboxOf(t, chatAnn))
}

// Scenario: members and groups are chosen as a channel is made.
func TestChatChannelCreate_WithMembers(t *testing.T) {
	h := newChatFlow(t)
	made := h.makeChannel("", map[string]any{"name": "all", "no_group": true, "members": []string{"ann", "nobody-here", "ann"}, "groups": []string{"alpha", "beta", "gamma"}})
	added := []string{}
	for _, a := range made.Added {
		added = append(added, a.Name)
	}
	assert.ElementsMatch(t, []string{"ann", "bob", "eve"}, added)
	require.Len(t, made.NotAdded, 2)
	assert.Equal(t, "nobody-here", made.NotAdded[0].Agent)
	assert.Equal(t, "gamma", made.NotAdded[1].Group)
	assert.Equal(t, 1, len(inboxOf(t, chatEve)), "told once")
	members, _ := h.membersOf(chatBob, "ch:/all")
	assert.Len(t, members, 4)

	// An agent can name only its own groups, and only whom it may message.
	out, errs, rc := h.cli(chatAnn, "channels", "create", "plans", "--private", "--member", "bob", "--member", h.agentID(chatEve), "--members-of", "beta")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Added bob")
	assert.NotContains(t, out, "eve")
	assert.Contains(t, errs, "you may not message the agent")
	assert.NotContains(t, errs, "eve", "it learns no name")
	assert.Contains(t, errs, "the group beta: you are in no such group")

	// In an open channel the group's own agents are in anyway.
	open := h.makeChannel("", map[string]any{"name": "open", "group": "alpha", "groups": []string{"alpha", "beta"}})
	require.Len(t, open.Added, 1)
	assert.Equal(t, "eve", open.Added[0].Name)
	code, _ := h.history(chatEve, "channel=ch:alpha/open")
	assert.Equal(t, http.StatusOK, code)
}

// Scenario: the Steward is in channels as such, and hands over.
func TestChatSteward_IsTheRole(t *testing.T) {
	s := newStewardHandoverFlow(t)
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Features == nil {
		cfg.Features = &config.FeaturesConfig{}
	}
	cfg.Features.Chat = true
	require.NoError(t, config.Save(cfg))
	h := &chatFlow{t, s.f}
	first := s.summon()
	next := handoverWorker

	made := h.makeChannel("", map[string]any{"name": "release", "no_group": true, "members": []string{"steward"}})
	require.Len(t, made.Added, 1)
	assert.Equal(t, "steward", made.Added[0].ID)
	both := h.makeChannel("", map[string]any{"name": "both", "no_group": true, "members": []string{"steward", h.agentID(first)}})
	require.Len(t, both.Added, 2)
	later := h.makeChannel("", map[string]any{"name": "later", "no_group": true, "members": []string{h.agentID(first), "steward"}})
	require.Len(t, later.Added, 2, "in either order")
	h.f.HaveGroup("web")
	plans := h.makeChannel("", map[string]any{"name": "plans", "group": "web", "members": []string{"steward"}})
	h.create("", "web", "other")
	h.mustPost("", "ch:/release", "an old post")

	reads := func(conv, channel string) int {
		code, _ := h.history(conv, "channel="+channel)
		return code
	}
	in := func(conv string) {
		t.Helper()
		members, steward := h.membersOf("", "ch:/release")
		assert.True(t, steward)
		found := false
		for _, m := range members {
			if m.ID == h.agentID(conv) {
				found = true
				assert.Equal(t, []bool{true, false}, []bool{m.Steward, m.Invited})
			}
		}
		assert.True(t, found)
		assert.Len(t, members, 2)
		assert.Equal(t, http.StatusOK, reads(conv, "ch:web/plans"), "as a guest")
		assert.Equal(t, http.StatusNotFound, reads(conv, "ch:web/other"), "nowhere else in the group")
		assert.Contains(t, h.channels(conv, ""), "ch:web/plans")
		assert.Contains(t, h.channels(conv, ""), "ch:/release")
	}
	in(first)
	assert.Equal(t, http.StatusNotFound, reads(next, "ch:/release"))
	members, _ := h.membersOf("", both.ID)
	assert.Len(t, members, 2, "the same agent once")
	assert.Equal(t, http.StatusConflict, h.call(first, http.MethodDelete, "/v1/chat/members?channel="+made.ID+"&agent=me", nil).Code)
	added := h.makeChannel("", map[string]any{"name": "added", "no_group": true, "members": []string{"steward"}})
	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/chat/members", map[string]any{"channel": added.ID, "agent": h.agentID(first)}).Code)
	heard := len(inboxOf(t, first))
	h.mustPost("", added.ID, "somebody hears it")
	assert.Len(t, inboxOf(t, first), heard+1)
	c, err := db.GetChatChannel(made.ID)
	require.NoError(t, err)

	s.mustHandover(next, "keep")
	// Before it reads anything, and with nothing sent to it: what reaches its pane counts as read.
	unread, err := db.ChatUnreadOf(h.agentID(next), []string{made.ID})
	require.NoError(t, err)
	if u := unread[made.ID]; u != nil {
		assert.Zero(t, u.Posts, "what was there before it took the seat is not new")
	}
	code, texts := h.history(next, "channel=ch:/release")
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
	before, old := len(inboxOf(t, next)), len(inboxOf(t, first))
	h.mustPost("", "ch:/release", "@steward, please look")
	assert.Len(t, inboxOf(t, next), before+1)
	assert.Len(t, inboxOf(t, first), old)

	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodPost, "/v1/chat/invitations", map[string]any{"channel": made.ID, "agent": "steward"}).Code)
	require.Equal(t, http.StatusOK, h.call("", http.MethodDelete, "/v1/chat/members?channel="+made.ID+"&agent=steward", nil).Code)
	assert.Equal(t, http.StatusNotFound, reads(next, "ch:/release"))
}
