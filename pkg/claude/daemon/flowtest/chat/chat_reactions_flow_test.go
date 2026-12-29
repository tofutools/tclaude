package chat_test

import (
	"encoding/json"
	"net/http"
	"strconv"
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

func shortName(t *testing.T, conv, name string) string {
	return strings.ReplaceAll(name, ",", "") + " (" + flowtest.ChatAgentID(t, conv)[:12] + ")"
}

// Scenario: members and the operator react to a post. Everybody sees who did, twice is
// once, and each takes back only their own. It is a change of the post, and nothing new.
func TestChatReactions_OnAPost(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "it is up"})
	h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "a later one"})
	h.History(flowtest.ChatBob, "channel=ch:alpha")
	before, version := h.Changes("ch:alpha", 0)
	require.Len(t, before, 2)

	assert.Equal(t, "👀 bob", h.Reacted(h.TryReact(flowtest.ChatBob, first.ID, ":eyes:")).Shown())
	h.Reacted(h.TryReact("", first.ID, "\u2764"))
	got := h.Reacted(h.TryReact("", first.ID, "👀"))
	assert.Equal(t, "👀 bob operator, \u2764\uFE0F operator", got.Shown())
	assert.Equal(t, 2, got.Reactions[0].Count)
	assert.Equal(t, flowtest.ChatAgentID(t, flowtest.ChatBob), got.Reactions[0].Who[0].ID)
	assert.Equal(t, got.Version, h.Reacted(h.TryReact("", first.ID, "eyes")).Version, "nothing changed")

	changed, next := h.Changes("ch:alpha", version)
	require.Len(t, changed, 1)
	assert.Equal(t, got.Shown(), changed[0].Shown())
	assert.Equal(t, before[0].Seq, changed[0].Seq)
	assert.Empty(t, changed[0].EditedAt)
	assert.Empty(t, h.Channels(flowtest.ChatBob, "?unread=1"))

	assert.Equal(t, "👀 bob operator, \u2764\uFE0F operator", h.Reacted(h.TryUnreact(flowtest.ChatBob, first.ID, "heart")).Shown(), "it is not Bob's")
	assert.Equal(t, "👀 operator, \u2764\uFE0F operator", h.Reacted(h.TryUnreact(flowtest.ChatBob, first.ID, "👀")).Shown())
	changed, _ = h.Changes("ch:alpha", next)
	require.Len(t, changed, 1)

	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+first.ID, nil).Code)
	posts, _ := h.Changes("ch:alpha", 0)
	for _, p := range posts {
		assert.Empty(t, p.Reactions)
	}
	h.Refused(h.TryReact(flowtest.ChatBob, first.ID, "👀"), http.StatusBadRequest, "invalid_arg")
}

// Scenario: what is no emoji, one too many, and whoever cannot post there is refused.
func TestChatReactions_Refused(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	post, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "hi"})
	for _, text := range []string{"", "done", "👀👀", "👀 ok", "<b>"} {
		h.Refused(h.TryReact(flowtest.ChatBob, post.ID, text), http.StatusBadRequest, "invalid_arg")
	}
	h.Refused(h.TryReact(flowtest.ChatEve, post.ID, "👀"), http.StatusNotFound, "not_found")
	h.Refused(h.TryReact(flowtest.ChatBob, "po_000000000000", "👀"), http.StatusNotFound, "not_found")

	animals := strings.Fields("🐶 🐱 🐭 🐹 🐰 🦊 🐻 🐼 🐨 🐯 🦁 🐮 🐷 🐸 🐵 🐔 🐧 🐦 🐤 🦆")
	require.Len(t, animals, db.ChatReactionsMax)
	for _, one := range animals {
		h.Reacted(h.TryReact(flowtest.ChatBob, post.ID, one))
	}
	h.Refused(h.TryReact(flowtest.ChatAnn, post.ID, "👀"), http.StatusConflict, "reaction_limit")
	h.Reacted(h.TryReact(flowtest.ChatAnn, post.ID, "🐶"))

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	h.Refused(h.TryReact(flowtest.ChatBob, post.ID, "🐶"), http.StatusForbidden, "permission")
	h.Refused(h.TryUnreact(flowtest.ChatBob, post.ID, "🐶"), http.StatusForbidden, "permission")

	// The operator reads along here, and is in it with nobody.
	private, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "psst"})
	h.Refused(h.TryReact("", private.ID, "👀"), http.StatusForbidden, "auth")

	h.Create(flowtest.ChatAnn, "alpha", "old")
	last, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:old", "body": "bye"})
	h.Reacted(h.TryReact(flowtest.ChatAnn, last.ID, "👀"))
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:old", map[string]any{"archived": true}))
	h.Refused(h.TryReact("", last.ID, "👀"), http.StatusConflict, "read_only")
	h.Refused(h.TryUnreact(flowtest.ChatAnn, last.ID, "👀"), http.StatusConflict, "read_only")
}

