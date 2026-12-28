package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: whoever makes a channel is its admin, makes Bob one too, and Bob does what an
// admin does. A deny, leaving the channel or leaving the group end that.
func TestChatAdmins(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.Create(flowtest.ChatAnn, "alpha", "ui")
	ann, bob := flowtest.ChatAgentID(t, flowtest.ChatAnn), flowtest.ChatAgentID(t, flowtest.ChatBob)
	assert.Equal(t, []string{ann}, h.ChannelNow("ch:alpha/ui").Admins)

	rename := func(conv, descr string) int { return h.Edit(conv, "ch:alpha/ui", map[string]any{"description": descr}) }
	assert.Equal(t, http.StatusForbidden, rename(flowtest.ChatBob, "x"))
	code, _ := h.SetAdmin(flowtest.ChatBob, http.MethodPost, "ch:ui", "me")
	assert.Equal(t, http.StatusForbidden, code, "nobody makes themselves one")
	code, admins := h.SetAdmin(flowtest.ChatAnn, http.MethodPost, "ch:ui", "bob")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, 2, admins)
	assert.Equal(t, []string{ann, bob}, h.ChannelNow("ch:alpha/ui").Admins)
	require.Equal(t, http.StatusOK, rename(flowtest.ChatBob, "x"))

	for what, who := range map[string][2]string{"not in it": {"ch:alpha/ui", "eve"}, "the operator": {"ch:alpha/ui", "operator"}, "a main channel": {"ch:alpha/main", "bob"}} {
		code, _ = h.SetAdmin("", http.MethodPost, who[0], who[1])
		assert.Equal(t, http.StatusBadRequest, code, what)
	}

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, rename(flowtest.ChatBob, "y"), "only while he can post there")
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectGrant, "test"))
	require.Equal(t, http.StatusOK, rename(flowtest.ChatBob, "y"))

	// Who comes back to the group is an ordinary member.
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, flowtest.ChatBob))
	assert.Equal(t, []string{ann}, h.ChannelNow("ch:alpha/ui").Admins)
	h.F.HaveMember("alpha", flowtest.ChatBob)
	assert.Equal(t, http.StatusForbidden, rename(flowtest.ChatBob, "z"))

	// The last one may go; then the operator makes a new one.
	code, admins = h.SetAdmin(flowtest.ChatAnn, http.MethodDelete, "ch:ui", "me")
	require.Equal(t, http.StatusOK, code)
	assert.Zero(t, admins)
	assert.Empty(t, h.ChannelNow("ch:alpha/ui").Admins)
	assert.Equal(t, http.StatusForbidden, rename(flowtest.ChatAnn, "z"), "having made it is nothing any more")
	code, _ = h.SetAdmin("", http.MethodPost, "ch:alpha/ui", "cat")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, http.StatusOK, rename(flowtest.ChatCat, "z"))

	// Taken out of a private channel, one is no admin of it either.
	h.Private(flowtest.ChatAnn, "plans")
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:plans", "bob"))
	code, _ = h.SetAdmin(flowtest.ChatAnn, http.MethodPost, "ch:plans", "bob")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, http.StatusOK, h.Uninvite(flowtest.ChatBob, "ch:plans", "ann"))
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatBob, "ch:plans", "ann"))
	assert.Equal(t, []string{bob}, h.ChannelNow("ch:alpha/plans").Admins)
	assert.Equal(t, http.StatusForbidden, h.Uninvite(flowtest.ChatAnn, "ch:plans", "bob"))
}

