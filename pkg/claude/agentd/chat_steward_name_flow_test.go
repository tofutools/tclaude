package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// Scenario: a post names the Steward without the ending of its name.
func TestChatSteward_ShortName(t *testing.T) {
	s := newStewardHandoverFlow(t)
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Features == nil {
		cfg.Features = &config.FeaturesConfig{}
	}
	cfg.Features.Chat = true
	require.NoError(t, config.Save(cfg))
	h := &chatFlow{t, s.f}
	const seated, other = handoverWorker, handoverOther
	h.f.HaveConvWithTitle(seated, "Stewie-c9a6bc94")
	h.f.HaveConvWithTitle(other, "Ghost-0a1b2c3d")
	s.mustHandover(seated, "keep")
	talk := h.makeChannel("", map[string]any{"name": "talk", "no_group": true, "members": []string{h.agentID(seated), h.agentID(other)}})
	require.Len(t, talk.Added, 2)
	alone := h.makeChannel("", map[string]any{"name": "alone", "no_group": true, "members": []string{h.agentID(other)}})

	names := func(conv, channel, text string) (ids []string, answer chatAbsentAnswer) {
		t.Helper()
		answer = h.naming(conv, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": channel, "body": text})
		for _, one := range answer.Mentioned {
			ids = append(ids, one.ID)
		}
		return ids, answer
	}
	steward := []string{h.agentID(seated)}
	for _, conv := range []string{"", other} {
		for _, text := range []string{"@Stewie, look", "@stewie: look", "@Stewie-c9a6bc94 look", "@Stewie and @Stewie-c9a6bc94, look"} {
			ids, answer := names(conv, talk.ID, text)
			assert.Equal(t, steward, ids, text)
			assert.Empty(t, answer.Unresolved, text)
		}
	}
	assert.NotZero(t, h.toldOf(seated, "@Stewie, look"))
	for _, text := range []string{"@Stewie-11112222 look", "@Stewies look"} {
		ids, _ := names("", talk.ID, text)
		assert.Empty(t, ids, text)
	}
	ids, _ := names("", talk.ID, "@Ghost look")
	assert.Empty(t, ids, "only the Steward has a short name")
	rec := h.call("", http.MethodPost, "/v1/chat/posts", map[string]any{"channel": talk.ID, "body": "which one?", "ask": "Stewie"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Not in the channel: the author is told, and can let it in for that post.
	ids, out := names("", alone.ID, "@Stewie, look here")
	assert.Empty(t, ids)
	require.Len(t, out.Absent, 1)
	assert.Equal(t, h.agentID(seated), out.Absent[0].ID)
	assert.Equal(t, http.StatusOK, h.letIn("", "members", alone.ID, h.agentID(seated), out.ID))

	// Somebody who is called that.
	h.f.HaveConvWithTitle(other, "Stewie")
	ids, _ = names("", talk.ID, "@Stewie, you")
	assert.Equal(t, []string{h.agentID(other)}, ids)
	ids, _ = names("", talk.ID, "@Stewie-c9a6bc94, you")
	assert.Equal(t, steward, ids)
	solo := h.makeChannel("", map[string]any{"name": "solo", "no_group": true, "members": []string{h.agentID(seated)}})
	for _, name := range []string{"Stewie", "Stewie Two"} {
		h.f.HaveConvWithTitle(other, name)
		ids, out = names("", solo.ID, "@"+name+", you")
		assert.Empty(t, ids, name)
		require.Len(t, out.Absent, 1, name)
		assert.Equal(t, h.agentID(other), out.Absent[0].ID, "also while it is not in the channel")
	}
	rec = h.call("", http.MethodPost, "/v1/chat/posts", map[string]any{"channel": solo.ID, "body": "which one?", "ask": "Stewie"})
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// Another one has the seat: what was written means whom it meant.
	h.f.HaveConvWithTitle(other, "Stewie-0a1b2c3d")
	_, old := names("", talk.ID, "@Stewie, before")
	s.mustHandover(other, "keep")
	ids, _ = names("", talk.ID, "@Stewie, after")
	assert.Equal(t, []string{h.agentID(other)}, ids)
	edited := h.naming("", http.MethodPatch, "/v1/chat/posts", map[string]any{"post": old.ID, "body": "@Stewie, before that"})
	require.Len(t, edited.Mentioned, 1)
	assert.Equal(t, h.agentID(seated), edited.Mentioned[0].ID)
}
