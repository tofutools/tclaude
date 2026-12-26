package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func (h *chatFlow) setAdmin(conv, method, channel, who string) (code int, admins int) {
	h.t.Helper()
	path, body := "/v1/chat/admins", any(map[string]any{"channel": channel, "agent": who})
	if method == http.MethodDelete {
		path, body = path+"?"+url.Values{"channel": {channel}, "agent": {who}}.Encode(), nil
	}
	rec := h.call(conv, method, path, body)
	var out struct {
		Admins int `json:"admins"`
	}
	if rec.Code == http.StatusOK {
		require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec.Code, out.Admins
}

type chatChannelNow struct {
	ID             string   `json:"id"`
	Address        string   `json:"address"`
	Admins         []string `json:"admins"`
	Version        int64    `json:"version"`
	MembersVersion int64    `json:"members_version"`
}

// channelNow is the channel in the operator's list and at the top of its history, which say
// the same of it.
func (h *chatFlow) channelNow(address string) chatChannelNow {
	h.t.Helper()
	var list struct {
		Channels []chatChannelNow `json:"channels"`
	}
	rec := h.call("", http.MethodGet, "/v1/chat/channels?along=1", nil)
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &list))
	i := slices.IndexFunc(list.Channels, func(c chatChannelNow) bool { return c.Address == address })
	require.GreaterOrEqual(h.t, i, 0, rec.Body.String())
	var top struct {
		Channel chatChannelNow `json:"channel"`
	}
	rec = h.call("", http.MethodGet, "/v1/chat/history?channel="+address, nil)
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &top))
	assert.Equal(h.t, list.Channels[i], top.Channel)
	return top.Channel
}

func (h *chatFlow) ask(conv, channel, who string) int {
	return h.call(conv, http.MethodPost, "/v1/chat/invitations", map[string]any{"channel": channel, "agent": who}).Code
}

func (h *chatFlow) answer(conv, channel string, join bool) int {
	return h.call(conv, http.MethodPost, "/v1/chat/invitations/answer", map[string]any{"channel": channel, "join": join}).Code
}

// pending names who is invited to the channel and has not answered.
func (h *chatFlow) pending(channel string) []string {
	h.t.Helper()
	var out struct {
		Pending []struct {
			Name string `json:"name"`
		} `json:"pending"`
	}
	rec := h.call("", http.MethodGet, "/v1/chat/members?channel="+channel, nil)
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	names := []string{}
	for _, p := range out.Pending {
		names = append(names, p.Name)
	}
	return names
}

// Scenario: whoever makes a channel is its admin, makes Bob one too, and Bob does what an
// admin does. A deny, leaving the channel or leaving the group end that.
func TestChatAdmins(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.create(chatAnn, "alpha", "ui")
	ann, bob := chatAgentID(t, chatAnn), chatAgentID(t, chatBob)
	assert.Equal(t, []string{ann}, h.channelNow("ch:alpha/ui").Admins)

	rename := func(conv, descr string) int { return h.edit(conv, "ch:alpha/ui", map[string]any{"description": descr}) }
	assert.Equal(t, http.StatusForbidden, rename(chatBob, "x"))
	code, _ := h.setAdmin(chatBob, http.MethodPost, "ch:ui", "me")
	assert.Equal(t, http.StatusForbidden, code, "nobody makes themselves one")
	code, admins := h.setAdmin(chatAnn, http.MethodPost, "ch:ui", "bob")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, 2, admins)
	assert.Equal(t, []string{ann, bob}, h.channelNow("ch:alpha/ui").Admins)
	require.Equal(t, http.StatusOK, rename(chatBob, "x"))

	for what, who := range map[string][2]string{"not in it": {"ch:alpha/ui", "eve"}, "the operator": {"ch:alpha/ui", "operator"}, "a main channel": {"ch:alpha/main", "bob"}} {
		code, _ = h.setAdmin("", http.MethodPost, who[0], who[1])
		assert.Equal(t, http.StatusBadRequest, code, what)
	}

	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, rename(chatBob, "y"), "only while he can post there")
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatPost, db.PermEffectGrant, "test"))
	require.Equal(t, http.StatusOK, rename(chatBob, "y"))

	// Who comes back to the group is an ordinary member.
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, chatBob))
	assert.Equal(t, []string{ann}, h.channelNow("ch:alpha/ui").Admins)
	h.f.HaveMember("alpha", chatBob)
	assert.Equal(t, http.StatusForbidden, rename(chatBob, "z"))

	// The last one may go; then the operator makes a new one.
	code, admins = h.setAdmin(chatAnn, http.MethodDelete, "ch:ui", "me")
	require.Equal(t, http.StatusOK, code)
	assert.Zero(t, admins)
	assert.Empty(t, h.channelNow("ch:alpha/ui").Admins)
	assert.Equal(t, http.StatusForbidden, rename(chatAnn, "z"), "having made it is nothing any more")
	code, _ = h.setAdmin("", http.MethodPost, "ch:alpha/ui", "cat")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, http.StatusOK, rename(chatCat, "z"))

	// Taken out of a private channel, one is no admin of it either.
	h.private(chatAnn, "plans")
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:plans", "bob"))
	code, _ = h.setAdmin(chatAnn, http.MethodPost, "ch:plans", "bob")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, http.StatusOK, h.uninvite(chatBob, "ch:plans", "ann"))
	require.Equal(t, http.StatusOK, h.invite(chatBob, "ch:plans", "ann"))
	assert.Equal(t, []string{bob}, h.channelNow("ch:alpha/plans").Admins)
	assert.Equal(t, http.StatusForbidden, h.uninvite(chatAnn, "ch:plans", "bob"))
}