// Scenario: Ann invites Bob to a private channel. He sees its name and what it is for and no
// more until he joins; Cat declines, and what does not hold any more lets nobody in.
func TestChatInvitations(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "plans", "private": true, "description": "The next release"})
	require.Equal(t, http.StatusOK, rec.Code)
	h.MustPost(flowtest.ChatAnn, "ch:plans", "secret")
	reads := func(conv string) bool {
		code, _ := h.History(conv, "channel=ch:alpha/plans")
		return code == http.StatusOK
	}
	require.Equal(t, http.StatusOK, h.Ask(flowtest.ChatAnn, "ch:plans", "bob"))
	require.Equal(t, http.StatusOK, h.Ask(flowtest.ChatAnn, "ch:plans", "bob"), "again changes nothing")
	require.Len(t, flowtest.InboxOf(t, flowtest.ChatBob), 1)
	mail := flowtest.InboxOf(t, flowtest.ChatBob)[0]
	assert.Contains(t, mail.Body, "ann invites you to the private channel ch:alpha/plans.\nIt is for: The next release\n")
	assert.False(t, reads(flowtest.ChatBob))
	assert.Equal(t, []string{"bob"}, h.Pending("ch:alpha/plans"))
	seen := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/invitations", nil).Body.String()
	assert.Contains(t, seen, "The next release")
	assert.NotContains(t, seen, "secret")
	assert.Equal(t, http.StatusNotFound, h.Ask(flowtest.ChatBob, "ch:alpha/plans", "cat"), "who is only invited invites nobody")
	assert.Equal(t, http.StatusNotFound, h.Answer(flowtest.ChatCat, "ch:alpha/plans", true), "it is Bob's")
	require.Equal(t, http.StatusOK, h.Answer(flowtest.ChatBob, "ch:alpha/plans", true))
	assert.True(t, reads(flowtest.ChatBob))
	assert.Empty(t, h.Pending("ch:alpha/plans"))
	assert.Equal(t, http.StatusForbidden, h.Ask(flowtest.ChatBob, "ch:plans", "cat"), "a plain member invites nobody")

	require.Equal(t, http.StatusOK, h.Ask(flowtest.ChatAnn, "ch:plans", "cat"))
	declined := h.Call(flowtest.ChatCat, http.MethodPost, "/v1/chat/invitations/answer", map[string]any{"channel": "plans", "join": false})
	require.Equal(t, http.StatusOK, declined.Code)
	assert.NotContains(t, declined.Body.String(), "admins")
	assert.False(t, reads(flowtest.ChatCat))
	assert.Equal(t, http.StatusNotFound, h.Answer(flowtest.ChatCat, "plans", true))

	void := func(why string, change, back func()) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.Ask("", "ch:alpha/plans", "cat"))
		_, err := db.RemoveChatInvitation(h.ChannelNow("ch:alpha/plans").ID, flowtest.ChatAgentID(t, flowtest.ChatCat))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, h.Ask(flowtest.ChatAnn, "ch:plans", "cat"))
		change()
		assert.Equal(t, http.StatusConflict, h.Answer(flowtest.ChatCat, "plans", true), why)
		assert.NotContains(t, h.Call(flowtest.ChatCat, http.MethodGet, "/v1/chat/invitations", nil).Body.String(), "plans", why)
		back()
		assert.False(t, reads(flowtest.ChatCat), why)
	}
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	void("Ann is no admin any more", func() { h.SetAdmin(flowtest.ChatAnn, http.MethodDelete, "ch:plans", "me") },
		func() { h.SetAdmin("", http.MethodPost, "ch:alpha/plans", "ann") })
	void("Cat may not read it", func() {
		require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatCat, agentd.PermChatRead, db.PermEffectDeny, "test"))
	}, func() {
		require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatCat, agentd.PermChatRead, db.PermEffectGrant, "test"))
	})
	void("Cat left the group", func() { require.NoError(t, db.RemoveAgentGroupMember(g.ID, flowtest.ChatCat)) }, func() { h.F.HaveMember("alpha", flowtest.ChatCat) })
	void("the channel is archived", func() { h.Edit(flowtest.ChatAnn, "ch:plans", map[string]any{"archived": true}) },
		func() { h.Edit(flowtest.ChatAnn, "ch:plans", map[string]any{"archived": false}) })

	// Taken back.
	require.Equal(t, http.StatusOK, h.Ask(flowtest.ChatAnn, "ch:plans", "cat"))
	q := url.Values{"channel": {"ch:plans"}, "agent": {"cat"}}.Encode()
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/invitations?"+q, nil).Code)
	assert.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/invitations?"+q, nil).Code)
	assert.Equal(t, http.StatusNotFound, h.Answer(flowtest.ChatCat, "plans", true))

	// By an admin who may message her no longer.
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	require.Equal(t, http.StatusOK, h.Ask(flowtest.ChatAnn, "ch:plans", "eve"))
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermMessageDirect, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusConflict, h.Answer(flowtest.ChatEve, "plans", true))
	assert.Empty(t, h.Pending("ch:alpha/plans"))

	// From outside the group: Eve is a guest once she joins.
	assert.Equal(t, http.StatusForbidden, h.Ask(flowtest.ChatAnn, "ch:plans", "eve"), "Ann may not message Eve")
	require.Equal(t, http.StatusOK, h.Ask("", "ch:alpha/plans", "eve"))
	require.Equal(t, http.StatusOK, h.Answer(flowtest.ChatEve, "ch:alpha/plans", true))
	assert.True(t, reads(flowtest.ChatEve))
}

