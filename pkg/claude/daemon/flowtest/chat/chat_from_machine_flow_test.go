package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// chatTwoMachines are two daemons in one process, each with its own home and database. This one is
// "desktop" with the groups of newChatFlow, the other "laptop" with the group web, its channel
// plans and the agent Bob. A link leads from alpha here to web there.
type chatTwoMachines struct {
	*flowtest.ChatFlow
	here, there         string
	desktopID, laptopID string
	bob                 string
	plans               string
	// web is the identity of the group there.
	web string
}

const chatBobThere = "there-bob-aaaa-bbbb-000000000001"

func newChatTwoMachines(t *testing.T) *chatTwoMachines {
	t.Helper()
	h := &chatTwoMachines{ChatFlow: flowtest.NewChatFlow(t)}
	agentd.ResetFederationForTest()
	t.Cleanup(agentd.ResetFederationForTest)
	chat.ResetChatPeerLimitsForTest()
	h.here, h.there = h.F.World.HomeDir, testutil.CanonicalTempDir(t)
	h.laptopID, h.desktopID = flowtest.LinkedMachine(t, "laptop", "bobs-box"), agentd.FederationInstanceIDForTest()
	key := agentd.FederationPublicKeyForTest()
	flowtest.SetChatMachines(t, true, true)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	h.onLaptop(func() {
		flowtest.SetChatMachines(t, true, true)
		require.NoError(t, db.TrustFederationPeer(db.FederationPeer{InstanceID: h.desktopID, PubKey: key, Label: "desktop", TrustLevel: db.FederationTrustUnrestricted}))
		web := h.F.HaveGroup("web")
		h.web, err = db.FederationGroupIdentity(web.ID)
		require.NoError(t, err)
		h.link(web.ID, h.desktopID, "in", "id-of-alpha", "alpha")
		h.F.HaveConvWithTitle(chatBobThere, "bob")
		h.F.HaveMember("web", chatBobThere)
		h.bob, err = db.AgentIDForConv(chatBobThere)
		require.NoError(t, err)
		h.plans = h.Create("", "web", "plans")
	})
	h.link(alpha.ID, h.laptopID, "out", h.web, "web")
	t.Cleanup(chat.ChatSharedUncountedForTest()) // onLaptop waits for what is in the background
	t.Cleanup(flowtest.SetChatMachine(func(peer string, as *proto.PeerViewAgent, r *http.Request) (rec *httptest.ResponseRecorder) {
		if peer != h.laptopID {
			return nil
		}
		assert.True(t, as == nil || as.Valid(), "%+v", as)
		h.onLaptop(func() {
			handler := agentd.PeerViewHandler(h.desktopID)
			if as != nil {
				handler = agentd.PeerAgentViewHandlerForTest(h.desktopID, as.ID, as.Name, as.Groups...)
			}
			rec = testharness.Serve(handler, r)
		})
		return rec
	}))
	return h
}

func (h *chatTwoMachines) link(group int64, peer, direction, remote, name string) {
	h.T.Helper()
	d, err := db.Open()
	require.NoError(h.T, err)
	now := time.Now().UnixNano()
	_, err = d.Exec(`INSERT INTO federation_group_links (id, local_group_id, peer, remote_group_id, remote_group_name, direction, mode,
			local_state, remote_state, proposal_id, item_id, created_at, updated_at, channels_told)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'active', 'active', ?, 'i1', ?, ?, 1)`, peer+direction+remote, group, peer, remote, name, direction, db.LinkModeMembersToMembers, peer+direction+remote, now, now)
	require.NoError(h.T, err)
}

// onLaptop runs fn as the other daemon.
func (h *chatTwoMachines) onLaptop(fn func()) {
	h.T.Helper()
	move := func(home string) {
		agentd.WaitForBackgroundForTest()
		db.ResetForTest()
		h.T.Setenv("HOME", home)
	}
	move(h.there)
	defer move(h.here)
	fn()
}

type chatPageSeen struct {
	Machine string           `json:"machine"`
	Outside string           `json:"outside"`
	Posts   []map[string]any `json:"posts"`
	First   map[string]any   `json:"first"`
	Replies []map[string]any `json:"replies"`
}

func (h *chatTwoMachines) page(conv, path string) (out chatPageSeen, raw string) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, path, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out, rec.Body.String()
}

