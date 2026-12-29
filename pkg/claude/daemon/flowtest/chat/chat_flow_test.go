package chat_test

import (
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

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: a group's members and the operator talk in its main channel, and
// everybody reads the same posts. Nobody in another group sees any of it.
func TestChat_MembersAndTheOperatorShareAChannel(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	assert.Equal(t, []string{"ch:alpha/main"}, h.Channels(flowtest.ChatAnn, ""))
	h.MustPost(flowtest.ChatAnn, "ch:alpha", "from Ann")
	h.MustPost(flowtest.ChatBob, "#alpha/main", "from Bob")
	h.MustPost("", "ch:alpha/main", "from the operator")
	for _, who := range []string{flowtest.ChatAnn, flowtest.ChatBob, ""} {
		code, texts := h.History(who, "channel=ch:alpha/main")
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, []string{"from Ann", "from Bob", "from the operator"}, texts)
	}
	rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha", nil)
	annID, err := db.AgentIDForConv(flowtest.ChatAnn)
	require.NoError(t, err)
	assert.Contains(t, rec.Body.String(), `"author":"`+annID+`","author_name":"ann"`)
	assert.Contains(t, rec.Body.String(), `"author":"operator"`)

	code, _ := h.History(flowtest.ChatEve, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusNotFound, code)
	hidden, missing := h.Post(flowtest.ChatEve, "ch:alpha/main", "x"), h.Post(flowtest.ChatEve, "ch:nowhere/main", "x")
	assert.Equal(t, http.StatusNotFound, hidden.Code)
	assert.Equal(t, missing.Body.String(), strings.ReplaceAll(hidden.Body.String(), "alpha", "nowhere"), "no hint that it exists")
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/channels?group=alpha", nil).Code)
	assert.Equal(t, []string{"ch:alpha/main", "ch:beta/main"}, h.Channels("", ""), "the operator sees every group")

	// Leaving the group ends the access at once.
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, flowtest.ChatBob))
	code, _ = h.History(flowtest.ChatBob, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusNotFound, code)
}

// Scenario: the chat is off, as it is unless the operator asks for it.
func TestChat_OffIsNoChat(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatAnn, "ch:alpha", "kept")
	require.NoError(t, config.Save(&config.Config{}))
	for _, who := range []string{"", flowtest.ChatAnn} {
		for _, r := range [][2]string{{http.MethodGet, "/v1/chat/channels"}, {http.MethodPost, "/v1/chat/channels"},
			{http.MethodPatch, "/v1/chat/channels"}, {http.MethodGet, "/v1/chat/history"}, {http.MethodPost, "/v1/chat/posts"}, {http.MethodPost, "/v1/chat/read"}, {http.MethodGet, "/v1/chat/unread"}, {http.MethodGet, "/v1/chat/mutes"}, {http.MethodPost, "/v1/chat/mutes"}, {http.MethodDelete, "/v1/chat/mutes"}, {http.MethodPost, "/v1/chat/direct"}, {http.MethodPost, "/v1/chat/wakes"}, {http.MethodGet, "/v1/chat/mailboxes"}, {http.MethodGet, "/v1/chat/search"},
			{http.MethodPatch, "/v1/chat/posts"}, {http.MethodDelete, "/v1/chat/posts"}, {http.MethodGet, "/v1/chat/threads"},
			{http.MethodPatch, "/v1/chat/threads"}, {http.MethodGet, "/v1/chat/waiting"}, {http.MethodPost, "/v1/chat/waiting/drop"},
			{http.MethodPost, "/v1/chat/reactions"}, {http.MethodDelete, "/v1/chat/reactions"}, {http.MethodGet, "/v1/chat/emojis"},
			{http.MethodGet, "/v1/chat/members"}, {http.MethodPost, "/v1/chat/members"}, {http.MethodDelete, "/v1/chat/members"}} {
			rec := h.Call(who, r[0], r[1], nil)
			assert.Equal(t, http.StatusNotFound, rec.Code, r)
			assert.Contains(t, rec.Body.String(), "feature_disabled")
		}
	}
	// A message to such a name is a message to an unknown agent, as before.
	_, chat, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha", "hi")
	_, other, otherRC := h.Cli(flowtest.ChatAnn, "message", "xx:alpha", "hi")
	assert.NotZero(t, rc)
	assert.Equal(t, otherRC, rc)
	assert.Equal(t, strings.ReplaceAll(other, "xx:", "ch:"), chat)

	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}}))
	_, texts := h.History(flowtest.ChatAnn, "channel=ch:alpha")
	assert.Equal(t, []string{"kept"}, texts)
}

