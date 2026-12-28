package chat_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: Ann names channels in her posts. Each leads to the channel that she meant,
// also when that one is renamed and another gets its name.
func TestChatLinks_FollowTheChannel(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Create(flowtest.ChatAnn, "alpha", "plans")
	h.MustPost(flowtest.ChatAnn, "ch:alpha/main", "see #Plans, #alpha/plans, #main and #4703 or `#plans`")
	assert.Equal(t, []string{"alpha/plans>ch:alpha/plans", "main>ch:alpha/main", "plans>ch:alpha/plans"}, h.Links(flowtest.ChatBob, "ch:alpha/main"))

	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/plans", map[string]any{"name": "ideas"}))
	h.Create(flowtest.ChatAnn, "alpha", "plans")
	assert.Equal(t, []string{"alpha/plans>ch:alpha/ideas", "main>ch:alpha/main", "plans>ch:alpha/ideas"}, h.Links(flowtest.ChatBob, "ch:alpha/main"))

	out, _, rc := h.Cli(flowtest.ChatBob, "history", "ch:alpha/main")
	require.Zero(t, rc)
	assert.Contains(t, out, "see #Plans (ch:alpha/ideas), #alpha/plans (ch:alpha/ideas), #main (ch:alpha/main) and #4703 or `#plans`")

	// A new post means the new one. An edit keeps what a name meant.
	first := h.Say(flowtest.ChatAnn, "#plans")
	assert.Equal(t, []string{"plans>ch:alpha/plans"}, h.Links(flowtest.ChatBob, "ch:alpha/main"))
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/plans", map[string]any{"name": "later"}))
	h.Create(flowtest.ChatAnn, "alpha", "plans")
	rec := h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": first.ID, "body": "again #plans and #ideas"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"ideas>ch:alpha/ideas", "plans>ch:alpha/later"}, h.Links(flowtest.ChatBob, "ch:alpha/main"))
}

// Scenario: Ann names her private channel where Bob reads. He sees what she typed, and
// nothing tells him that it is a channel, not after a rename either.
func TestChatLinks_APrivateChannelStaysHidden(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.Private(flowtest.ChatAnn, "secret")
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:alpha/secret", "cat"))
	h.MustPost(flowtest.ChatAnn, "ch:alpha/main", "@bob @cat see #secret")
	require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/secret", map[string]any{"name": "hush"}))

	assert.Equal(t, []string{"secret>ch:alpha/hush"}, h.Links(flowtest.ChatCat, "ch:alpha/main"))
	assert.Equal(t, []string{"secret>ch:alpha/hush"}, h.Links("", "ch:alpha/main"), "the operator reads all")
	rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/main", nil)
	assert.Contains(t, rec.Body.String(), "#secret")
	assert.NotContains(t, rec.Body.String(), "hush")
	assert.NotContains(t, rec.Body.String(), `"channels"`)

	mail := func(conv string) string { return agentd.MessageNudgeTextForTest(flowtest.InboxOf(t, conv)[0].ID) }
	assert.Contains(t, mail(flowtest.ChatCat), "see #secret (ch:alpha/hush)")
	assert.Contains(t, mail(flowtest.ChatBob), "see #secret")
	assert.NotContains(t, mail(flowtest.ChatBob), "hush")

	// Bob types the name himself: it stays text, and the answer does not differ from
	// that for a name of nothing.
	sent := h.Call(flowtest.ChatBob, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha/main", "body": "what is #hush?"})
	require.Equal(t, http.StatusOK, sent.Code)
	assert.NotContains(t, sent.Body.String(), `"channels"`)
	assert.Empty(t, h.Links("", "ch:alpha/main"))
}