// Scenario: Ann invites Bob to a private channel. He sees its name and what it is for and no
// more until he joins; Cat declines, and what does not hold any more lets nobody in.
func TestChatInvitations(t *testing.T) {
	h := newChatFlowWithCat(t)
	rec := h.call(chatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "plans", "private": true, "description": "The next release"})
	require.Equal(t, http.StatusOK, rec.Code)
	h.mustPost(chatAnn, "ch:plans", "secret")
	reads := func(conv string) bool {
		code, _ := h.history(conv, "channel=ch:alpha/plans")
		return code == http.StatusOK
	}
	require.Equal(t, http.StatusOK, h.ask(chatAnn, "ch:plans", "bob"))
	require.Equal(t, http.StatusOK, h.ask(chatAnn, "ch:plans", "bob"), "again changes nothing")
	require.Len(t, inboxOf(t, chatBob), 1)
	mail := inboxOf(t, chatBob)[0]
	assert.Contains(t, mail.Body, "ann invites you to the private channel ch:alpha/plans.\nIt is for: The next release\n")
	assert.False(t, reads(chatBob))
	assert.Equal(t, []string{"bob"}, h.pending("ch:alpha/plans"))
	seen := h.call(chatBob, http.MethodGet, "/v1/chat/invitations", nil).Body.String()
	assert.Contains(t, seen, "The next release")
	assert.NotContains(t, seen, "secret")
	assert.Equal(t, http.StatusNotFound, h.ask(chatBob, "ch:alpha/plans", "cat"), "who is only invited invites nobody")
	assert.Equal(t, http.StatusNotFound, h.answer(chatCat, "ch:alpha/plans", true), "it is Bob's")
	require.Equal(t, http.StatusOK, h.answer(chatBob, "ch:alpha/plans", true))
	assert.True(t, reads(chatBob))
	assert.Empty(t, h.pending("ch:alpha/plans"))
	assert.Equal(t, http.StatusForbidden, h.ask(chatBob, "ch:plans", "cat"), "a plain member invites nobody")

	require.Equal(t, http.StatusOK, h.ask(chatAnn, "ch:plans", "cat"))
	declined := h.call(chatCat, http.MethodPost, "/v1/chat/invitations/answer", map[string]any{"channel": "plans", "join": false})
	require.Equal(t, http.StatusOK, declined.Code)
	assert.NotContains(t, declined.Body.String(), "admins")
	assert.False(t, reads(chatCat))
	assert.Equal(t, http.StatusNotFound, h.answer(chatCat, "plans", true))

	void := func(why string, change, back func()) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.ask("", "ch:alpha/plans", "cat"))
		_, err := db.RemoveChatInvitation(h.channelNow("ch:alpha/plans").ID, chatAgentID(t, chatCat))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, h.ask(chatAnn, "ch:plans", "cat"))
		change()
		assert.Equal(t, http.StatusConflict, h.answer(chatCat, "plans", true), why)
		assert.NotContains(t, h.call(chatCat, http.MethodGet, "/v1/chat/invitations", nil).Body.String(), "plans", why)
		back()
		assert.False(t, reads(chatCat), why)
	}
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	void("Ann is no admin any more", func() { h.setAdmin(chatAnn, http.MethodDelete, "ch:plans", "me") },
		func() { h.setAdmin("", http.MethodPost, "ch:alpha/plans", "ann") })
	void("Cat may not read it", func() {
		require.NoError(t, db.SetAgentPermissionOverride(chatCat, agentd.PermChatRead, db.PermEffectDeny, "test"))
	}, func() {
		require.NoError(t, db.SetAgentPermissionOverride(chatCat, agentd.PermChatRead, db.PermEffectGrant, "test"))
	})
	void("Cat left the group", func() { require.NoError(t, db.RemoveAgentGroupMember(g.ID, chatCat)) }, func() { h.f.HaveMember("alpha", chatCat) })
	void("the channel is archived", func() { h.edit(chatAnn, "ch:plans", map[string]any{"archived": true}) },
		func() { h.edit(chatAnn, "ch:plans", map[string]any{"archived": false}) })

	// Taken back.
	require.Equal(t, http.StatusOK, h.ask(chatAnn, "ch:plans", "cat"))
	q := url.Values{"channel": {"ch:plans"}, "agent": {"cat"}}.Encode()
	assert.Equal(t, http.StatusForbidden, h.call(chatBob, http.MethodDelete, "/v1/chat/invitations?"+q, nil).Code)
	assert.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/invitations?"+q, nil).Code)
	assert.Equal(t, http.StatusNotFound, h.answer(chatCat, "plans", true))

	// By an admin who may message her no longer.
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	require.Equal(t, http.StatusOK, h.ask(chatAnn, "ch:plans", "eve"))
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermMessageDirect, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusConflict, h.answer(chatEve, "plans", true))
	assert.Empty(t, h.pending("ch:alpha/plans"))

	// From outside the group: Eve is a guest once she joins.
	assert.Equal(t, http.StatusForbidden, h.ask(chatAnn, "ch:plans", "eve"), "Ann may not message Eve")
	require.Equal(t, http.StatusOK, h.ask("", "ch:alpha/plans", "eve"))
	require.Equal(t, http.StatusOK, h.answer(chatEve, "ch:alpha/plans", true))
	assert.True(t, reads(chatEve))
}