func TestChat_AddressesAreNeverGuessed(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.F.HaveMember("beta", flowtest.ChatAnn)
	h.Create(flowtest.ChatAnn, "alpha", "ui")
	h.Create(flowtest.ChatAnn, "beta", "ui")
	rec := h.Post(flowtest.ChatAnn, "ch:ui", "x")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "ch:alpha/ui, ch:beta/ui")
	h.MustPost(flowtest.ChatBob, "ch:UI", "Bob is only in alpha")
	assert.Equal(t, http.StatusConflict, h.Post(flowtest.ChatAnn, "ch:main", "x").Code)
	h.MustPost(flowtest.ChatBob, "ch:main", "his only group's")

	// A group renamed to its channel's name: both fit, and both can be named.
	_, err := db.RenameAgentGroup("beta", "ui", "")
	require.NoError(t, err)
	rec = h.Post(flowtest.ChatEve, "ch:ui", "x")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "ch:ui/main, ch:ui/ui")
	h.MustPost(flowtest.ChatEve, "ch:ui/main", "main")
	h.MustPost(flowtest.ChatEve, "ch:ui/ui", "topic")

	for _, bad := range []string{"", "ch:", "dm:"} {
		assert.Equal(t, http.StatusBadRequest, h.Post(flowtest.ChatAnn, bad, "x").Code, "%q", bad)
	}
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatAnn, "ch_0123456789ab", "x").Code)
}

// Scenario: a channel is renamed, and then archived, while an agent is about to write
// in it. A post by the old name, or to what is archived, is refused and says why; one by
// the channel's id arrives after a rename. No refused post is stored.
func TestChat_PostsWhileAChannelIsRenamedOrArchived(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	id := h.Create(flowtest.ChatAnn, "", "design")
	require.Equal(t, http.StatusOK, h.Edit("", id, map[string]any{"name": "ux"}))
	rec := h.Post(flowtest.ChatBob, "ch:design", "by the old name")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "ch:design", "it says which channel is not there")
	h.MustPost(flowtest.ChatBob, id, "by its id")

	require.Equal(t, http.StatusOK, h.Edit("", id, map[string]any{"archived": true}))
	for _, ref := range []string{"ch:ux", id} {
		rec = h.Post(flowtest.ChatBob, ref, "too late")
		assert.Equal(t, http.StatusConflict, rec.Code, ref)
		assert.Contains(t, rec.Body.String(), "archived", ref)
	}
	require.Equal(t, http.StatusOK, h.Edit("", id, map[string]any{"archived": false}))
	h.MustPost(flowtest.ChatBob, "ch:ux", "open again")
	_, texts := h.History(flowtest.ChatAnn, "channel="+id)
	assert.Equal(t, []string{"by its id", "open again"}, texts)
}