// Scenario: an agent may have made 5 active channels, in all groups together, or what a
// grant says, and archiving one makes room.
func TestChatOwnLimit(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.F.HaveMember("beta", flowtest.ChatAnn)
	make := func(conv, group, name string) (int, []string) {
		t.Helper()
		rec := h.Call(conv, http.MethodPost, "/v1/chat/channels", map[string]any{"group": group, "name": name})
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
		code, _ := make(flowtest.ChatAnn, []string{"alpha", "beta"}[i%2], fmt.Sprint("c", i))
		require.Equal(t, http.StatusOK, code)
	}
	code, made := make(flowtest.ChatAnn, "alpha", "more")
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, []string{"ch:alpha/c0", "ch:beta/c1", "ch:alpha/c2", "ch:beta/c3", "ch:alpha/c4"}, made)
	code, _ = make(flowtest.ChatBob, "alpha", "bobs")
	assert.Equal(t, http.StatusOK, code, "Bob has made none")

	c0 := h.ChannelNow("ch:alpha/c0").ID
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/c0", map[string]any{"archived": true}))
	code, _ = make(flowtest.ChatAnn, "alpha", "more")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, http.StatusConflict, h.Edit(flowtest.ChatAnn, c0, map[string]any{"archived": false}), "open again counts again")
	assert.Equal(t, http.StatusOK, h.Edit("", c0, map[string]any{"archived": false}), "the operator has no limit")

	grant := func(scope string) {
		t.Helper()
		require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatAnn, agentd.PermChatChannelsCreate, db.PermEffectGrant, scope, "test"))
	}
	grant(`{"max":["7"]}`)
	code, _ = make(flowtest.ChatAnn, "beta", "seventh")
	assert.Equal(t, http.StatusOK, code)
	code, _ = make(flowtest.ChatAnn, "beta", "eighth")
	assert.Equal(t, http.StatusConflict, code)
	grant(`{"group":["beta"],"max":["9"]}`)
	code, _ = make(flowtest.ChatAnn, "alpha", "eighth")
	assert.Equal(t, http.StatusConflict, code, "in alpha it is the 5 of a member")
	code, _ = make(flowtest.ChatAnn, "beta", "eighth")
	assert.Equal(t, http.StatusOK, code)
	grant("")
	code, _ = make(flowtest.ChatAnn, "alpha", "ninth")
	assert.Equal(t, http.StatusOK, code, "no number, no limit")

	// Another admin opens Ann's channel past her limit. She cannot, also when she has no
	// right to make channels any more.
	grant(`{"max":["1"]}`)
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/c0", map[string]any{"archived": true}))
	assert.Equal(t, http.StatusConflict, h.Edit(flowtest.ChatAnn, c0, map[string]any{"archived": false}))
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermChatChannelsCreate, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusConflict, h.Edit(flowtest.ChatAnn, c0, map[string]any{"archived": false}))
	admin, _ := h.SetAdmin("", http.MethodPost, c0, "bob")
	require.Equal(t, http.StatusConflict, admin, "not while it is archived")
	require.Equal(t, http.StatusOK, h.Edit("", c0, map[string]any{"archived": false}))
	admin, _ = h.SetAdmin("", http.MethodPost, c0, "bob")
	require.Equal(t, http.StatusOK, admin)
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatBob, c0, map[string]any{"archived": true}))
	assert.Equal(t, http.StatusOK, h.Edit(flowtest.ChatBob, c0, map[string]any{"archived": false}))
	grant("")

	// A lower number counts too, and 0 in the config leaves only who has a grant.
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatBob, agentd.PermChatChannelsCreate, db.PermEffectGrant, `{"max":["1"]}`, "test"))
	code, _ = make(flowtest.ChatBob, "alpha", "second")
	assert.Equal(t, http.StatusConflict, code)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}, Chat: &config.ChatConfig{MaxChannelsPerAgent: new(int)}}))
	code, _ = make(flowtest.ChatCat, "alpha", "cats")
	assert.Equal(t, http.StatusConflict, code)
	code, _ = make(flowtest.ChatAnn, "alpha", "tenth")
	assert.Equal(t, http.StatusOK, code)
}

