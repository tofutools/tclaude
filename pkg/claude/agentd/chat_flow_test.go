package agentd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

const (
	chatAnn = "chat-ann-aaaa-bbbb-cccc-000000000001"
	chatBob = "chat-bob-aaaa-bbbb-cccc-000000000002"
	chatEve = "chat-eve-aaaa-bbbb-cccc-000000000003" // in the group beta only
)

type chatFlow struct {
	t *testing.T
	f *testharness.Flow
}

// newChatFlow has the group alpha with Ann and Bob, and beta with Eve.
func newChatFlow(t *testing.T) *chatFlow {
	f := newFlow(t)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}}))
	h := &chatFlow{t, f}
	f.HaveGroup("alpha")
	f.HaveGroup("beta")
	for conv, group := range map[string]string{chatAnn: "alpha", chatBob: "alpha", chatEve: "beta"} {
		f.HaveConvWithTitle(conv, strings.Split(conv, "-")[1])
		f.HaveMember(group, conv)
	}
	return h
}

// call sends a request as conv, "" for the operator.
func (h *chatFlow) call(conv, method, path string, body any) *httptest.ResponseRecorder {
	req := testharness.JSONRequest(h.t, method, path, body)
	if conv == "" {
		req = agentd.AsHumanPeer(req)
	} else {
		req = agentd.AsAgentPeer(req, conv)
	}
	return testharness.Serve(h.f.Mux, req)
}

func (h *chatFlow) post(conv, channel, text string) *httptest.ResponseRecorder {
	return h.call(conv, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": channel, "body": text})
}

func (h *chatFlow) mustPost(conv, channel, text string) {
	h.t.Helper()
	rec := h.post(conv, channel, text)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
}

// history returns the status and the texts of the newest page.
func (h *chatFlow) history(conv, query string) (int, []string) {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/history?"+query, nil)
	var out struct {
		Posts []struct {
			Body string `json:"body"`
		} `json:"posts"`
	}
	texts := []string{}
	if rec.Code == http.StatusOK {
		require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
		for _, p := range out.Posts {
			texts = append(texts, p.Body)
		}
	}
	return rec.Code, texts
}

func (h *chatFlow) channels(conv, query string) []string {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/channels"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Channels []struct {
			Address string `json:"address"`
		} `json:"channels"`
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	addresses := []string{}
	for _, c := range out.Channels {
		addresses = append(addresses, c.Address)
	}
	return addresses
}

// create makes a channel and returns its id.
func (h *chatFlow) create(conv, group, name string) string {
	h.t.Helper()
	rec := h.call(conv, http.MethodPost, "/v1/chat/channels", map[string]any{"group": group, "name": name})
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		ID string `json:"id"`
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.ID
}

// cli runs a chat command as conv, "" for the operator.
func (h *chatFlow) cli(conv string, args ...string) (stdout, stderr string, rc int) {
	h.t.Helper()
	if conv == "" {
		bridgeAgentClientToMux(h.t, h.f.Mux)
		bridgeRawPostToMux(h.t, h.f.Mux)
	} else {
		bridgeAgentClientToMuxAsAgent(h.t, h.f.Mux, conv)
		bridgeRawPostToMuxWithPeer(h.t, h.f.Mux, func(r *http.Request) *http.Request { return agentd.AsAgentPeer(r, conv) })
	}
	var out, errs bytes.Buffer
	rc = agent.RunChatCLI(args, &out, &errs)
	return out.String(), errs.String(), rc
}

func (h *chatFlow) edit(conv, channel string, change map[string]any) int {
	change["channel"] = channel
	return h.call(conv, http.MethodPatch, "/v1/chat/channels", change).Code
}