func TestChat_MakingAndArchivingChannels(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	id := h.Create(flowtest.ChatAnn, "", "design")
	h.MustPost(flowtest.ChatBob, id, "by its id")
	assert.Equal(t, http.StatusForbidden, h.Edit(flowtest.ChatBob, "ch:design", map[string]any{"archived": true}), "a member who did not make it")
	assert.Equal(t, http.StatusNotFound, h.Edit(flowtest.ChatEve, "ch:alpha/design", map[string]any{"archived": true}))
	assert.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:design", map[string]any{"name": "ux", "description": "how it looks"}))
	h.MustPost(flowtest.ChatBob, id, "after the rename")

	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, flowtest.ChatBob, "test"))
	assert.Equal(t, http.StatusOK, h.Edit(flowtest.ChatBob, "ch:ux", map[string]any{"archived": true}), "an owner may")
	assert.Equal(t, http.StatusConflict, h.Post(flowtest.ChatAnn, "ch:ux", "late").Code)
	_, texts := h.History(flowtest.ChatAnn, "channel=ch:ux")
	assert.Equal(t, []string{"by its id", "after the rename"}, texts, "and it can still be read")
	assert.Equal(t, []string{"ch:alpha/main"}, h.Channels(flowtest.ChatAnn, ""))
	assert.Equal(t, []string{"ch:alpha/main", id}, h.Channels(flowtest.ChatAnn, "?archived=1"), "an archived one goes by its id")
	// The name is free for a new channel, and never opens the wrong one.
	id2 := h.Create(flowtest.ChatAnn, "alpha", "ux")
	assert.Equal(t, http.StatusConflict, h.Edit("", "ch:alpha/ux", map[string]any{"archived": false}), "the name is in use")
	assert.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:ux", map[string]any{"name": "ux2"}))
	h.MustPost(flowtest.ChatAnn, id2, "in the new one")
	assert.Equal(t, http.StatusOK, h.Edit("", "ch:alpha/ux", map[string]any{"archived": false}))

	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}, Chat: &config.ChatConfig{MaxChannels: 1}}))
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"name": "second"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "channel_limit")
	assert.Equal(t, http.StatusForbidden,
		h.Call(flowtest.ChatEve, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "x"}).Code)
}

// Scenario: an archived group's members can look back, and nobody writes.
func TestChat_ArchivedGroupIsReadOnly(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	send := map[string]any{"channel": "ch:alpha/main", "body": "before", "key": "k1"}
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", send).Code)
	require.NoError(t, db.ArchiveAgentGroup("alpha"))
	code, texts := h.History(flowtest.ChatBob, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"before"}, texts)
	code, _ = h.History(flowtest.ChatEve, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusNotFound, code)
	for _, who := range []string{flowtest.ChatAnn, ""} {
		assert.Equal(t, http.StatusConflict, h.Post(who, "ch:alpha/main", "after").Code)
	}
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", send)
	assert.Equal(t, http.StatusOK, rec.Code, "a retry is still answered")
	assert.Contains(t, rec.Body.String(), `"created":false`)

	require.NoError(t, db.DeleteAgentGroup("alpha"))
	assert.Empty(t, h.Channels(flowtest.ChatAnn, "?archived=1"))
	kept := h.Channels("", "?archived=1")
	require.Len(t, kept, 2)
	_, texts = h.History("", "channel="+kept[1])
	assert.Equal(t, []string{"before"}, texts, "the operator still reads a deleted group's")
	code, _ = h.History(flowtest.ChatAnn, "channel="+kept[1])
	assert.Equal(t, http.StatusNotFound, code)
}