// Scenario: an owner of the group whose own grant says 3 hands on 3 at most, there and to
// themselves, though ownership has no number.
func TestChatOwnLimit_IsNotHandedOnHigher(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, flowtest.ChatAnn, "test"))
	flowtest.GrantScoped(t, h.F, flowtest.ChatAnn, agentd.PermPermissionsGrant, nil)
	flowtest.GrantScoped(t, h.F, flowtest.ChatAnn, agentd.PermChatChannelsCreate, map[string]any{"group": []string{"alpha"}, "max": []string{"3"}})
	for scope, code := range map[string]int{`{"group":["alpha"],"max":["3"]}`: http.StatusOK, `{"group":["alpha"],"max":["4"]}`: http.StatusForbidden, `{"group":["alpha"]}`: http.StatusForbidden} {
		for _, who := range []string{flowtest.ChatBob, flowtest.ChatAnn} {
			rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/permissions/grant", map[string]any{"target": who, "slug": agentd.PermChatChannelsCreate, "scope": json.RawMessage(scope)})
			assert.Equal(t, code, rec.Code, scope+rec.Body.String())
		}
	}
}

// Scenario: an owner of two groups with a 3 for both cannot narrow their own grant to one,
// after which the 3 would hold no longer in the other.
func TestChatOwnLimit_IsNotShed(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	for _, group := range []string{"alpha", "beta"} {
		g, err := db.GetAgentGroupByName(group)
		require.NoError(t, err)
		require.NoError(t, db.AddAgentGroupOwner(g.ID, flowtest.ChatAnn, "test"))
	}
	flowtest.GrantScoped(t, h.F, flowtest.ChatAnn, agentd.PermPermissionsGrant, nil)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.ReplaceAgentGroupPermissionGrants(g.ID, []db.PermissionGrant{{Slug: agentd.PermChatChannelsCreate, Scope: `{"max":["3"]}`, ScopeSpecified: true}}, "test"))
	grant := func(who, scope string) int {
		return h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/permissions/grant", map[string]any{"target": who, "slug": agentd.PermChatChannelsCreate, "scope": json.RawMessage(scope)}).Code
	}
	assert.Equal(t, http.StatusForbidden, grant(flowtest.ChatAnn, `{"group":["beta"],"max":["3"]}`), "a 3 from the group's grant")
	flowtest.GrantScoped(t, h.F, flowtest.ChatAnn, agentd.PermChatChannelsCreate, map[string]any{"max": []string{"3"}})
	assert.Equal(t, http.StatusForbidden, grant(flowtest.ChatAnn, `{"group":["beta"],"max":["3"]}`), "a 3 of her own")
	assert.Equal(t, http.StatusOK, grant(flowtest.ChatBob, `{"group":["beta"],"max":["3"]}`), "to somebody else it is no more than they have")
	assert.Equal(t, http.StatusForbidden, grant(flowtest.ChatBob, `{"group":["alpha"],"max":["9"]}`))
	assert.Equal(t, http.StatusOK, grant(flowtest.ChatAnn, `{"max":["2"]}`), "a lower number everywhere")
}

