package chat_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

func TestChatNamesAloneAreRefused(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	refused := func(conv, method string, body map[string]any, why string) {
		t.Helper()
		rec := h.Call(conv, method, "/v1/chat/posts", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), why)
	}
	refused(flowtest.ChatAnn, http.MethodPost, map[string]any{"channel": "ch:alpha", "body": "@bob, @channel"}, "nothing but @bob, @channel")
	refused("", http.MethodPost, map[string]any{"channel": "ch:alpha", "body": "@bob", "ask": "bob"}, "add a message")
	refused(flowtest.ChatAnn, http.MethodPost, map[string]any{"channel": "ch:alpha", "body": "- "}, "the post is empty")
	refused(flowtest.ChatAnn, http.MethodPost, map[string]any{"channel": "dm:bob", "body": "@bob"}, "nothing but @bob")
	assert.NotContains(t, h.Channels(flowtest.ChatAnn, ""), "dm:bob", "nothing was made for it")

	p := h.Say(flowtest.ChatAnn, "@bob look")
	refused(flowtest.ChatAnn, http.MethodPatch, map[string]any{"post": p.ID, "body": "@bob"}, "nothing but @bob")
	rec := h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": p.ID, "propose": true, "body": "@bob"})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "ann to bob", flowtest.ProposedState(t, rec.Body.Bytes()), "there it says who confirms")
	_, texts := h.History(flowtest.ChatAnn, "channel=ch:alpha")
	assert.Equal(t, []string{"@bob look"}, texts, "it stays as it was")
}