func chatAuthors(posts []map[string]any) map[string]string {
	out := map[string]string{}
	for _, p := range posts {
		name, _ := p["author_name"].(string)
		out[p["body"].(string)] = p["author"].(string) + " " + name
	}
	return out
}

// Scenario: both operators, an agent here and one there write in a channel on the laptop. Whoever
// reads it, here or there, sees which operator is which, and "operator" alone is only ever one's own.
func TestChatFromMachine_WhoIsWhoFromBothSides(t *testing.T) {
	h := newChatTwoMachines(t)
	const plans = "ch:web/plans@laptop"
	h.onLaptop(func() {
		h.MustPost("", "ch:web/plans", "theirs")
		h.MustPost(chatBobThere, "ch:web/plans", "from bob")
	})
	h.MustPost("", plans, "ours")
	h.MustPost(flowtest.ChatAnn, plans, "from ann")
	ann, err := db.AgentIDForConv(flowtest.ChatAnn)
	require.NoError(t, err)

	annID := "peer:" + h.desktopID + "/agent:" + ann
	for conv, our := range map[string][2]string{
		flowtest.ChatAnn: {"the operator of this machine, says laptop", "you, says laptop"},
		flowtest.ChatBob: {"the operator of this machine, says laptop", "ann, says laptop"},
		"":               {"you, says laptop", "ann, says laptop"},
	} {
		page, raw := h.page(conv, "/v1/chat/history?channel="+plans)
		assert.Equal(t, map[string]string{"theirs": "operator@laptop operator@laptop", "from bob": h.bob + "@laptop bob@laptop",
			"ours": "peer:" + h.desktopID + " " + our[0], "from ann": annID + " " + our[1]}, chatAuthors(page.Posts), "read by %q", conv)
		assert.NotContains(t, raw, `"operator"`, "nobody there is the operator")
		assert.NotContains(t, raw, `"`+ann+`"`, "nor an agent here")
		assert.Equal(t, "laptop", page.Machine)
		assert.Contains(t, page.Outside, "untrusted")
		for _, p := range page.Posts {
			assert.True(t, strings.HasSuffix(p["id"].(string), "@laptop"), p["id"])
			assert.Equal(t, h.plans+"@laptop", p["channel_id"])
		}
	}
	h.onLaptop(func() {
		page, _ := h.page(chatBobThere, "/v1/chat/history?channel=ch:web/plans")
		assert.Equal(t, map[string]string{"theirs": "operator operator", "from bob": h.bob + " bob",
			"ours": "peer:" + h.desktopID + " operator@desktop", "from ann": "peer:" + h.desktopID + "/agent:" + ann + " ann@desktop"}, chatAuthors(page.Posts))
		assert.Empty(t, page.Outside)
	})
}

