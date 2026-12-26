package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type reactedPost struct {
	ID        string `json:"id"`
	Seq       int64  `json:"seq"`
	Body      string `json:"body"`
	Version   int64  `json:"version"`
	EditedAt  string `json:"edited_at"`
	Reactions []struct {
		Emoji string `json:"emoji"`
		Count int    `json:"count"`
		Who   []struct{ ID, Name string }
	} `json:"reactions"`
}

// shown is the reactions as "👀 ann bob, ✅ operator".
func (p reactedPost) shown() string {
	var all []string
	for _, r := range p.Reactions {
		one := r.Emoji
		for _, who := range r.Who {
			one += " " + who.Name
		}
		all = append(all, one)
	}
	return strings.Join(all, ", ")
}

func (h *chatFlow) tryReact(conv, post, emoji string) *httptest.ResponseRecorder {
	return h.call(conv, http.MethodPost, "/v1/chat/reactions", map[string]any{"post": post, "emoji": emoji})
}

func (h *chatFlow) tryUnreact(conv, post, emoji string) *httptest.ResponseRecorder {
	return h.call(conv, http.MethodDelete, "/v1/chat/reactions?"+url.Values{"post": {post}, "emoji": {emoji}}.Encode(), nil)
}

func (h *chatFlow) reacted(rec *httptest.ResponseRecorder) reactedPost {
	h.t.Helper()
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Post reactedPost }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Post
}

func shortName(t *testing.T, conv, name string) string {
	return strings.ReplaceAll(name, ",", "") + " (" + chatAgentID(t, conv)[:12] + ")"
}

func (h *chatFlow) refused(rec *httptest.ResponseRecorder, status int, code string) {
	h.t.Helper()
	assert.Equal(h.t, status, rec.Code, rec.Body.String())
	assert.Contains(h.t, rec.Body.String(), `"`+code+`"`)
}

// changes returns the channel's posts that changed after the version, and the version now.
func (h *chatFlow) changes(channel string, after int64) (posts []reactedPost, next int64) {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/history?channel="+url.QueryEscape(channel)+"&changed_after="+strconv.FormatInt(after, 10), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Posts []reactedPost `json:"posts"`
		Next  int64         `json:"next_changed_after"`
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Posts, out.Next
}

// Scenario: members and the operator react to a post. Everybody sees who did, twice is
// once, and each takes back only their own. It is a change of the post, and nothing new.
func TestChatReactions_OnAPost(t *testing.T) {
	h := newChatFlow(t)
	first, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "it is up"})
	h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "a later one"})
	h.history(chatBob, "channel=ch:alpha")
	before, version := h.changes("ch:alpha", 0)
	require.Len(t, before, 2)

	assert.Equal(t, "👀 bob", h.reacted(h.tryReact(chatBob, first.ID, ":eyes:")).shown())
	h.reacted(h.tryReact("", first.ID, "\u2764"))
	got := h.reacted(h.tryReact("", first.ID, "👀"))
	assert.Equal(t, "👀 bob operator, \u2764\uFE0F operator", got.shown())
	assert.Equal(t, 2, got.Reactions[0].Count)
	assert.Equal(t, chatAgentID(t, chatBob), got.Reactions[0].Who[0].ID)
	assert.Equal(t, got.Version, h.reacted(h.tryReact("", first.ID, "eyes")).Version, "nothing changed")

	changed, next := h.changes("ch:alpha", version)
	require.Len(t, changed, 1)
	assert.Equal(t, got.shown(), changed[0].shown())
	assert.Equal(t, before[0].Seq, changed[0].Seq)
	assert.Empty(t, changed[0].EditedAt)
	assert.Empty(t, h.channels(chatBob, "?unread=1"))

	assert.Equal(t, "👀 bob operator, \u2764\uFE0F operator", h.reacted(h.tryUnreact(chatBob, first.ID, "heart")).shown(), "it is not Bob's")
	assert.Equal(t, "👀 operator, \u2764\uFE0F operator", h.reacted(h.tryUnreact(chatBob, first.ID, "👀")).shown())
	changed, _ = h.changes("ch:alpha", next)
	require.Len(t, changed, 1)

	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+first.ID, nil).Code)
	posts, _ := h.changes("ch:alpha", 0)
	for _, p := range posts {
		assert.Empty(t, p.Reactions)
	}
	h.refused(h.tryReact(chatBob, first.ID, "👀"), http.StatusBadRequest, "invalid_arg")
}

