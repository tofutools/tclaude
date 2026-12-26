package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// links are the channels that the newest post leads this reader to, as text>address.
func (h *chatFlow) links(conv, channel string) []string {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/history?channel="+channel, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Posts []struct {
			Channels []agent.ChatLink `json:"channels"`
		} `json:"posts"`
	}
	testharness.DecodeJSON(h.t, rec, &page)
	require.NotEmpty(h.t, page.Posts)
	out := []string{}
	for _, l := range page.Posts[len(page.Posts)-1].Channels {
		out = append(out, l.Text+">"+l.Address)
	}
	return out
}

// Scenario: Ann names channels in her posts. Each leads to the channel that she meant,
// also when that one is renamed and another gets its name.
func TestChatLinks_FollowTheChannel(t *testing.T) {
	h := newChatFlow(t)
	h.create(chatAnn, "alpha", "plans")
	h.mustPost(chatAnn, "ch:alpha/main", "see #Plans, #alpha/plans, #main and #4703 or `#plans`")
	assert.Equal(t, []string{"alpha/plans>ch:alpha/plans", "main>ch:alpha/main", "plans>ch:alpha/plans"}, h.links(chatBob, "ch:alpha/main"))

	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/plans", map[string]any{"name": "ideas"}))
	h.create(chatAnn, "alpha", "plans")
	assert.Equal(t, []string{"alpha/plans>ch:alpha/ideas", "main>ch:alpha/main", "plans>ch:alpha/ideas"}, h.links(chatBob, "ch:alpha/main"))

	out, _, rc := h.cli(chatBob, "history", "ch:alpha/main")
	require.Zero(t, rc)
	assert.Contains(t, out, "see #Plans (ch:alpha/ideas), #alpha/plans (ch:alpha/ideas), #main (ch:alpha/main) and #4703 or `#plans`")

	// A new post means the new one. An edit keeps what a name meant.
	first := h.say(chatAnn, "#plans")
	assert.Equal(t, []string{"plans>ch:alpha/plans"}, h.links(chatBob, "ch:alpha/main"))
	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/plans", map[string]any{"name": "later"}))
	h.create(chatAnn, "alpha", "plans")
	rec := h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": first.ID, "body": "again #plans and #ideas"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"ideas>ch:alpha/ideas", "plans>ch:alpha/later"}, h.links(chatBob, "ch:alpha/main"))
}

// Scenario: Ann names her private channel where Bob reads. He sees what she typed, and
// nothing tells him that it is a channel, not after a rename either.
func TestChatLinks_APrivateChannelStaysHidden(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.private(chatAnn, "secret")
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:alpha/secret", "cat"))
	h.mustPost(chatAnn, "ch:alpha/main", "@bob @cat see #secret")
	require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/secret", map[string]any{"name": "hush"}))

	assert.Equal(t, []string{"secret>ch:alpha/hush"}, h.links(chatCat, "ch:alpha/main"))
	assert.Equal(t, []string{"secret>ch:alpha/hush"}, h.links("", "ch:alpha/main"), "the operator reads all")
	rec := h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/main", nil)
	assert.Contains(t, rec.Body.String(), "#secret")
	assert.NotContains(t, rec.Body.String(), "hush")
	assert.NotContains(t, rec.Body.String(), `"channels"`)

	mail := func(conv string) string { return agentd.MessageNudgeTextForTest(inboxOf(t, conv)[0].ID) }
	assert.Contains(t, mail(chatCat), "see #secret (ch:alpha/hush)")
	assert.Contains(t, mail(chatBob), "see #secret")
	assert.NotContains(t, mail(chatBob), "hush")

	// Bob types the name himself: it stays text, and the answer does not differ from
	// that for a name of nothing.
	sent := h.call(chatBob, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha/main", "body": "what is #hush?"})
	require.Equal(t, http.StatusOK, sent.Code)
	assert.NotContains(t, sent.Body.String(), `"channels"`)
	assert.Empty(t, h.links("", "ch:alpha/main"))
}