// Scenario: the page reads who is in a channel again when members_version went up, and only
// then. None of it is new to read for anybody.
func TestChatMembersVersion(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.Private(flowtest.ChatAnn, "plans")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	last := h.ChannelNow("ch:alpha/plans")
	step := func(what string, rises bool, change func()) {
		t.Helper()
		change()
		now := h.ChannelNow("ch:alpha/plans")
		assert.Equal(t, rises, now.MembersVersion > last.MembersVersion, what)
		assert.Greater(t, now.Version, last.Version, what)
		last = now
	}
	ok := func(code int) { t.Helper(); require.Equal(t, http.StatusOK, code) }
	step("a post", false, func() { h.MustPost(flowtest.ChatAnn, "ch:plans", "hi") })
	step("invited", true, func() { ok(h.Ask(flowtest.ChatAnn, "ch:plans", "bob")) })
	step("joined", true, func() { ok(h.Answer(flowtest.ChatBob, "plans", true)) })
	step("an admin", true, func() { h.SetAdmin(flowtest.ChatAnn, http.MethodPost, "ch:plans", "bob") })
	step("no admin", true, func() { h.SetAdmin(flowtest.ChatAnn, http.MethodDelete, "ch:plans", "bob") })
	step("taken out", true, func() { ok(h.Uninvite(flowtest.ChatAnn, "ch:plans", "bob")) })
	step("the operator", true, func() { ok(h.Invite(flowtest.ChatAnn, "ch:plans", "operator")) })
	step("left the group", true, func() { require.NoError(t, db.RemoveAgentGroupMember(g.ID, flowtest.ChatCat)) })
	step("joined the group", true, func() { h.F.HaveMember("alpha", flowtest.ChatCat) })
	step("an owner", true, func() { require.NoError(t, db.AddAgentGroupOwner(g.ID, flowtest.ChatCat, "test")) })
}

// Scenario: an agent does all of it from the CLI.
func TestChatAdmins_CLI(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	run := func(conv string, args ...string) string {
		t.Helper()
		out, errs, rc := h.Cli(conv, append([]string{"channels"}, args...)...)
		require.Zero(t, rc, errs)
		return out
	}
	run(flowtest.ChatAnn, "create", "plans", "--private", "--description", "The next release")
	assert.Equal(t, "bob is invited to ch:alpha/plans.\n", run(flowtest.ChatAnn, "invite", "ch:plans", "bob"))
	assert.Contains(t, run(flowtest.ChatAnn, "members", "ch:plans"), "has not answered")
	assert.Contains(t, run(flowtest.ChatBob, "invitations"), "alpha/plans  by ann")
	assert.Contains(t, run(flowtest.ChatBob, "join", "ch:alpha/plans"), "You are in ch:alpha/plans now.")
	assert.Equal(t, "No invitations.\n", run(flowtest.ChatBob, "invitations"))
	assert.Equal(t, "bob is now an admin of ch:alpha/plans.\n", run(flowtest.ChatAnn, "admins", "add", "ch:plans", "bob"))
	run(flowtest.ChatBob, "invite", "ch:plans", "cat")
	assert.Equal(t, "cat is no longer invited to ch:alpha/plans.\n", run(flowtest.ChatBob, "invite", "ch:plans", "cat", "--cancel"))
	run(flowtest.ChatBob, "invite", "ch:plans", "cat")
	assert.Equal(t, "Declined the invitation to ch:alpha/plans.\n", run(flowtest.ChatCat, "decline", "ch:alpha/plans"))
	run(flowtest.ChatBob, "remove", "ch:plans", "ann")
	assert.Contains(t, run(flowtest.ChatBob, "admins", "remove", "ch:plans", "me"), "has no admins now")

	for i := range 4 {
		run(flowtest.ChatAnn, "create", fmt.Sprint("c", i))
	}
	_, errs, rc := h.Cli(flowtest.ChatAnn, "channels", "create", "more")
	assert.NotZero(t, rc)
	assert.True(t, strings.Contains(errs, "you may have made 5 active channels, and have 5: ch_") && strings.Contains(errs, "ch:alpha/c3"), errs)
}