// Scenario: a group's members and the operator talk in its main channel, and
// everybody reads the same posts. Nobody in another group sees any of it.
func TestChat_MembersAndTheOperatorShareAChannel(t *testing.T) {
	h := newChatFlow(t)
	assert.Equal(t, []string{"ch:alpha/main"}, h.channels(chatAnn, ""))
	h.mustPost(chatAnn, "ch:alpha", "from Ann")
	h.mustPost(chatBob, "#alpha/main", "from Bob")
	h.mustPost("", "ch:alpha/main", "from the operator")
	for _, who := range []string{chatAnn, chatBob, ""} {
		code, texts := h.history(who, "channel=ch:alpha/main")
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, []string{"from Ann", "from Bob", "from the operator"}, texts)
	}
	rec := h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha", nil)
	annID, err := db.AgentIDForConv(chatAnn)
	require.NoError(t, err)
	assert.Contains(t, rec.Body.String(), `"author":"`+annID+`","author_name":"ann"`)
	assert.Contains(t, rec.Body.String(), `"author":"operator"`)

	code, _ := h.history(chatEve, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusNotFound, code)
	hidden, missing := h.post(chatEve, "ch:alpha/main", "x"), h.post(chatEve, "ch:nowhere/main", "x")
	assert.Equal(t, http.StatusNotFound, hidden.Code)
	assert.Equal(t, missing.Body.String(), strings.ReplaceAll(hidden.Body.String(), "alpha", "nowhere"), "no hint that it exists")
	assert.Equal(t, http.StatusNotFound, h.call(chatEve, http.MethodGet, "/v1/chat/channels?group=alpha", nil).Code)
	assert.Equal(t, []string{"ch:alpha/main", "ch:beta/main"}, h.channels("", ""), "the operator sees every group")

	// Leaving the group ends the access at once.
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, chatBob))
	code, _ = h.history(chatBob, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusNotFound, code)
}

// Scenario: the chat is off, as it is unless the operator asks for it.
func TestChat_OffIsNoChat(t *testing.T) {
	h := newChatFlow(t)
	h.mustPost(chatAnn, "ch:alpha", "kept")
	require.NoError(t, config.Save(&config.Config{}))
	for _, who := range []string{"", chatAnn} {
		for _, r := range [][2]string{{http.MethodGet, "/v1/chat/channels"}, {http.MethodPost, "/v1/chat/channels"},
			{http.MethodPatch, "/v1/chat/channels"}, {http.MethodGet, "/v1/chat/history"}, {http.MethodPost, "/v1/chat/posts"}, {http.MethodPost, "/v1/chat/read"}, {http.MethodGet, "/v1/chat/unread"}, {http.MethodGet, "/v1/chat/mutes"}, {http.MethodPost, "/v1/chat/mutes"}, {http.MethodDelete, "/v1/chat/mutes"}, {http.MethodPost, "/v1/chat/direct"}, {http.MethodPost, "/v1/chat/wakes"}, {http.MethodGet, "/v1/chat/mailboxes"}, {http.MethodGet, "/v1/chat/search"},
			{http.MethodPatch, "/v1/chat/posts"}, {http.MethodDelete, "/v1/chat/posts"}, {http.MethodGet, "/v1/chat/threads"},
			{http.MethodPatch, "/v1/chat/threads"}, {http.MethodGet, "/v1/chat/waiting"}, {http.MethodPost, "/v1/chat/waiting/drop"},
			{http.MethodPost, "/v1/chat/reactions"}, {http.MethodDelete, "/v1/chat/reactions"}, {http.MethodGet, "/v1/chat/emojis"},
			{http.MethodGet, "/v1/chat/members"}, {http.MethodPost, "/v1/chat/members"}, {http.MethodDelete, "/v1/chat/members"}} {
			rec := h.call(who, r[0], r[1], nil)
			assert.Equal(t, http.StatusNotFound, rec.Code, r)
			assert.Contains(t, rec.Body.String(), "feature_disabled")
		}
	}
	// A message to such a name is a message to an unknown agent, as before.
	_, chat, rc := h.cli(chatAnn, "message", "ch:alpha", "hi")
	_, other, otherRC := h.cli(chatAnn, "message", "xx:alpha", "hi")
	assert.NotZero(t, rc)
	assert.Equal(t, otherRC, rc)
	assert.Equal(t, strings.ReplaceAll(other, "xx:", "ch:"), chat)

	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}}))
	_, texts := h.history(chatAnn, "channel=ch:alpha")
	assert.Equal(t, []string{"kept"}, texts)
}