// Scenario: what is no emoji, one too many, and whoever cannot post there is refused.
func TestChatReactions_Refused(t *testing.T) {
	h := newChatFlow(t)
	post, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "hi"})
	for _, text := range []string{"", "done", "👀👀", "👀 ok", "<b>"} {
		h.refused(h.tryReact(chatBob, post.ID, text), http.StatusBadRequest, "invalid_arg")
	}
	h.refused(h.tryReact(chatEve, post.ID, "👀"), http.StatusNotFound, "not_found")
	h.refused(h.tryReact(chatBob, "po_000000000000", "👀"), http.StatusNotFound, "not_found")

	animals := strings.Fields("🐶 🐱 🐭 🐹 🐰 🦊 🐻 🐼 🐨 🐯 🦁 🐮 🐷 🐸 🐵 🐔 🐧 🐦 🐤 🦆")
	require.Len(t, animals, db.ChatReactionsMax)
	for _, one := range animals {
		h.reacted(h.tryReact(chatBob, post.ID, one))
	}
	h.refused(h.tryReact(chatAnn, post.ID, "👀"), http.StatusConflict, "reaction_limit")
	h.reacted(h.tryReact(chatAnn, post.ID, "🐶"))

	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	h.refused(h.tryReact(chatBob, post.ID, "🐶"), http.StatusForbidden, "permission")
	h.refused(h.tryUnreact(chatBob, post.ID, "🐶"), http.StatusForbidden, "permission")

	// The operator reads along here, and is in it with nobody.
	private, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "psst"})
	h.refused(h.tryReact("", private.ID, "👀"), http.StatusForbidden, "auth")

	h.create(chatAnn, "alpha", "old")
	last, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:old", "body": "bye"})
	h.reacted(h.tryReact(chatAnn, last.ID, "👀"))
	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:old", map[string]any{"archived": true}))
	h.refused(h.tryReact("", last.ID, "👀"), http.StatusConflict, "read_only")
	h.refused(h.tryUnreact(chatAnn, last.ID, "👀"), http.StatusConflict, "read_only")
}

