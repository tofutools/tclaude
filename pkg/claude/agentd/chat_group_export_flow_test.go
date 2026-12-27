package agentd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
)

const (
	teamAnn = "aaaaaaaa-0000-4000-8000-000000000001"
	teamBob = "bbbbbbbb-0000-4000-8000-000000000002"
	teamCat = "cccccccc-0000-4000-8000-000000000003" // writes nothing
)

// teamPost is a post as a page shows it.
type teamPost struct {
	ID         string `json:"id"`
	Thread     string `json:"thread"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name"`
	Body       string `json:"body"`
	DeletedAt  string `json:"deleted_at"`
	State      struct{ Name string }
	Mentions   []struct{ ID, Name string }
}

// newTeamFlow has the group team with Ann, Bob and Cat, a talk of theirs with Eve and the
// operator in its main channel, a channel ops, a private one and a direct message.
func newTeamFlow(t *testing.T) (h *chatFileFlow, root chatSent) {
	h = newChatFileFlow(t)
	h.f.HaveGroup("team")
	for conv, name := range map[string]string{teamAnn: "nan", teamBob: "rob", teamCat: "kit"} {
		h.f.HaveConvWithTitle(conv, name)
		h.f.HaveMember("team", conv)
	}
	main := func(body map[string]any) map[string]any {
		body["channel"] = "ch:team/main"
		return body
	}
	root = h.send(teamAnn, main(map[string]any{"body": "plan @rob"}))
	h.send(teamBob, map[string]any{"thread": root.ID, "body": "see " + root.ID + " of " + chatAgentID(t, teamAnn)})
	h.send("", map[string]any{"thread": root.ID, "body": "go @channel"})
	require.Equal(t, http.StatusOK, h.call(teamAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": root.ID, "name": "The plan"}).Code)
	h.send(teamAnn, main(map[string]any{"body": "Blue or green?", "ask": "operator",
		"options": []map[string]any{{"label": "Blue"}, {"label": "Green"}}}))
	done := h.send(teamBob, main(map[string]any{"body": "small thing"}))
	require.Equal(t, http.StatusOK, h.call(teamBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": done.ID, "done": true}).Code)
	gone := h.send(teamBob, main(map[string]any{"body": "a slip"}))
	require.Equal(t, http.StatusOK, h.call(teamBob, http.MethodDelete, "/v1/chat/posts?post="+gone.ID, nil).Code)
	h.sentFiles(h.postFiles(teamAnn, main(map[string]any{"body": "the notes"}), chatTestFile{"notes.md", "# hi"}))

	h.create("", "team", "ops")
	code, _ := h.setAdmin("", http.MethodPost, "ch:team/ops", "nan")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, http.StatusOK, h.invite("", "ch:team/ops", chatEve))
	h.send(chatEve, map[string]any{"channel": "ch:team/ops", "body": "from outside"})
	rec := h.call(teamAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "team", "name": "hush", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	h.send(teamAnn, map[string]any{"channel": "ch:team/hush", "body": "a secret"})
	h.send(teamAnn, map[string]any{"channel": "dm:rob", "body": "between us"})
	return h, root
}

func (h *chatFlow) teamPosts(conv, channel string) []teamPost {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/history?limit=100&channel="+url.QueryEscape(channel), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Posts []teamPost }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Posts
}

func (h *chatFlow) export(conv, query string) *httptest.ResponseRecorder {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/groups/team/export?"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	return rec
}

// Scenario: a group is exported with its chat and imported next to itself. The copy has
// the open channels as they were, the group that is there keeps its own, and nobody is
// told of anything.
func TestChatGroupExport_RoundTrip(t *testing.T) {
	for _, format := range []string{"paf", "zip"} {
		t.Run(format, func(t *testing.T) {
			h, root := newTeamFlow(t)
			rec := h.export("", "format="+format)
			const said = "2 open channels, 7 posts; left out: 1 private channel, 1 file, direct messages"
			assert.Equal(t, said, rec.Header().Get("X-Tclaude-Export-Chat"))
			if format == "zip" {
				exp, err := groupexport.Unmarshal(rec.Body.Bytes())
				require.NoError(t, err)
				raw, err := json.Marshal(exp.Chat)
				require.NoError(t, err)
				for _, secret := range []string{"a secret", "hush", "between us", h.stored} {
					assert.NotContains(t, string(raw), secret)
				}
			}
			before := h.teamPosts("", "ch:team/main")
			mail := len(inboxOf(t, teamBob))
			waiting := h.waiting("", "")

			res := importArchiveOK(t, h.f, rec.Body.Bytes(), h.f.TestCwd("copy"), "copy")
			assert.Equal(t, before, h.teamPosts("", "ch:team/main"), "what is there stays as it is")
			assert.Equal(t, []string{"from outside"}, bodies(h.teamPosts("", "ch:team/ops")))
			assert.Len(t, inboxOf(t, teamBob), mail)
			assert.Equal(t, waiting, h.waiting("", ""), "the imported question waits for nobody")

			assert.Empty(t, h.unread("ch:copy/main"))
			assert.Empty(t, h.unread("ch:copy/ops"))
			var copied []string
			channels, err := db.ListChatGroupChannels(res.GroupID, true)
			require.NoError(t, err)
			for _, c := range channels {
				copied = append(copied, c.ID)
			}
			require.Len(t, copied, 2)
			for _, conv := range []string{res.ConvRemaps[teamAnn], res.ConvRemaps[teamBob], res.ConvRemaps[teamCat]} {
				unread, err := db.ChatUnreadOf(chatAgentID(t, conv), copied)
				require.NoError(t, err)
				require.Len(t, unread, 2, "each has its mark")
				for id, u := range unread {
					assert.Zero(t, u.Posts, id)
					assert.Zero(t, u.Named, id)
				}
				for _, m := range inboxOf(t, conv) {
					assert.NotEmpty(t, m.Body, "no notice of a post")
				}
			}
			ann, bob := chatAgentID(t, res.ConvRemaps[teamAnn]), chatAgentID(t, res.ConvRemaps[teamBob])
			assert.Len(t, h.channelNow("ch:team/ops").Admins, 1)
			assert.Equal(t, []string{ann}, h.channelNow("ch:copy/ops").Admins)
			posts := h.teamPosts("", "ch:copy/main")
			require.Len(t, posts, 5, "the channel's own posts, one of them deleted")
			first := posts[0]
			assert.Equal(t, "plan @rob", first.Body)
			assert.Equal(t, "The plan", first.State.Name)
			assert.NotEqual(t, root.ID, first.ID)
			assert.Equal(t, ann, first.Author)
			assert.Equal(t, "nan", first.AuthorName)
			require.Len(t, first.Mentions, 1)
			assert.Equal(t, bob, first.Mentions[0].ID)
			assert.NotEmpty(t, posts[3].DeletedAt)
			assert.Empty(t, posts[3].Body)
			assert.Equal(t, "the notes\n\n[Not in the group's export: notes.md (4 bytes)]", posts[4].Body)

			thread := h.call("", http.MethodGet, "/v1/chat/threads?post="+first.ID, nil)
			require.Equal(t, http.StatusOK, thread.Code, thread.Body.String())
			var answers struct{ Replies []teamPost }
			require.NoError(t, json.Unmarshal(thread.Body.Bytes(), &answers))
			require.Len(t, answers.Replies, 2)
			assert.Equal(t, "see "+first.ID+" of "+ann, answers.Replies[0].Body, "ids in the text go along")
			assert.Equal(t, db.ChatImportedOperator, answers.Replies[1].Author)
			assert.Equal(t, db.ChatImportedOperator, answers.Replies[1].AuthorName)

			outside := h.teamPosts("", "ch:copy/ops")
			require.Len(t, outside, 1)
			assert.Equal(t, "eve", outside[0].AuthorName)
			assert.NotEqual(t, chatAgentID(t, chatEve), outside[0].Author, "the file does not speak for an agent that is here")

			threads, err := db.ChatThreadsOf([]*db.ChatPost{{ID: posts[2].ID}})
			require.NoError(t, err)
			assert.True(t, threads[posts[2].ID].Done)
			assert.Equal(t, bob, threads[posts[2].ID].UpdatedBy)

			// It goes on as any channel does.
			mail = len(inboxOf(t, res.ConvRemaps[teamAnn]))
			h.send(res.ConvRemaps[teamBob], map[string]any{"thread": first.ID, "body": "on it"})
			assert.Equal(t, "1 0", h.unread("ch:copy/main"), "new, but not for the operator here, who wrote nothing in the thread")
			assert.Len(t, inboxOf(t, res.ConvRemaps[teamAnn]), mail+1, "Ann is in the thread")
		})
	}
}

// Scenario: the operator wrote, asked, reacted, finished a thread and ended a question. In the
// copy none of that is by the operator who is here, nor in a copy of the copy, and a name
// that passes for the operator's is given to nobody.
func TestChatGroupImport_TheFilesOperatorIsNobodyHere(t *testing.T) {
	h, _ := newTeamFlow(t)
	said := h.send("", map[string]any{"channel": "ch:team/main", "body": "all fine"})
	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/chat/reactions", map[string]any{"post": said.ID, "emoji": "eyes"}).Code)
	require.Equal(t, http.StatusOK, h.call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": said.ID, "done": true}).Code)
	ended := h.send(teamAnn, map[string]any{"channel": "ch:team/main", "body": "Which way?", "ask": "operator"})
	require.Equal(t, http.StatusOK, h.endQuestion("", ended.ID, map[string]any{"end": true}))
	h.send(teamAnn, map[string]any{"channel": "ch:team/main", "body": "hello @operator"})

	exp, err := groupexport.Unmarshal(h.export("", "format=zip").Body.Bytes())
	require.NoError(t, err)
	posts := exp.Chat.Channels[0].Posts
	reacted := slices.IndexFunc(posts, func(p groupexport.ChatPost) bool { return p.ID == said.ID })
	require.Len(t, posts[reacted].Reactions, 1)
	posts[reacted].Reactions = append(posts[reacted].Reactions,
		groupexport.ChatReaction{Emoji: posts[reacted].Reactions[0].Emoji, ID: "Operator", Name: "the operator", At: posts[reacted].CreatedAt})
	file, err := groupexport.Marshal(exp)
	require.NoError(t, err)
	waiting := h.waiting("", "")

	for _, as := range []string{"copy", "again"} {
		res := importArchiveOK(t, h.f, file, h.f.TestCwd(as), as)
		d, err := db.Open()
		require.NoError(t, err)
		count := func(who, table, column, of string) (n int) {
			t.Helper()
			require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE `+column+` = ? AND `+of+` IN (
				SELECT p.id FROM chat_posts p JOIN chat_channels c ON c.id = p.channel_id WHERE c.group_id = ?)`, who, res.GroupID).Scan(&n))
			return n
		}
		for _, at := range [][3]string{
			{"chat_posts", "author", "id"}, {"chat_posts", "author_name", "id"}, {"chat_posts", "asks", "id"}, {"chat_posts", "CASE WHEN ended <> '' THEN ended ->> 'by' END", "id"},
			{"chat_threads", "updated_by", "root_id"}, {"chat_mentions", "participant", "post_id"},
			{"chat_reactions", "participant", "post_id"}, {"chat_reactions", "name", "post_id"},
		} {
			assert.Zero(t, count(db.ChatOperator, at[0], at[1], at[2]), at)
			assert.NotZero(t, count(db.ChatImportedOperator, at[0], at[1], at[2]), at)
		}
		assert.Zero(t, count("the operator", "chat_reactions", "name", "post_id"))
		channels, err := db.ListChatGroupChannels(res.GroupID, true)
		require.NoError(t, err)
		admins, err := db.ChatAdmins("")
		require.NoError(t, err)
		for _, c := range channels {
			assert.NotEqual(t, db.ChatOperator, c.CreatedBy)
			var member int
			require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM chat_members WHERE channel_id = ? AND participant IN (?, ?)`, c.ID, db.ChatOperator, db.ChatImportedOperator).Scan(&member))
			assert.Zero(t, member)
			assert.NotContains(t, admins[c.ID], db.ChatImportedOperator)
		}
		assert.Equal(t, waiting, h.waiting("", ""), "nothing in it waits for the operator")
		assert.Empty(t, h.unread("ch:"+as+"/main"))
		out, stderr, rc := h.cli("", "history", "ch:"+as+"/main")
		require.Zero(t, rc, stderr)
		assert.Contains(t, out, db.ChatImportedOperator)
		rec := h.call("", http.MethodGet, "/v1/groups/"+as+"/export?format=zip", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		file = rec.Body.Bytes()
	}
}

func bodies(posts []teamPost) []string {
	out := []string{}
	for _, p := range posts {
		out = append(out, p.Body)
	}
	return out
}

// Scenario: the group is gone from this machine when it is imported, so that its chat
// comes back with the ids that it had; a channel that is called as the group gets now is
// renamed.
func TestChatGroupExport_KeepsFreeIDs(t *testing.T) {
	h, root := newTeamFlow(t)
	archive := h.export("", "").Body.Bytes()
	_, _, err := db.DeleteAgentGroupAndChat("team")
	require.NoError(t, err)
	importArchiveOK(t, h.f, archive, h.f.TestCwd("back"), "ops")
	assert.Equal(t, root.ID, h.teamPosts("", "ch:ops/main")[0].ID)
	assert.Equal(t, []string{"from outside"}, bodies(h.teamPosts("", "ch:ops/ops-2")))
}

// Scenario: the chat stays out when asked to, when it is off, and in a file from before;
// a file whose chat makes no sense is refused before anything is written.
func TestChatGroupExport_WithoutAndRefused(t *testing.T) {
	h, _ := newTeamFlow(t)
	without := h.export("", "format=zip&chat=false")
	assert.Equal(t, "left out", without.Header().Get("X-Tclaude-Export-Chat"))
	exp, err := groupexport.Unmarshal(without.Body.Bytes())
	require.NoError(t, err)
	assert.Nil(t, exp.Chat)
	importArchiveOK(t, h.f, without.Body.Bytes(), h.f.TestCwd("one"), "one")
	assert.Empty(t, h.teamPosts("", "ch:one/main"))

	with := h.export("", "format=zip").Body.Bytes()
	for name, spoil := range map[string]func(*groupexport.Chat){
		"an answer to nothing": func(c *groupexport.Chat) { c.Channels[0].Posts[1].Root = "po_000000000000" },
		"a post twice":         func(c *groupexport.Chat) { c.Channels[0].Posts[1].ID = c.Channels[0].Posts[0].ID },
		"no such channel name": func(c *groupexport.Chat) { c.Channels[1].Name = "a b" },
		"an answer is done":    func(c *groupexport.Chat) { c.Channels[0].Posts[1].DoneAt = c.Channels[0].Posts[1].CreatedAt },
		"no time":              func(c *groupexport.Chat) { c.Channels[0].Posts[0].CreatedAt = "soon" },
	} {
		exp, err := groupexport.Unmarshal(with)
		require.NoError(t, err)
		spoil(exp.Chat)
		bad, err := groupexport.Marshal(exp)
		require.NoError(t, err)
		rec := importArchive(h.f, bad, h.f.TestCwd("bad"), "bad")
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		g, err := db.GetAgentGroupByName("bad")
		require.NoError(t, err)
		assert.Nil(t, g, name)
	}

	require.NoError(t, config.Save(&config.Config{}))
	assert.Empty(t, h.export("", "").Header().Get("X-Tclaude-Export-Chat"))
	res := importArchiveOK(t, h.f, with, h.f.TestCwd("off"), "off")
	assert.Contains(t, strings.Join(res.FileWarnings, "\n"), "the chat is off here")
}

// Scenario: an agent that may export the group takes only what it can read there.
func TestChatGroupExport_AsAnAgent(t *testing.T) {
	h, _ := newTeamFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(chatEve, agentd.PermGroupsExport, db.PermEffectGrant, "test"))
	assert.Equal(t, "1 open channel, 1 post; left out: private channels and any that the agent cannot read, direct messages",
		h.export(chatEve, "").Header().Get("X-Tclaude-Export-Chat"), "she is a guest in ops only")
}

// Scenario: groups rm keeps the chat, and with --delete-chat says what goes and asks.
func TestChatGroupDelete(t *testing.T) {
	h, _ := newTeamFlow(t)
	h.mustPost(chatAnn, "ch:alpha/main", "@bob another group's")
	bridgeAgentClientToMux(t, h.f.Mux)
	rm := func(yes, terminal bool, answer string) (string, string, int) {
		var out, errs bytes.Buffer
		rc := agent.RunGroupsRm("team", true, yes, strings.NewReader(answer), terminal, &out, &errs)
		return out.String(), errs.String(), rc
	}
	there := func() bool {
		g, err := db.GetAgentGroupByName("team")
		require.NoError(t, err)
		return g != nil
	}
	const goes = "3 channels (1 private), 8 posts, 1 file (4 B)"
	out, errs, rc := rm(false, false, "y\n")
	assert.NotZero(t, rc)
	assert.Contains(t, out, goes)
	assert.Contains(t, errs, "--yes")
	out, _, rc = rm(false, true, "\n")
	assert.Zero(t, rc)
	assert.Contains(t, out, "Aborted.")
	require.True(t, there())

	require.NoError(t, db.SetAgentPermissionOverride(teamAnn, agentd.PermGroupsDelete, db.PermEffectGrant, "test"))
	assert.Equal(t, http.StatusForbidden, h.call(teamAnn, http.MethodGet, "/v1/groups/team/chat", nil).Code)
	assert.Equal(t, http.StatusForbidden, h.call(teamAnn, http.MethodDelete, "/v1/groups/team?chat=delete", nil).Code)
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodDelete, "/v1/groups/team?chat=all", nil).Code)
	require.True(t, there())
	require.Equal(t, 1, h.inStore())
	direct := h.teamPosts(teamAnn, "dm:rob")

	out, errs, rc = rm(false, true, "y\n")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Deleted group \"team\" and its chat: "+goes)
	assert.False(t, there())
	assert.Zero(t, h.inStore())
	kept, err := db.ListChatDeletedGroupChannels()
	require.NoError(t, err)
	assert.Empty(t, kept)
	assert.Equal(t, direct, h.teamPosts(teamAnn, "dm:rob"), "a direct message is no group's")
	mail := inboxOf(t, teamBob)
	require.Len(t, mail, 1, "the notices of the posts went with them")
	assert.Contains(t, mail[0].Body, "between us")
	assert.Equal(t, []string{"@bob another group's"}, bodies(h.teamPosts("", "ch:alpha/main")))
	assert.Len(t, inboxOf(t, chatBob), 1)
}