func TestChat_AddressesAreNeverGuessed(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveMember("beta", chatAnn)
	h.create(chatAnn, "alpha", "ui")
	h.create(chatAnn, "beta", "ui")
	rec := h.post(chatAnn, "ch:ui", "x")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "ch:alpha/ui, ch:beta/ui")
	h.mustPost(chatBob, "ch:UI", "Bob is only in alpha")
	assert.Equal(t, http.StatusConflict, h.post(chatAnn, "ch:main", "x").Code)
	h.mustPost(chatBob, "ch:main", "his only group's")

	// A group renamed to its channel's name: both fit, and both can be named.
	_, err := db.RenameAgentGroup("beta", "ui", "")
	require.NoError(t, err)
	rec = h.post(chatEve, "ch:ui", "x")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "ch:ui/main, ch:ui/ui")
	h.mustPost(chatEve, "ch:ui/main", "main")
	h.mustPost(chatEve, "ch:ui/ui", "topic")

	for _, bad := range []string{"", "ch:", "dm:"} {
		assert.Equal(t, http.StatusBadRequest, h.post(chatAnn, bad, "x").Code, "%q", bad)
	}
	assert.Equal(t, http.StatusNotFound, h.post(chatAnn, "ch_0123456789ab", "x").Code)
}

// Scenario: a channel is renamed, and then archived, while an agent is about to write
// in it. A post by the old name, or to what is archived, is refused and says why; one by
// the channel's id arrives after a rename. No refused post is stored.
func TestChat_PostsWhileAChannelIsRenamedOrArchived(t *testing.T) {
	h := newChatFlow(t)
	id := h.create(chatAnn, "", "design")
	require.Equal(t, http.StatusOK, h.edit("", id, map[string]any{"name": "ux"}))
	rec := h.post(chatBob, "ch:design", "by the old name")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "ch:design", "it says which channel is not there")
	h.mustPost(chatBob, id, "by its id")

	require.Equal(t, http.StatusOK, h.edit("", id, map[string]any{"archived": true}))
	for _, ref := range []string{"ch:ux", id} {
		rec = h.post(chatBob, ref, "too late")
		assert.Equal(t, http.StatusConflict, rec.Code, ref)
		assert.Contains(t, rec.Body.String(), "archived", ref)
	}
	require.Equal(t, http.StatusOK, h.edit("", id, map[string]any{"archived": false}))
	h.mustPost(chatBob, "ch:ux", "open again")
	_, texts := h.history(chatAnn, "channel="+id)
	assert.Equal(t, []string{"by its id", "open again"}, texts)
}

func TestChat_MakingAndArchivingChannels(t *testing.T) {
	h := newChatFlow(t)
	id := h.create(chatAnn, "", "design")
	h.mustPost(chatBob, id, "by its id")
	assert.Equal(t, http.StatusForbidden, h.edit(chatBob, "ch:design", map[string]any{"archived": true}), "a member who did not make it")
	assert.Equal(t, http.StatusNotFound, h.edit(chatEve, "ch:alpha/design", map[string]any{"archived": true}))
	assert.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:design", map[string]any{"name": "ux", "description": "how it looks"}))
	h.mustPost(chatBob, id, "after the rename")

	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, chatBob, "test"))
	assert.Equal(t, http.StatusOK, h.edit(chatBob, "ch:ux", map[string]any{"archived": true}), "an owner may")
	assert.Equal(t, http.StatusConflict, h.post(chatAnn, "ch:ux", "late").Code)
	_, texts := h.history(chatAnn, "channel=ch:ux")
	assert.Equal(t, []string{"by its id", "after the rename"}, texts, "and it can still be read")
	assert.Equal(t, []string{"ch:alpha/main"}, h.channels(chatAnn, ""))
	assert.Equal(t, []string{"ch:alpha/main", id}, h.channels(chatAnn, "?archived=1"), "an archived one goes by its id")
	// The name is free for a new channel, and never opens the wrong one.
	id2 := h.create(chatAnn, "alpha", "ux")
	assert.Equal(t, http.StatusConflict, h.edit("", "ch:alpha/ux", map[string]any{"archived": false}), "the name is in use")
	assert.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:ux", map[string]any{"name": "ux2"}))
	h.mustPost(chatAnn, id2, "in the new one")
	assert.Equal(t, http.StatusOK, h.edit("", "ch:alpha/ux", map[string]any{"archived": false}))

	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}, Chat: &config.ChatConfig{MaxChannels: 1}}))
	rec := h.call(chatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"name": "second"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "channel_limit")
	assert.Equal(t, http.StatusForbidden,
		h.call(chatEve, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "x"}).Code)
}