// Scenario: an agent may have made 5 active channels, in all groups together, or what a
// grant says, and archiving one makes room.
func TestChatOwnLimit(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.f.HaveMember("beta", chatAnn)
	make := func(conv, group, name string) (int, []string) {
		t.Helper()
		rec := h.call(conv, http.MethodPost, "/v1/chat/channels", map[string]any{"group": group, "name": name})
		var out struct {
			Code     string                     `json:"code"`
			Channels []struct{ Address string } `json:"channels"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		if rec.Code == http.StatusOK {
			return rec.Code, nil
		}
		assert.Equal(t, "chat_own_limit", out.Code)
		made := []string{}
		for _, c := range out.Channels {
			made = append(made, c.Address)
		}
		return rec.Code, made
	}
	for i := range 5 {
		code, _ := make(chatAnn, []string{"alpha", "beta"}[i%2], fmt.Sprint("c", i))
		require.Equal(t, http.StatusOK, code)
	}
	code, made := make(chatAnn, "alpha", "more")
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, []string{"ch:alpha/c0", "ch:beta/c1", "ch:alpha/c2", "ch:beta/c3", "ch:alpha/c4"}, made)
	code, _ = make(chatBob, "alpha", "bobs")
	assert.Equal(t, http.StatusOK, code, "Bob has made none")

	c0 := h.channelNow("ch:alpha/c0").ID
	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/c0", map[string]any{"archived": true}))
	code, _ = make(chatAnn, "alpha", "more")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, http.StatusConflict, h.edit(chatAnn, c0, map[string]any{"archived": false}), "open again counts again")
	assert.Equal(t, http.StatusOK, h.edit("", c0, map[string]any{"archived": false}), "the operator has no limit")

	grant := func(scope string) {
		t.Helper()
		require.NoError(t, db.SetAgentPermissionOverrideWithScope(chatAnn, agentd.PermChatChannelsCreate, db.PermEffectGrant, scope, "test"))
	}
	grant(`{"max":["7"]}`)
	code, _ = make(chatAnn, "beta", "seventh")
	assert.Equal(t, http.StatusOK, code)
	code, _ = make(chatAnn, "beta", "eighth")
	assert.Equal(t, http.StatusConflict, code)
	grant(`{"group":["beta"],"max":["9"]}`)
	code, _ = make(chatAnn, "alpha", "eighth")
	assert.Equal(t, http.StatusConflict, code, "in alpha it is the 5 of a member")
	code, _ = make(chatAnn, "beta", "eighth")
	assert.Equal(t, http.StatusOK, code)
	grant("")
	code, _ = make(chatAnn, "alpha", "ninth")
	assert.Equal(t, http.StatusOK, code, "no number, no limit")

	// Another admin opens Ann's channel past her limit. She cannot, also when she has no
	// right to make channels any more.
	grant(`{"max":["1"]}`)
	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/c0", map[string]any{"archived": true}))
	assert.Equal(t, http.StatusConflict, h.edit(chatAnn, c0, map[string]any{"archived": false}))
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermChatChannelsCreate, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusConflict, h.edit(chatAnn, c0, map[string]any{"archived": false}))
	admin, _ := h.setAdmin("", http.MethodPost, c0, "bob")
	require.Equal(t, http.StatusConflict, admin, "not while it is archived")
	require.Equal(t, http.StatusOK, h.edit("", c0, map[string]any{"archived": false}))
	admin, _ = h.setAdmin("", http.MethodPost, c0, "bob")
	require.Equal(t, http.StatusOK, admin)
	require.Equal(t, http.StatusOK, h.edit(chatBob, c0, map[string]any{"archived": true}))
	assert.Equal(t, http.StatusOK, h.edit(chatBob, c0, map[string]any{"archived": false}))
	grant("")

	// A lower number counts too, and 0 in the config leaves only who has a grant.
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(chatBob, agentd.PermChatChannelsCreate, db.PermEffectGrant, `{"max":["1"]}`, "test"))
	code, _ = make(chatBob, "alpha", "second")
	assert.Equal(t, http.StatusConflict, code)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}, Chat: &config.ChatConfig{MaxChannelsPerAgent: new(int)}}))
	code, _ = make(chatCat, "alpha", "cats")
	assert.Equal(t, http.StatusConflict, code)
	code, _ = make(chatAnn, "alpha", "tenth")
	assert.Equal(t, http.StatusOK, code)
}

// Scenario: an owner of the group whose own grant says 3 hands on 3 at most, there and to
// themselves, though ownership has no number.
func TestChatOwnLimit_IsNotHandedOnHigher(t *testing.T) {
	h := newChatFlow(t)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, chatAnn, "test"))
	grantScoped(t, h.f, chatAnn, agentd.PermPermissionsGrant, nil)
	grantScoped(t, h.f, chatAnn, agentd.PermChatChannelsCreate, map[string]any{"group": []string{"alpha"}, "max": []string{"3"}})
	for scope, code := range map[string]int{`{"group":["alpha"],"max":["3"]}`: http.StatusOK, `{"group":["alpha"],"max":["4"]}`: http.StatusForbidden, `{"group":["alpha"]}`: http.StatusForbidden} {
		for _, who := range []string{chatBob, chatAnn} {
			rec := h.call(chatAnn, http.MethodPost, "/v1/permissions/grant", map[string]any{"target": who, "slug": agentd.PermChatChannelsCreate, "scope": json.RawMessage(scope)})
			assert.Equal(t, code, rec.Code, scope+rec.Body.String())
		}
	}
}

// Scenario: an owner of two groups with a 3 for both cannot narrow their own grant to one,
// after which the 3 would hold no longer in the other.
func TestChatOwnLimit_IsNotShed(t *testing.T) {
	h := newChatFlow(t)
	for _, group := range []string{"alpha", "beta"} {
		g, err := db.GetAgentGroupByName(group)
		require.NoError(t, err)
		require.NoError(t, db.AddAgentGroupOwner(g.ID, chatAnn, "test"))
	}
	grantScoped(t, h.f, chatAnn, agentd.PermPermissionsGrant, nil)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.ReplaceAgentGroupPermissionGrants(g.ID, []db.PermissionGrant{{Slug: agentd.PermChatChannelsCreate, Scope: `{"max":["3"]}`, ScopeSpecified: true}}, "test"))
	grant := func(who, scope string) int {
		return h.call(chatAnn, http.MethodPost, "/v1/permissions/grant", map[string]any{"target": who, "slug": agentd.PermChatChannelsCreate, "scope": json.RawMessage(scope)}).Code
	}
	assert.Equal(t, http.StatusForbidden, grant(chatAnn, `{"group":["beta"],"max":["3"]}`), "a 3 from the group's grant")
	grantScoped(t, h.f, chatAnn, agentd.PermChatChannelsCreate, map[string]any{"max": []string{"3"}})
	assert.Equal(t, http.StatusForbidden, grant(chatAnn, `{"group":["beta"],"max":["3"]}`), "a 3 of her own")
	assert.Equal(t, http.StatusOK, grant(chatBob, `{"group":["beta"],"max":["3"]}`), "to somebody else it is no more than they have")
	assert.Equal(t, http.StatusForbidden, grant(chatBob, `{"group":["alpha"],"max":["9"]}`))
	assert.Equal(t, http.StatusOK, grant(chatAnn, `{"max":["2"]}`), "a lower number everywhere")
}

// Scenario: the page reads who is in a channel again when members_version went up, and only
// then. None of it is new to read for anybody.
func TestChatMembersVersion(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.private(chatAnn, "plans")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	last := h.channelNow("ch:alpha/plans")
	step := func(what string, rises bool, change func()) {
		t.Helper()
		change()
		now := h.channelNow("ch:alpha/plans")
		assert.Equal(t, rises, now.MembersVersion > last.MembersVersion, what)
		assert.Greater(t, now.Version, last.Version, what)
		last = now
	}
	ok := func(code int) { t.Helper(); require.Equal(t, http.StatusOK, code) }
	step("a post", false, func() { h.mustPost(chatAnn, "ch:plans", "hi") })
	step("invited", true, func() { ok(h.ask(chatAnn, "ch:plans", "bob")) })
	step("joined", true, func() { ok(h.answer(chatBob, "plans", true)) })
	step("an admin", true, func() { h.setAdmin(chatAnn, http.MethodPost, "ch:plans", "bob") })
	step("no admin", true, func() { h.setAdmin(chatAnn, http.MethodDelete, "ch:plans", "bob") })
	step("taken out", true, func() { ok(h.uninvite(chatAnn, "ch:plans", "bob")) })
	step("the operator", true, func() { ok(h.invite(chatAnn, "ch:plans", "operator")) })
	step("left the group", true, func() { require.NoError(t, db.RemoveAgentGroupMember(g.ID, chatCat)) })
	step("joined the group", true, func() { h.f.HaveMember("alpha", chatCat) })
	step("an owner", true, func() { require.NoError(t, db.AddAgentGroupOwner(g.ID, chatCat, "test")) })
}

// Scenario: an agent does all of it from the CLI.
func TestChatAdmins_CLI(t *testing.T) {
	h := newChatFlowWithCat(t)
	run := func(conv string, args ...string) string {
		t.Helper()
		out, errs, rc := h.cli(conv, append([]string{"channels"}, args...)...)
		require.Zero(t, rc, errs)
		return out
	}
	run(chatAnn, "create", "plans", "--private", "--description", "The next release")
	assert.Equal(t, "bob is invited to ch:alpha/plans.\n", run(chatAnn, "invite", "ch:plans", "bob"))
	assert.Contains(t, run(chatAnn, "members", "ch:plans"), "has not answered")
	assert.Contains(t, run(chatBob, "invitations"), "alpha/plans  by ann")
	assert.Contains(t, run(chatBob, "join", "ch:alpha/plans"), "You are in ch:alpha/plans now.")
	assert.Equal(t, "No invitations.\n", run(chatBob, "invitations"))
	assert.Equal(t, "bob is now an admin of ch:alpha/plans.\n", run(chatAnn, "admins", "add", "ch:plans", "bob"))
	run(chatBob, "invite", "ch:plans", "cat")
	assert.Equal(t, "cat is no longer invited to ch:alpha/plans.\n", run(chatBob, "invite", "ch:plans", "cat", "--cancel"))
	run(chatBob, "invite", "ch:plans", "cat")
	assert.Equal(t, "Declined the invitation to ch:alpha/plans.\n", run(chatCat, "decline", "ch:alpha/plans"))
	run(chatBob, "remove", "ch:plans", "ann")
	assert.Contains(t, run(chatBob, "admins", "remove", "ch:plans", "me"), "has no admins now")

	for i := range 4 {
		run(chatAnn, "create", fmt.Sprint("c", i))
	}
	_, errs, rc := h.cli(chatAnn, "channels", "create", "more")
	assert.NotZero(t, rc)
	assert.True(t, strings.Contains(errs, "you may have made 5 active channels, and have 5: ch_") && strings.Contains(errs, "ch:alpha/c3"), errs)
}