// Scenario: without the flag the channels are kept, as an agent with the right to delete
// the group leaves them too.
func TestChatGroupDelete_KeepsByDefault(t *testing.T) {
	h, _ := newTeamFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(teamAnn, agentd.PermGroupsDelete, db.PermEffectGrant, "test"))
	require.Equal(t, http.StatusNoContent, h.call(teamAnn, http.MethodDelete, "/v1/groups/team", nil).Code)
	kept, err := db.ListChatDeletedGroupChannels()
	require.NoError(t, err)
	assert.Len(t, kept, 3)
	assert.Equal(t, 1, h.inStore())
}

// Scenario: a post as long as can be had a file. The copy has room for saying so, and can
// be exported and imported in turn. A main channel without posts keeps its description.
func TestChatGroupExport_LongPostAndAgain(t *testing.T) {
	h, _ := newTeamFlow(t)
	h.sentFiles(h.postFiles(teamAnn, map[string]any{"channel": "ch:team/ops", "body": strings.Repeat("å", db.ChatPostMaxBytes/2)}, chatTestFile{"long.md", "x"}))
	importArchiveOK(t, h.f, h.export("", "").Body.Bytes(), h.f.TestCwd("two"), "two")
	rec := h.call("", http.MethodGet, "/v1/groups/two/export", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	importArchiveOK(t, h.f, rec.Body.Bytes(), h.f.TestCwd("three"), "three")
	posts := h.teamPosts("", "ch:three/ops")
	require.Len(t, posts, 2)
	assert.LessOrEqual(t, len(posts[1].Body), db.ChatPostMaxBytes)
	assert.True(t, strings.HasSuffix(posts[1].Body, "…\n\n[Not in the group's export: long.md (1 bytes)]"), "it says what was cut and left out")

	g, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	c, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	require.Zero(t, c.LastSeq)
	require.Equal(t, http.StatusOK, h.edit("", "ch:beta/main", map[string]any{"description": "about beta"}))
	c, err = db.GetChatChannel(c.ID)
	require.NoError(t, err)
	chat, err := db.CollectGroupChat(g.ID, []*db.ChatChannel{c})
	require.NoError(t, err)
	require.Len(t, chat.Channels, 1)
	assert.Equal(t, "about beta", chat.Channels[0].Descr)
}

// Scenario: an answer by `agent reply --subject` to the notice of a post has a title, which
// goes along.
func TestChatGroupExport_Title(t *testing.T) {
	h, _ := newTeamFlow(t)
	h.send(teamBob, map[string]any{"channel": "ch:team/ops", "body": "@nan how is it?"})
	mail := inboxOf(t, teamAnn)
	require.NotEmpty(t, mail)
	newest := slices.MaxFunc(mail, func(a, b *db.AgentMessage) int { return int(a.ID - b.ID) })
	rec := h.call(teamAnn, http.MethodPost, fmt.Sprintf("/v1/messages/%d/reply", newest.ID), map[string]any{"subject": "State of ops", "body": "all well"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	res := importArchiveOK(t, h.f, h.export("", "").Body.Bytes(), h.f.TestCwd("copy"), "copy")
	channels, err := db.ListChatGroupChannels(res.GroupID, true)
	require.NoError(t, err)
	titles := map[string]string{}
	for _, c := range channels {
		chat, err := db.CollectGroupChat(res.GroupID, []*db.ChatChannel{c})
		require.NoError(t, err)
		for _, ch := range chat.Channels {
			for _, p := range ch.Posts {
				titles[p.Body] = p.Title
			}
		}
	}
	assert.Equal(t, "State of ops", titles["all well"])
}

// Scenario: a post names two open channels and a private one. The copy's links lead to
// the copy's channels, and the file tells nothing of the private one but the text.
func TestChatGroupExport_ChannelLinks(t *testing.T) {
	h, _ := newTeamFlow(t)
	h.send(teamAnn, map[string]any{"channel": "ch:team/main", "body": "see #ops, #main and #hush"})
	require.Equal(t, []string{"hush>ch:team/hush", "main>ch:team/main", "ops>ch:team/ops"}, h.links(teamAnn, "ch:team/main"))
	g, err := db.GetAgentGroupByName("team")
	require.NoError(t, err)
	channels, err := db.ListChatGroupChannels(g.ID, true)
	require.NoError(t, err)

	file := h.export("", "format=zip").Body.Bytes()
	exp, err := groupexport.Unmarshal(file)
	require.NoError(t, err)
	raw, err := json.Marshal(exp.Chat)
	require.NoError(t, err)
	for _, c := range channels {
		if c.Private {
			assert.NotContains(t, string(raw), c.ID)
		}
	}

	importArchiveOK(t, h.f, file, h.f.TestCwd("copy"), "copy")
	assert.Equal(t, []string{"main>ch:copy/main", "ops>ch:copy/ops"}, h.links("", "ch:copy/main"))
	assert.Equal(t, []string{"hush>ch:team/hush", "main>ch:team/main", "ops>ch:team/ops"}, h.links(teamAnn, "ch:team/main"), "what is there stays as it is")
}