// Scenario: an archived group's members can look back, and nobody writes.
func TestChat_ArchivedGroupIsReadOnly(t *testing.T) {
	h := newChatFlow(t)
	send := map[string]any{"channel": "ch:alpha/main", "body": "before", "key": "k1"}
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPost, "/v1/chat/posts", send).Code)
	require.NoError(t, db.ArchiveAgentGroup("alpha"))
	code, texts := h.history(chatBob, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"before"}, texts)
	code, _ = h.history(chatEve, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusNotFound, code)
	for _, who := range []string{chatAnn, ""} {
		assert.Equal(t, http.StatusConflict, h.post(who, "ch:alpha/main", "after").Code)
	}
	rec := h.call(chatAnn, http.MethodPost, "/v1/chat/posts", send)
	assert.Equal(t, http.StatusOK, rec.Code, "a retry is still answered")
	assert.Contains(t, rec.Body.String(), `"created":false`)

	require.NoError(t, db.DeleteAgentGroup("alpha"))
	assert.Empty(t, h.channels(chatAnn, "?archived=1"))
	kept := h.channels("", "?archived=1")
	require.Len(t, kept, 2)
	_, texts = h.history("", "channel="+kept[1])
	assert.Equal(t, []string{"before"}, texts, "the operator still reads a deleted group's")
	code, _ = h.history(chatAnn, "channel="+kept[1])
	assert.Equal(t, http.StatusNotFound, code)
}