// Scenario: Bob is asked, and reacts by the number of the message. The thread goes on
// waiting for him, keeps its place, and nobody gets mail.
func TestChatReactions_IsNoAnswerAndWakesNobody(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	asked, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "Blue or green?", "ask": "bob"})
	mail := flowtest.InboxOf(t, flowtest.ChatBob)
	require.Len(t, mail, 1)
	thread := func() string {
		rec := h.Call("", http.MethodGet, "/v1/chat/threads?post="+asked.ID, nil)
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
	out, errs, rc := h.Cli(flowtest.ChatBob, "react", number, "eyes")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "👀 is on #1 ("+asked.ID+").\n  👀 1 (bob)\n")
	assert.Equal(t, before, thread())
	assert.Empty(t, flowtest.InboxOf(t, flowtest.ChatAnn))
	assert.Len(t, flowtest.InboxOf(t, flowtest.ChatBob), 1)
	h.Refused(h.TryReact(flowtest.ChatAnn, number, "👀"), http.StatusNotFound, "not_found")

	for _, args := range [][]string{{"history", "ch:alpha"}, {"thread", asked.ID}} {
		out, errs, rc = h.Cli(flowtest.ChatAnn, args...)
		require.Zero(t, rc, errs)
		assert.Contains(t, out, "  👀 1 (bob)\n")
	}
	out, _, _ = h.Cli(flowtest.ChatAnn, "history", "ch:alpha", "--json")
	assert.Contains(t, out, `"reactions"`)
	out, errs, rc = h.Cli(flowtest.ChatBob, "react", asked.ID, "👀", "--remove")
	require.Zero(t, rc, errs)
	assert.Equal(t, "👀 of yours is not on #1 ("+asked.ID+").\n", out)
}

// Scenario: `chat status` tells the author of the reactions to its posts, once, and only
// the author: not of its own, nor of one that was taken back.
func TestChatReactions_StatusTellsOnce(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.F.HaveConvWithTitle(flowtest.ChatBob, "bob, fine")
	post, _ := h.Wakes(flowtest.ChatAnn, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "It is up: #142 [new]\nand more"})
	h.Reacted(h.TryReact(flowtest.ChatAnn, post.ID, "🎉"))
	h.Reacted(h.TryReact(flowtest.ChatBob, post.ID, "👍"))
	h.Reacted(h.TryUnreact(flowtest.ChatBob, post.ID, "👍"))
	h.Reacted(h.TryReact(flowtest.ChatBob, post.ID, "👀"))
	h.Reacted(h.TryReact("", post.ID, "👀"))
	h.Reacted(h.TryReact("", post.ID, "🧑‍🚀"))

	out, errs, rc := h.Cli(flowtest.ChatBob, "status")
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, "reactions")
	look := testharness.JSONRequest(t, http.MethodGet, "/v1/inbox/status", nil)
	look.Header.Set("X-Tclaude-Target-Conv", flowtest.ChatAnn)
	rec := testharness.Serve(h.F.Mux, agentd.AsHumanPeer(look))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "reactions", "the operator only looks")
	out, errs, rc = h.Cli(flowtest.ChatAnn, "status")
	require.Zero(t, rc, errs)
	assert.Equal(t, "Nothing waits for you.\n[system: reactions to your posts, nothing to answer: 👀 "+shortName(t, flowtest.ChatBob, "bob, fine")+", the operator, :astronaut: the operator on "+
		post.ID+" \"It is up: 142 'new' and more\"]\n", out)
	out, _, _ = h.Cli(flowtest.ChatAnn, "status")
	assert.Equal(t, "Nothing waits for you.\n", out)
}

// Scenario: a reaction leads to no notice. The next message brings the line along, and the
// one after that does not.
func TestChatReactions_ComeWithTheNextNotice(t *testing.T) {
	g := flowtest.NewGapFlow(t)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}}))
	h := &flowtest.ChatFlow{T: t, F: g.Flow}
	post, _ := h.Wakes(flowtest.UrRecipient, "/v1/chat/posts", map[string]any{"channel": "ch:team", "body": "it is done"})
	h.Reacted(h.TryReact(flowtest.UrSender, post.ID, "✅"))
	g.Pass(5 * time.Second)
	require.Empty(t, g.Notices())

	g.Took(g.Send("first"))
	g.Pass(5 * time.Second)
	g.Send("second")
	got := g.Notices()
	require.Len(t, got, 2)
	assert.True(t, strings.HasSuffix(got[0], "\n[system: reactions to your posts, nothing to answer: ✅ "+shortName(t, flowtest.UrSender, "po-coordinator")+" on "+post.ID+" \"it is done\"]"), got[0])
	assert.NotContains(t, got[1], "reactions")
}

// Scenario: a group's reactions go with its export and are news for nobody in the copy.
func TestChatReactions_InAGroupsExport(t *testing.T) {
	h, root := newTeamFlow(t)
	h.Reacted(h.TryReact(teamBob, root.ID, "👀"))
	h.Reacted(h.TryReact("", root.ID, "✅"))
	flowtest.ImportArchiveOK(t, h.F, h.Export("", "format=zip").Body.Bytes(), h.F.TestCwd("copy"), "copy")
	posts, _ := h.Changes("ch:copy/main", 0)
	var shown []string
	for _, p := range posts {
		if len(p.Reactions) > 0 {
			shown = append(shown, p.Body+": "+p.Shown())
			assert.NotEqual(t, flowtest.ChatAgentID(t, teamBob), p.Reactions[0].Who[0].ID, "the copy's own agent")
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