// Scenario: Bob is asked, and reacts by the number of the message. The thread goes on
// waiting for him, keeps its place, and nobody gets mail.
func TestChatReactions_IsNoAnswerAndWakesNobody(t *testing.T) {
	h := newChatFlow(t)
	asked, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "Blue or green?", "ask": "bob"})
	mail := inboxOf(t, chatBob)
	require.Len(t, mail, 1)
	thread := func() string {
		rec := h.call("", http.MethodGet, "/v1/chat/threads?post="+asked.ID, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			First struct {
				State json.RawMessage `json:"state"`
			} `json:"first"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return string(out.First.State)
	}
	before := thread()
	require.Contains(t, before, `"waits_for"`)

	number := strconv.FormatInt(mail[0].ID, 10)
	out, errs, rc := h.cli(chatBob, "react", number, "eyes")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "👀 is on #1 ("+asked.ID+").\n  👀 1 (bob)\n")
	assert.Equal(t, before, thread())
	assert.Empty(t, inboxOf(t, chatAnn))
	assert.Len(t, inboxOf(t, chatBob), 1)
	h.refused(h.tryReact(chatAnn, number, "👀"), http.StatusNotFound, "not_found")

	for _, args := range [][]string{{"history", "ch:alpha"}, {"thread", asked.ID}} {
		out, errs, rc = h.cli(chatAnn, args...)
		require.Zero(t, rc, errs)
		assert.Contains(t, out, "  👀 1 (bob)\n")
	}
	out, _, _ = h.cli(chatAnn, "history", "ch:alpha", "--json")
	assert.Contains(t, out, `"reactions"`)
	out, errs, rc = h.cli(chatBob, "react", asked.ID, "👀", "--remove")
	require.Zero(t, rc, errs)
	assert.Equal(t, "👀 of yours is not on #1 ("+asked.ID+").\n", out)
}

// Scenario: `chat status` tells the author of the reactions to its posts, once, and only
// the author: not of its own, nor of one that was taken back.
func TestChatReactions_StatusTellsOnce(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveConvWithTitle(chatBob, "bob, fine")
	post, _ := h.wakes(chatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "It is up: #142 [new]\nand more"})
	h.reacted(h.tryReact(chatAnn, post.ID, "🎉"))
	h.reacted(h.tryReact(chatBob, post.ID, "👍"))
	h.reacted(h.tryUnreact(chatBob, post.ID, "👍"))
	h.reacted(h.tryReact(chatBob, post.ID, "👀"))
	h.reacted(h.tryReact("", post.ID, "👀"))
	h.reacted(h.tryReact("", post.ID, "🧑‍🚀"))

	out, errs, rc := h.cli(chatBob, "status")
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, "reactions")
	look := testharness.JSONRequest(t, http.MethodGet, "/v1/inbox/status", nil)
	look.Header.Set("X-Tclaude-Target-Conv", chatAnn)
	rec := testharness.Serve(h.f.Mux, agentd.AsHumanPeer(look))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "reactions", "the operator only looks")
	out, errs, rc = h.cli(chatAnn, "status")
	require.Zero(t, rc, errs)
	assert.Equal(t, "Nothing waits for you.\n[system: reactions to your posts, nothing to answer: 👀 "+shortName(t, chatBob, "bob, fine")+", the operator, :astronaut: the operator on "+
		post.ID+" \"It is up: 142 'new' and more\"]\n", out)
	out, _, _ = h.cli(chatAnn, "status")
	assert.Equal(t, "Nothing waits for you.\n", out)
}

// Scenario: a reaction leads to no notice. The next message brings the line along, and the
// one after that does not.
func TestChatReactions_ComeWithTheNextNotice(t *testing.T) {
	g := newGapFlow(t)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}}))
	h := &chatFlow{t, g.Flow}
	post, _ := h.wakes(urRecipient, "/v1/chat/posts", map[string]any{"channel": "ch:team", "body": "it is done"})
	h.reacted(h.tryReact(urSender, post.ID, "✅"))
	g.pass(5 * time.Second)
	require.Empty(t, g.notices())

	g.took(g.send("first"))
	g.pass(5 * time.Second)
	g.send("second")
	got := g.notices()
	require.Len(t, got, 2)
	assert.True(t, strings.HasSuffix(got[0], "\n[system: reactions to your posts, nothing to answer: ✅ "+shortName(t, urSender, "po-coordinator")+" on "+post.ID+" \"it is done\"]"), got[0])
	assert.NotContains(t, got[1], "reactions")
}

// Scenario: a group's reactions go with its export and are news for nobody in the copy.
func TestChatReactions_InAGroupsExport(t *testing.T) {
	h, root := newTeamFlow(t)
	h.reacted(h.tryReact(teamBob, root.ID, "👀"))
	h.reacted(h.tryReact("", root.ID, "✅"))
	importArchiveOK(t, h.f, h.export("", "format=zip").Body.Bytes(), h.f.TestCwd("copy"), "copy")
	posts, _ := h.changes("ch:copy/main", 0)
	var shown []string
	for _, p := range posts {
		if len(p.Reactions) > 0 {
			shown = append(shown, p.Body+": "+p.shown())
			assert.NotEqual(t, chatAgentID(t, teamBob), p.Reactions[0].Who[0].ID, "the copy's own agent")
		}
	}
	require.Len(t, shown, 1)
	assert.Contains(t, shown[0], "👀 rob, ✅ operator")
	d, err := db.Open()
	require.NoError(t, err)
	var tell int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM chat_reactions r JOIN chat_posts p ON p.id = r.post_id JOIN chat_channels c ON c.id = p.channel_id
		JOIN agent_groups g ON g.id = c.group_id WHERE g.name = 'copy' AND r.tell <> ''`).Scan(&tell))
	assert.Zero(t, tell)
}