func TestChat_GrantsAndDenies(t *testing.T) {
	h := newChatFlow(t)
	ui := h.create(chatAnn, "alpha", "ui")
	h.mustPost(chatAnn, "ch:ui", "hello")
	reads := func(conv, channel string) bool {
		code, _ := h.history(conv, "channel="+channel)
		return code == http.StatusOK
	}
	allow := func(slug string, scope map[string]any) { grantScoped(t, h.f, chatEve, slug, scope) }

	allow(agentd.PermChatRead, map[string]any{"channel": []string{ui}})
	assert.True(t, reads(chatEve, "ch:alpha/ui"))
	assert.False(t, reads(chatEve, "ch:alpha/main"), "the scope names one channel")
	assert.True(t, reads(chatEve, "ch:beta/main"), "her own group is not lost to the scoped grant")
	assert.Equal(t, []string{"ch:alpha/ui", "ch:beta/main"}, h.channels(chatEve, ""), "a channel she was granted is listed")
	assert.Equal(t, http.StatusForbidden, h.post(chatEve, ui, "x").Code, "reading is not posting")
	assert.Equal(t, http.StatusOK, h.edit(chatAnn, ui, map[string]any{"name": "ux"}))
	assert.True(t, reads(chatEve, "ch:alpha/ux"), "a rename keeps the grant")
	res := postPermissionScope(t, h.f, "grant", map[string]any{"target": chatEve, "slug": agentd.PermChatRead,
		"scope": map[string]any{"channel": []string{"ux"}}})
	assert.Equal(t, http.StatusBadRequest, res.Code, "a scope takes the id, which no other channel gets")

	allow(agentd.PermChatPost, map[string]any{"group": []string{"alpha"}})
	h.mustPost(chatEve, "ch:alpha/main", "posting implies reading")
	assert.True(t, reads(chatEve, "ch:alpha/main"))

	// A private channel: neither the group nor a grant on it is enough.
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE chat_channels SET private = 1 WHERE id = ?`, ui)
	require.NoError(t, err)
	assert.False(t, reads(chatBob, ui))
	assert.NotContains(t, h.channels(chatBob, ""), "ch:alpha/ux")
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatRead, db.PermEffectGrant, "test"))
	assert.False(t, reads(chatBob, ui), "nor an unscoped one")
	assert.True(t, reads(chatEve, ui), "a grant that names it is")
	assert.Equal(t, http.StatusForbidden, h.post(chatEve, ui, "x").Code)
	assert.True(t, reads("", ui), "the operator reads every channel")

	// A deny wins over membership, and a deny of read over a right to post.
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.True(t, reads(chatBob, "ch:alpha/main"))
	assert.Equal(t, http.StatusForbidden, h.post(chatBob, "ch:alpha/main", "x").Code)
	require.NoError(t, db.SetAgentPermissionOverride(chatEve, agentd.PermChatRead, db.PermEffectDeny, "test"))
	assert.False(t, reads(chatEve, "ch:beta/main"))
	assert.Equal(t, http.StatusNotFound, h.post(chatEve, "ch:beta/main", "x").Code)
	require.NoError(t, db.ArchiveAgentGroup("beta"))
	assert.False(t, reads(chatEve, "ch:beta/main"), "in an archived group too")

	// A scoped sudo grant lifts a deny only where its scope reaches.
	for _, slug := range []string{agentd.PermChatRead, agentd.PermChatPost, agentd.PermChatChannelsCreate} {
		require.NoError(t, db.SetAgentPermissionOverride(chatBob, slug, db.PermEffectDeny, "test"))
	}
	for slug, scope := range map[string]string{agentd.PermChatRead: `{"channel":["` + ui + `"]}`,
		agentd.PermChatPost: `{"channel":["` + ui + `"]}`, agentd.PermChatChannelsCreate: `{"group":["beta"]}`} {
		_, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: chatBob, Slug: slug, ScopeJSON: scope, GrantedBy: "test",
			GrantedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
		require.NoError(t, err)
	}
	assert.True(t, reads(chatBob, ui))
	assert.False(t, reads(chatBob, "ch:alpha/main"))
	assert.Equal(t, http.StatusNotFound, h.post(chatBob, "ch:alpha/main", "x").Code)
	assert.Equal(t, http.StatusForbidden,
		h.call(chatBob, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "x"}).Code)
}

// Scenario: automatic notices are told apart from what people write, and a
// sender cannot make a post look like one.
func TestChat_NoticesAreMarked(t *testing.T) {
	h := newChatFlow(t)
	h.mustPost(chatAnn, "ch:alpha", "talk")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	main, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: main.ID, Author: db.ChatOperator, Body: "nightly run", Source: "cron"})
	require.NoError(t, err)
	for query, want := range map[string][]string{"": {"talk", "nightly run"}, "&notices=hide": {"talk"}, "&notices=only": {"nightly run"}} {
		_, texts := h.history(chatBob, "channel=ch:alpha"+query)
		assert.Equal(t, want, texts, query)
	}
	code, _ := h.history(chatBob, "channel=ch:alpha&notices=some")
	assert.Equal(t, http.StatusBadRequest, code)
	rec := h.call(chatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "x", "source": "cron"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// Scenario: the agents use the chat through the CLI, page by page.
func TestChat_CLI(t *testing.T) {
	h := newChatFlow(t)
	out, errs, rc := h.cli(chatAnn, "channels", "create", "ui", "--description", "how it looks")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Made ch:alpha/ui (ch_")
	for i := range 5 {
		out, errs, rc = h.cli(chatAnn, "message", "ch:ui", fmt.Sprintf("post %d\n\x1b[31mred", i+1), "--key", fmt.Sprint("key", i))
		require.Zero(t, rc, errs)
	}
	assert.Regexp(t, `^Posted in ch:alpha/ui: #5 \(po_[0-9a-f]{12}\)\.\nPR for this\? .*\n$`, out)
	out, _, rc = h.cli(chatAnn, "message", "ch:ui", "post 5\n\x1b[31mred", "--key", "key4")
	require.Zero(t, rc)
	assert.Contains(t, out, "Already posted in ch:alpha/ui: #5")

	out, _, rc = h.cli(chatBob, "history", "ch:ui", "--limit", "2")
	require.Zero(t, rc)
	assert.Contains(t, out, "  post 4\n  [31mred")
	assert.NotContains(t, out, "\x1b")
	assert.NotContains(t, out, "post 3")
	require.Contains(t, out, "\nPosts #4 to #5 of #1 to #5; older: tclaude agent chat history ch:alpha/ui --before 4 --limit 2\n")
	out, _, _ = h.cli(chatBob, "history", "ch:ui", "--before", "2")
	assert.Contains(t, out, "post 1")
	assert.NotContains(t, out, "older")
	out, _, _ = h.cli(chatBob, "history", "ch:ui", "--after", "0", "--limit", "2")
	assert.Contains(t, out, "post 1")
	assert.Contains(t, out, "--after 2")
	out, _, _ = h.cli(chatBob, "history", "ch:ui", "--json")
	assert.True(t, json.Valid([]byte(out)))

	out, _, rc = h.cli("", "channels", "ls")
	require.Zero(t, rc)
	assert.Contains(t, out, "ch:alpha/ui")
	assert.Contains(t, out, "how it looks")
	out, _, rc = h.cli(chatAnn, "channels", "archive", "ch:ui")
	require.Zero(t, rc)
	assert.Contains(t, out, "Archived ch:alpha/ui")
	_, _, rc = h.cli(chatAnn, "channels", "create", "ui")
	require.Zero(t, rc)
	out, _, _ = h.cli(chatAnn, "channels", "ls", "--archived")
	old := regexp.MustCompile(`(ch_\w+)  archived: alpha/ui`).FindStringSubmatch(out)
	require.NotEmpty(t, old, out)
	out, _, _ = h.cli(chatBob, "history", old[1], "--limit", "2")
	assert.Contains(t, out, "history "+old[1]+" --before 4", "the next page is of the same channel")
	_, _, rc = h.cli(chatBob, "history", old[1], "--before", "-3")
	assert.Equal(t, 3, rc)
	_, _, rc = h.cli("", "channels", "ls", "nosuch")
	assert.Equal(t, 1, rc)
	_, _, rc = h.cli(chatAnn, "channels", "archive", "ch:ui")
	require.Zero(t, rc)
	_, errs, rc = h.cli(chatAnn, "message", old[1], "late")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "can only be read")
	_, errs, rc = h.cli(chatEve, "history", "ch:alpha/ui")
	assert.Equal(t, 1, rc)
	assert.Contains(t, errs, "no channel ch:alpha/ui")
}