func TestChat_GrantsAndDenies(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	ui := h.Create(flowtest.ChatAnn, "alpha", "ui")
	h.MustPost(flowtest.ChatAnn, "ch:ui", "hello")
	reads := func(conv, channel string) bool {
		code, _ := h.History(conv, "channel="+channel)
		return code == http.StatusOK
	}
	allow := func(slug string, scope map[string]any) { flowtest.GrantScoped(t, h.F, flowtest.ChatEve, slug, scope) }

	allow(agentd.PermChatRead, map[string]any{"channel": []string{ui}})
	assert.True(t, reads(flowtest.ChatEve, "ch:alpha/ui"))
	assert.False(t, reads(flowtest.ChatEve, "ch:alpha/main"), "the scope names one channel")
	assert.True(t, reads(flowtest.ChatEve, "ch:beta/main"), "her own group is not lost to the scoped grant")
	assert.Equal(t, []string{"ch:alpha/ui", "ch:beta/main"}, h.Channels(flowtest.ChatEve, ""), "a channel she was granted is listed")
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatEve, ui, "x").Code, "reading is not posting")
	assert.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, ui, map[string]any{"name": "ux"}))
	assert.True(t, reads(flowtest.ChatEve, "ch:alpha/ux"), "a rename keeps the grant")
	res := flowtest.PostPermissionScope(t, h.F, "grant", map[string]any{"target": flowtest.ChatEve, "slug": agentd.PermChatRead,
		"scope": map[string]any{"channel": []string{"ux"}}})
	assert.Equal(t, http.StatusBadRequest, res.Code, "a scope takes the id, which no other channel gets")

	allow(agentd.PermChatPost, map[string]any{"group": []string{"alpha"}})
	h.MustPost(flowtest.ChatEve, "ch:alpha/main", "posting implies reading")
	assert.True(t, reads(flowtest.ChatEve, "ch:alpha/main"))

	// A private channel: neither the group nor a grant on it is enough.
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE chat_channels SET private = 1 WHERE id = ?`, ui)
	require.NoError(t, err)
	assert.False(t, reads(flowtest.ChatBob, ui))
	assert.NotContains(t, h.Channels(flowtest.ChatBob, ""), "ch:alpha/ux")
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatRead, db.PermEffectGrant, "test"))
	assert.False(t, reads(flowtest.ChatBob, ui), "nor an unscoped one")
	assert.True(t, reads(flowtest.ChatEve, ui), "a grant that names it is")
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatEve, ui, "x").Code)
	assert.True(t, reads("", ui), "the operator reads every channel")

	// A deny wins over membership, and a deny of read over a right to post.
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.True(t, reads(flowtest.ChatBob, "ch:alpha/main"))
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatBob, "ch:alpha/main", "x").Code)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatEve, agentd.PermChatRead, db.PermEffectDeny, "test"))
	assert.False(t, reads(flowtest.ChatEve, "ch:beta/main"))
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatEve, "ch:beta/main", "x").Code)
	require.NoError(t, db.ArchiveAgentGroup("beta"))
	assert.False(t, reads(flowtest.ChatEve, "ch:beta/main"), "in an archived group too")

	// A scoped sudo grant lifts a deny only where its scope reaches.
	for _, slug := range []string{agentd.PermChatRead, agentd.PermChatPost, agentd.PermChatChannelsCreate} {
		require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, slug, db.PermEffectDeny, "test"))
	}
	for slug, scope := range map[string]string{agentd.PermChatRead: `{"channel":["` + ui + `"]}`,
		agentd.PermChatPost: `{"channel":["` + ui + `"]}`, agentd.PermChatChannelsCreate: `{"group":["beta"]}`} {
		_, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: flowtest.ChatBob, Slug: slug, ScopeJSON: scope, GrantedBy: "test",
			GrantedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
		require.NoError(t, err)
	}
	assert.True(t, reads(flowtest.ChatBob, ui))
	assert.False(t, reads(flowtest.ChatBob, "ch:alpha/main"))
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatBob, "ch:alpha/main", "x").Code)
	assert.Equal(t, http.StatusForbidden,
		h.Call(flowtest.ChatBob, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "x"}).Code)
}

// Scenario: automatic notices are told apart from what people write, and a
// sender cannot make a post look like one.
func TestChat_NoticesAreMarked(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatAnn, "ch:alpha", "talk")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	main, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: main.ID, Author: db.ChatOperator, Body: "nightly run", Source: "cron"})
	require.NoError(t, err)
	for query, want := range map[string][]string{"": {"talk", "nightly run"}, "&notices=hide": {"talk"}, "&notices=only": {"nightly run"}} {
		_, texts := h.History(flowtest.ChatBob, "channel=ch:alpha"+query)
		assert.Equal(t, want, texts, query)
	}
	code, _ := h.History(flowtest.ChatBob, "channel=ch:alpha&notices=some")
	assert.Equal(t, http.StatusBadRequest, code)
	rec := h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "x", "source": "cron"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// Scenario: the agents use the chat through the CLI, page by page.
func TestChat_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	out, errs, rc := h.Cli(flowtest.ChatAnn, "channels", "create", "ui", "--description", "how it looks")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Made ch:alpha/ui (ch_")
	for i := range 5 {
		out, errs, rc = h.Cli(flowtest.ChatAnn, "message", "ch:ui", fmt.Sprintf("post %d\n\x1b[31mred", i+1), "--key", fmt.Sprint("key", i))
		require.Zero(t, rc, errs)
	}
	assert.Regexp(t, `^Posted in ch:alpha/ui: #5 \(po_[0-9a-f]{12}\)\.\nPR for this\? .*\n$`, out)
	out, _, rc = h.Cli(flowtest.ChatAnn, "message", "ch:ui", "post 5\n\x1b[31mred", "--key", "key4")
	require.Zero(t, rc)
	assert.Contains(t, out, "Already posted in ch:alpha/ui: #5")

	out, _, rc = h.Cli(flowtest.ChatBob, "history", "ch:ui", "--limit", "2")
	require.Zero(t, rc)
	assert.Contains(t, out, "  post 4\n  [31mred")
	assert.NotContains(t, out, "\x1b")
	assert.NotContains(t, out, "post 3")
	require.Contains(t, out, "\nPosts #4 to #5 of #1 to #5; older: tclaude agent chat history ch:alpha/ui --before 4 --limit 2\n")
	out, _, _ = h.Cli(flowtest.ChatBob, "history", "ch:ui", "--before", "2")
	assert.Contains(t, out, "post 1")
	assert.NotContains(t, out, "older")
	out, _, _ = h.Cli(flowtest.ChatBob, "history", "ch:ui", "--after", "0", "--limit", "2")
	assert.Contains(t, out, "post 1")
	assert.Contains(t, out, "--after 2")
	out, _, _ = h.Cli(flowtest.ChatBob, "history", "ch:ui", "--json")
	assert.True(t, json.Valid([]byte(out)))

	out, _, rc = h.Cli("", "channels", "ls")
	require.Zero(t, rc)
	assert.Contains(t, out, "ch:alpha/ui")
	assert.Contains(t, out, "how it looks")
	out, _, rc = h.Cli(flowtest.ChatAnn, "channels", "archive", "ch:ui")
	require.Zero(t, rc)
	assert.Contains(t, out, "Archived ch:alpha/ui")
	_, _, rc = h.Cli(flowtest.ChatAnn, "channels", "create", "ui")
	require.Zero(t, rc)
	out, _, _ = h.Cli(flowtest.ChatAnn, "channels", "ls", "--archived")
	old := regexp.MustCompile(`(ch_\w+)  archived: alpha/ui`).FindStringSubmatch(out)
	require.NotEmpty(t, old, out)
	out, _, _ = h.Cli(flowtest.ChatBob, "history", old[1], "--limit", "2")
	assert.Contains(t, out, "history "+old[1]+" --before 4", "the next page is of the same channel")
	_, _, rc = h.Cli(flowtest.ChatBob, "history", old[1], "--before", "-3")
	assert.Equal(t, 3, rc)
	_, _, rc = h.Cli("", "channels", "ls", "nosuch")
	assert.Equal(t, 1, rc)
	_, _, rc = h.Cli(flowtest.ChatAnn, "channels", "archive", "ch:ui")
	require.Zero(t, rc)
	_, errs, rc = h.Cli(flowtest.ChatAnn, "message", old[1], "late")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "can only be read")
	_, errs, rc = h.Cli(flowtest.ChatEve, "history", "ch:alpha/ui")
	assert.Equal(t, 1, rc)
	assert.Contains(t, errs, "no channel ch:alpha/ui")
}

// Scenario: the operator uses the chat from the dashboard, with the routes of
// the CLI. A linked machine's operator cannot, however far it is trusted.
func TestChat_FromTheDashboard(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	dash := agentd.BuildDashboardHandlerForTest()
	send := func(method, path string, body any) *httptest.ResponseRecorder {
		return testharness.Serve(dash, testharness.JSONRequest(t, method, path, body))
	}
	rec := send(http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha/main", "body": "hello @ann"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"name":"ann"`)
	assert.Contains(t, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha", nil).Body.String(), `"author":"operator"`)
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