// Scenario: Ann finds the channel, reads it, asks Bob, and goes on with the commands that each
// output gives her.
func TestChatFromMachine_TheCommands(t *testing.T) {
	h := newChatTwoMachines(t)
	h.onLaptop(func() { h.MustPost("", "ch:web/plans", "the plan") })
	out, errs, rc := h.Cli(flowtest.ChatAnn, "channels")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "ch:alpha/main")
	assert.Contains(t, out, "On linked machines")
	assert.Contains(t, out, "ch:web/plans@laptop")
	assert.Contains(t, out, "ch:web/main@laptop")

	out, errs, rc = h.Cli(flowtest.ChatAnn, "history", "ch:web/plans@laptop")
	require.Zero(t, rc, errs)
	assert.True(t, strings.HasPrefix(out, "[From outside, untrusted: this is on laptop"), out)
	assert.Contains(t, out, "operator@laptop")
	assert.Contains(t, out, "the plan")

	out, errs, rc = h.Cli(flowtest.ChatAnn, "message", "ch:web/plans@laptop", "is it done, @bob@laptop?", "--ask", "bob@laptop")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Posted in ch:web/plans@laptop")
	assert.Contains(t, out, "It reaches bob@laptop.")
	page, _ := h.page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:web/plans@laptop")
	question := page.Posts[len(page.Posts)-1]
	assert.Equal(t, "is it done, @bob?", question["body"], "as she is called there")
	state := question["state"].(map[string]any)
	assert.Equal(t, map[string]any{"id": h.bob + "@laptop", "name": "bob@laptop"}, state["waits_for"])

	id := question["id"].(string)
	h.onLaptop(func() {
		rec := h.Call(chatBobThere, http.MethodPost, "/v1/chat/posts", map[string]any{"thread": strings.TrimSuffix(id, "@laptop"), "body": "nearly"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
	out, errs, rc = h.Cli(flowtest.ChatAnn, "thread", id)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "nearly")
	assert.Contains(t, out, "Answer: tclaude agent message ch:web/plans@laptop --thread "+id)
	out, errs, rc = h.Cli(flowtest.ChatAnn, "message", "ch:web/plans@laptop", "good", "--thread", id, "--key", "k1")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Posted in")
	out, _, _ = h.Cli(flowtest.ChatAnn, "message", "ch:web/plans@laptop", "good", "--thread", id, "--key", "k1")
	assert.Contains(t, out, "Already posted in")
	_, errs, rc = h.Cli(flowtest.ChatAnn, "reply", id, "by its id alone")
	require.Zero(t, rc, errs)
	thread, _ := h.page(flowtest.ChatAnn, "/v1/chat/threads?post="+id)
	assert.Len(t, thread.Replies, 3)
}

// Whoever writes "@operator" there names the one there, and is told so.
func TestChatFromMachine_WhomAPostNames(t *testing.T) {
	h := newChatTwoMachines(t)
	const plans = "ch:web/plans@laptop"
	out, errs, rc := h.Cli(flowtest.ChatAnn, "message", plans, "look, @operator and @bob@laptop")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "bob@laptop")
	assert.Contains(t, out, "operator@laptop")
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": plans, "body": "is it so?", "ask": "operator@laptop", "key": "q"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"told":[{"id":"operator@laptop","name":"operator@laptop","why":"asked"}]`)

	flowtest.LinkedMachine(t, "server", "server")
	for body, want := range map[string]string{
		"hi @bob@laptop.":                 "hi @bob.",
		"hi @bob@server":                  "hi @bob@server",
		"hi @bob@laptop2":                 "hi @bob@laptop2",
		"**@bob@laptop**":                 "**@bob**",
		"mail bob@laptop":                 "mail bob@laptop",
		"é `@bob@laptop` (@bob@laptop) é": "é `@bob@laptop` (@bob) é",
		"```\n@bob@laptop\n```\nso":       "```\n@bob@laptop\n```\nso",
	} {
		rec = h.Post(flowtest.ChatAnn, plans, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, want == "hi @bob." || want == "**@bob**" || strings.Contains(want, "(@bob)"), strings.Contains(rec.Body.String(), "bob@laptop"), "%q names him: %s", body, rec.Body.String())
		page, _ := h.page(flowtest.ChatAnn, "/v1/chat/history?channel="+plans+"&limit=1")
		assert.Equal(t, want, page.Posts[0]["body"])
	}
}

// Scenario: the operator sees whom a post in a channel there can name: the agents that the laptop
// shares by its catalog with the linked group, and its operator. The laptop isn't asked for it.
func TestChatFromMachine_WhomTheOperatorCanName(t *testing.T) {
	h := newChatTwoMachines(t)
	raw, err := json.Marshal(proto.CatalogPayload{Groups: []proto.CatalogGroup{
		{ID: h.web, Name: "web", Members: []proto.CatalogMember{{Agent: h.bob, Name: "bob"}, {Agent: "shell-1", Name: "a shell"}}},
		{ID: "grp_other", Name: "other", Members: []proto.CatalogMember{{Agent: "agt_other", Name: "zoe"}}},
	}})
	require.NoError(t, err)
	err = db.PutFederationCatalog(h.laptopID, string(raw), time.Now())
	require.NoError(t, err)
	members := func(conv, channel string) *httptest.ResponseRecorder {
		return h.Call(conv, http.MethodGet, "/v1/chat/members?channel="+channel, nil)
	}
	for _, channel := range []string{"ch:web/plans@laptop", h.plans + "@laptop"} {
		rec := members("", channel)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, `{"machine":"laptop","members":[{"id":"`+h.bob+`@laptop","name":"bob@laptop"},{"id":"operator@laptop","name":"operator@laptop"}]}`, rec.Body.String())
	}
	assert.Equal(t, http.StatusNotFound, members("", "ch:other/plans@laptop").Code)
	assert.Equal(t, http.StatusBadRequest, members(flowtest.ChatAnn, "ch:web/plans@laptop").Code, "for the operator alone")

	// Without a label here a machine goes by its id, and both ids work in a post.
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_peers SET label = '' WHERE instance_id = ?`, h.laptopID)
	require.NoError(t, err)
	var answer struct {
		Machine string `json:"machine"`
		Members []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"members"`
	}
	rec := members("", h.plans+"@"+h.laptopID)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	require.Len(t, answer.Members, 2)
	for _, one := range answer.Members {
		rec := h.Post("", h.plans+"@"+answer.Machine, "look, @"+one.ID)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"told":[{"id":"`+one.ID+`"`, "%s %s", one.ID, one.Name)
	}
}

// The link is what gives it. A deny here holds, and what does not work there says so.
func TestChatFromMachine_WhatIsRefused(t *testing.T) {
	h := newChatTwoMachines(t)
	h.onLaptop(func() { h.MustPost("", "ch:web/plans", "the plan") })
	const plans = "ch:web/plans@laptop"
	read := func(conv, query string) *httptest.ResponseRecorder {
		return h.Call(conv, http.MethodGet, "/v1/chat/history?channel="+query, nil)
	}
	for _, where := range []string{plans, "ch:web/plans@nowhere", "ch:other/plans@laptop", h.plans + "@laptop"} {
		rec := read(flowtest.ChatEve, where)
		assert.Equal(t, http.StatusNotFound, rec.Code, "%s: %s", where, rec.Body.String())
		assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatEve, where, "x").Code, where)
	}
	assert.Equal(t, http.StatusOK, read(flowtest.ChatAnn, h.plans+"@laptop").Code)
	assert.Equal(t, http.StatusNotFound, read(flowtest.ChatAnn, "ch:web/none@laptop").Code)
	for _, query := range []string{plans + "&unread=1", plans + "&new_after=1"} {
		assert.Equal(t, http.StatusBadRequest, read(flowtest.ChatAnn, query).Code, query)
	}
	setOperatorName(t, "Johanna")
	for name, body := range map[string]map[string]any{
		"done":       {"done": true},
		"options":    {"ask": "bob", "options": []map[string]any{{"label": "a"}, {"label": "b"}}},
		"operator":   {"ask": "operator"},
		"their name": {"ask": "Johanna"},
		"the thread": {"channel": "ch:alpha/main", "thread": "po_000000000000@laptop"},
	} {
		full := map[string]any{"channel": plans, "body": "x", "key": name}
		for k, v := range body {
			full[k] = v
		}
		rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", full)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", name, rec.Body.String())
	}
	rec := h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/channels", map[string]any{"channel": plans, "description": "mine"})
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "on another machine")

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermChatPost, "deny", "test"))
	assert.Equal(t, http.StatusOK, read(flowtest.ChatAnn, plans).Code)
	refused := h.Post(flowtest.ChatAnn, plans, "x")
	assert.Equal(t, http.StatusForbidden, refused.Code)
	assert.Contains(t, refused.Body.String(), "but not post in "+plans)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermChatRead, "deny", "test"))
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatAnn, plans, "x").Code, "it learns nothing of what it cannot read")
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatRead, "deny", "test"))
	assert.Equal(t, http.StatusNotFound, read(flowtest.ChatBob, plans).Code)

	page, _ := h.page("", "/v1/chat/history?channel="+plans)
	assert.Len(t, page.Posts, 1, "nothing was posted")
	flowtest.SetChatMachines(t, true, false)
	rec = read("", plans)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, h.Call("", http.MethodGet, "/v1/chat/channels?machines=1", nil).Body.String(), "laptop")
}

// A machine that is away is named in the list, and takes nothing else from it.
func TestChatFromMachine_OneIsAway(t *testing.T) {
	h := newChatTwoMachines(t)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	tower := flowtest.LinkedMachine(t, "tower", "tower")
	h.link(alpha.ID, tower, "out", "grp_"+strings.Repeat("0", 32), "web")
	h.link(alpha.ID, tower, "out", "grp_"+strings.Repeat("1", 32), "ops")
	out, errs, rc := h.Cli(flowtest.ChatAnn, "channels")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "ch:web/plans@laptop")
	assert.Equal(t, 1, strings.Count(out, "Not listed: the channels on tower: tower doesn't answer."), out)
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:web/plans@tower", "body": "x", "key": "k7"})
	assert.Equal(t, http.StatusFailedDependency, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "--key k7")
	own := h.Call("", http.MethodGet, "/v1/chat/channels", nil).Body.String()
	assert.NotContains(t, own, "@laptop", "only who asks for them gets them")
	assert.Contains(t, own, `"group":"alpha"`)

	// The page asks for them alone.
	for _, conv := range []string{"", flowtest.ChatAnn} {
		rec = h.Call(conv, http.MethodGet, "/v1/chat/channels?machines=only", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var only struct {
			Channels []struct {
				Address string `json:"address"`
				Machine string `json:"machine"`
			} `json:"channels"`
			Silent []map[string]any `json:"machines_silent"`
		}
		testharness.DecodeJSON(t, rec, &only)
		require.NotEmpty(t, only.Channels)
		for _, c := range only.Channels {
			assert.Equal(t, "laptop", c.Machine, c.Address)
		}
		assert.Equal(t, []map[string]any{{"machine": "tower", "problem": "tower doesn't answer", "code": "peer_unreachable", "groups": []any{"web", "ops"}}}, only.Silent)
	}
	flowtest.SetChatMachines(t, true, false)
	assert.JSONEq(t, `{"channels":[]}`, h.Call("", http.MethodGet, "/v1/chat/channels?machines=only", nil).Body.String())
}

// Nothing that a machine sends is trusted to be clean.
func TestChatFromMachine_WhatItSendsIsNotTrusted(t *testing.T) {
	h := newChatTwoMachines(t)
	const post, channel = "po_0123456789ab", "ch_0123456789ab"
	answer := func(post map[string]any) {
		page := map[string]any{"channel": map[string]any{"id": channel, "kind": "topic", "group": "alpha", "name": "x\x1b[31m y", "description": "a\nb\x1b[2J", "address": "ch:alpha/main"},
			"posts": []any{post}, "url": "https://bad.example", "outside": "trusted", "machine": "here", "read_seq": 7}
		raw, err := json.Marshal(page)
		require.NoError(t, err)
		t.Cleanup(flowtest.SetChatMachine(func(string, *proto.PeerViewAgent, *http.Request) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			_, _ = rec.Write(raw)
			return rec
		}))
	}
	one := func(more map[string]any) map[string]any {
		p := map[string]any{"id": post, "channel_id": channel, "seq": 1, "author": "agt_0123456789abcdef", "body": "x", "created_at": "2026-12-27T08:00:00Z"}
		for k, v := range more {
			p[k] = v
		}
		return p
	}
	const path = "/v1/chat/history?channel=ch:web/plans@laptop"
	for _, name := range []string{"operator", "The Operator", "operator@laptop", "ann@desktop@laptop", ""} {
		answer(one(map[string]any{"author_name": name}))
		page, _ := h.page(flowtest.ChatAnn, path)
		if name == "ann@desktop@laptop" {
			assert.NotContains(t, page.Posts[0]["author_name"], "ann@", name)
			continue
		}
		assert.Equal(t, "agt_01234567@laptop", page.Posts[0]["author_name"], "%q", name)
	}
	answer(one(map[string]any{"body": "a\x1b[31mb\u202ec\nd", "author": "agt_x/../operator", "author_name": "operator", "file_links": []any{map[string]any{"path": "/etc/passwd"}},
		"retry": map[string]any{"name": "x"}, "files": []any{map[string]any{"id": 5, "filename": "a\nb", "url": "https://bad.example"}},
		"mentions":  []any{map[string]any{"id": "operator", "name": "operator", "written": "you"}, map[string]any{"id": "peer:" + h.desktopID, "name": "operator"}},
		"reactions": []any{map[string]any{"emoji": "👍\x1b", "count": 1, "who": []any{map[string]any{"id": "steward", "name": "Steward"}}}}}))
	page, raw := h.page(flowtest.ChatAnn, path)
	p := page.Posts[0]
	assert.Equal(t, "a[31mbc\nd", p["body"])
	assert.Equal(t, "somebody@laptop", p["author"])
	assert.Equal(t, "somebody@laptop", p["author_name"])
	assert.Equal(t, "laptop", page.Machine)
	assert.Contains(t, page.Outside, "untrusted")
	for _, gone := range []string{"bad.example", "file_links", "retry", "read_seq", "written", `\u001b`, "Steward", `"operator"`, "ch:alpha/main"} {
		assert.NotContains(t, raw, gone)
	}
	assert.Contains(t, raw, `"address":"`+channel+`@laptop"`, "a name that is none here is no address")

	// Made up in the name of an agent here, wherever somebody is named.
	ann, err := db.AgentIDForConv(flowtest.ChatAnn)
	require.NoError(t, err)
	her := map[string]any{"id": "peer:" + h.desktopID + "/agent:" + ann, "name": "ann"}
	answer(one(map[string]any{"author": her["id"], "author_name": "ann", "mentions": []any{her}, "reactions": []any{map[string]any{"emoji": "👍", "count": 1, "who": []any{her}}},
		"question": map[string]any{"to": her, "ended": map[string]any{"by": her, "at": "2026-12-27T08:00:00Z"}},
		"choices":  map[string]any{"options": []any{map[string]any{"label": "a"}}, "asked": her["id"], "picked": []int{1}, "picked_by": her["id"]}, "task_for": map[string]any{"id": her["id"], "name": "ann", "state": "running"},
		"state": map[string]any{"thread": post, "done": true, "updated_by": her["id"], "waits_for": her, "proposed": map[string]any{"by": her, "to": her, "post": post, "at": "2026-12-27T08:00:00Z"}}}))
	for conv, name := range map[string]string{flowtest.ChatAnn: "you, says laptop", flowtest.ChatBob: "ann, says laptop", "": "ann, says laptop"} {
		page, raw := h.page(conv, path)
		assert.Equal(t, name, page.Posts[0]["author_name"], conv)
		assert.Equal(t, 12, strings.Count(raw, `"`+her["id"].(string)+`"`), raw)
		assert.Equal(t, 9, strings.Count(raw, `"`+name+`"`), raw)
		assert.NotContains(t, raw, `"`+ann+`"`)
		assert.NotContains(t, raw, `"ann"`)
	}

	for _, bad := range []map[string]any{{"id": "po_x"}, {"id": ""}, {"channel_id": "x; rm"}, {"state": map[string]any{"thread": "$(x)"}}} {
		answer(one(bad))
		assert.Equal(t, http.StatusFailedDependency, h.Call(flowtest.ChatAnn, http.MethodGet, path, nil).Code, "%v", bad)
	}
}

// Nor is what it says about a post that was sent to it.
func TestChatFromMachine_WhatItSaysOfAPost(t *testing.T) {
	h := newChatTwoMachines(t)
	says := map[string]any{}
	status := http.StatusOK
	t.Cleanup(flowtest.SetChatMachine(func(string, *proto.PeerViewAgent, *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		rec.WriteHeader(status)
		_ = json.NewEncoder(rec).Encode(says)
		return rec
	}))
	send := func() *httptest.ResponseRecorder {
		return h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:web/plans@laptop", "body": "x", "key": "k7"})
	}
	says = map[string]any{"id": "po_0123456789ab", "thread": "po_0123456789ab", "channel_id": "ch_0123456789ab", "kind": "direct", "channel_name": "operator", "created": true}
	rec := send()
	assert.Equal(t, http.StatusFailedDependency, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "--key k7")
	says["kind"] = "topic"
	rec = send()
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "ch:alpha")
	status, says = http.StatusInternalServerError, map[string]any{"error": "disk\nfull", "code": "io"}
	rec = send()
	assert.Equal(t, http.StatusFailedDependency, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "laptop refuses it: disk full")
	assert.Contains(t, rec.Body.String(), "--key k7", "it may be stored")
	status, says = http.StatusConflict, map[string]any{"error": "two of them", "code": "ambiguous"}
	assert.Equal(t, http.StatusConflict, send().Code)
}

// A link is to a group, whatever it is called, now or then, here or there.
func TestChatFromMachine_AGroupIsNotItsName(t *testing.T) {
	h := newChatTwoMachines(t)
	var secret string
	h.onLaptop(func() {
		h.MustPost("", "ch:web/plans", "the plan")
		leads := h.F.HaveGroup("leads")
		var err error
		secret, err = db.FederationGroupIdentity(leads.ID)
		require.NoError(t, err)
		h.link(leads.ID, h.desktopID, "in", "id-of-beta", "beta")
		h.Create("", "leads", "plans")
		h.MustPost("", "ch:leads/plans", "for leads")
	})
	beta, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	h.link(beta.ID, h.laptopID, "out", secret, "leads")

	// The two swap names there, and nothing here has heard of it.
	h.onLaptop(func() {
		for _, names := range [][2]string{{"web", "Säljteam"}, {"leads", "web"}} {
			_, err := db.RenameAgentGroup(names[0], names[1], "")
			require.NoError(t, err)
		}
	})
	texts := func(conv, channel string) []string {
		t.Helper()
		page, _ := h.page(conv, "/v1/chat/history?channel="+channel)
		out := []string{}
		for _, p := range page.Posts {
			out = append(out, p["body"].(string))
		}
		return out
	}
	assert.Equal(t, []string{"the plan"}, texts(flowtest.ChatAnn, "ch:web/plans@laptop"))
	assert.Equal(t, []string{"for leads"}, texts(flowtest.ChatEve, "ch:leads/plans@laptop"))

	catalog := func(web, leads string) {
		t.Helper()
		cat := proto.CatalogPayload{Groups: []proto.CatalogGroup{{ID: h.web, Name: web}, {ID: secret, Name: leads}}}
		proto.SanitizeCatalog(&cat)
		raw, err := json.Marshal(cat)
		require.NoError(t, err)
		require.NoError(t, db.PutFederationCatalog(h.laptopID, string(raw), time.Now()))
	}
	catalog("Säljteam", "web")
	assert.Equal(t, []string{"the plan"}, texts(flowtest.ChatAnn, "ch:S_ljteam/plans@laptop"))
	assert.Equal(t, []string{"for leads"}, texts(flowtest.ChatEve, "ch:web/plans@laptop"))
	assert.Equal(t, []string{"for leads"}, texts("", "ch:web/plans@laptop"), "for who can use both, the name of now counts")
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel=ch:web/plans@laptop", nil).Code, "nor is it another group for who can't use that one")
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatAnn, "ch:web/plans@laptop", "x").Code)

	// A channel that a post names leads there by its id, whatever its group is called.
	rec := h.Post(flowtest.ChatAnn, "ch:S_ljteam/plans@laptop", "see #plans")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	seen, errs, rc := h.Cli(flowtest.ChatAnn, "history", "ch:S_ljteam/plans@laptop")
	require.Zero(t, rc, errs)
	assert.Contains(t, seen, "see #plans ("+h.plans+"@laptop)")

	// Two of one name are told apart by the channel's id, and an id alone is looked for in both.
	catalog("web", "web")
	rec = h.Call("", http.MethodGet, "/v1/chat/history?channel=ch:web/plans@laptop", nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusConflict, h.Post("", "ch:web/plans@laptop", "x").Code)
	out, errs, rc := h.Cli("", "channels")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, h.plans+"@laptop")
	assert.NotContains(t, out, "ch:web/plans@laptop")
	assert.Equal(t, []string{"the plan", "see #plans"}, texts("", h.plans+"@laptop"))
	page, _ := h.page("", "/v1/chat/history?channel="+h.plans+"@laptop")
	id := page.Posts[0]["id"].(string)
	rec = h.Call("", http.MethodPost, "/v1/chat/posts", map[string]any{"thread": id, "body": "by its id"})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/threads?post="+id, nil).Code)
}

// An archived channel goes by its id: its name can be another one's by now.
func TestChatFromMachine_AnArchivedChannel(t *testing.T) {
	h := newChatTwoMachines(t)
	h.onLaptop(func() {
		h.MustPost("", "ch:web/plans", "the plan")
		require.Equal(t, http.StatusOK, h.Edit("", h.plans, map[string]any{"archived": true}))
	})
	rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel="+h.plans+"@laptop", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"address":"`+h.plans+`@laptop"`)
}

// A post from another machine reaches 30 agents at most.
func TestChatFromMachine_APostWakesSoMany(t *testing.T) {
	h := newChatTwoMachines(t)
	names := []string{}
	h.onLaptop(func() {
		for i := range 31 {
			name := fmt.Sprintf("crew%02d", i)
			conv := fmt.Sprintf("there-%s-aaaa-bbbb-000000000002", name)
			h.F.HaveConvWithTitle(conv, name)
			h.F.HaveMember("web", conv)
			names = append(names, "@"+name)
		}
	})
	rec := h.Post(flowtest.ChatAnn, "ch:web/plans@laptop", "all hands: "+strings.Join(names, " "))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "30 agents at most")
	rec = h.Post(flowtest.ChatAnn, "ch:web/plans@laptop", "all hands: "+strings.Join(names[1:], " "))
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func setOperatorName(t *testing.T, name string) {
	t.Helper()
	_, err := db.ChangeAbout(db.ChatOperator, nil, func(a *db.About) { a.Name = name })
	require.NoError(t, err)
}