// Scenario: the operator uses the chat from the dashboard, with the routes of
// the CLI. A linked machine's operator cannot, however far it is trusted.
func TestChat_FromTheDashboard(t *testing.T) {
	h := newChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	dash := agentd.BuildDashboardHandlerForTest()
	send := func(method, path string, body any) *httptest.ResponseRecorder {
		return testharness.Serve(dash, testharness.JSONRequest(t, method, path, body))
	}
	rec := send(http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha/main", "body": "hello @ann"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"name":"ann"`)
	assert.Contains(t, h.call(chatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha", nil).Body.String(), `"author":"operator"`)
	assert.Equal(t, http.StatusOK, send(http.MethodGet, "/v1/chat/waiting", nil).Code)

	peer := httptest.NewRecorder()
	agentd.ServePeerDashboardForTest(peer, testharness.JSONRequest(t, http.MethodGet, "/v1/chat/history?channel=ch:alpha/main", nil))
	assert.Equal(t, http.StatusForbidden, peer.Code)
	assert.NotContains(t, peer.Body.String(), "hello")

	open := http.NewServeMux()
	agentd.RegisterDashboardRoutesForTest(open)
	assert.NotEqual(t, http.StatusOK, testharness.Serve(open, testharness.JSONRequest(t, http.MethodGet, "/v1/chat/channels", nil)).Code, "no session")

	require.NoError(t, config.Save(&config.Config{}))
	assert.Equal(t, http.StatusNotFound, send(http.MethodGet, "/v1/chat/channels", nil).Code)
}
