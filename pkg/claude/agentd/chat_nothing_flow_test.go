package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChatNamesAloneAreRefused(t *testing.T) {
	h := newChatFlow(t)
	refused := func(conv, method string, body map[string]any, why string) {
		t.Helper()
		rec := h.call(conv, method, "/v1/chat/posts", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), why)
	}
	refused(chatAnn, http.MethodPost, map[string]any{"channel": "ch:alpha", "body": "@bob, @channel"}, "nothing but @bob, @channel")
	refused("", http.MethodPost, map[string]any{"channel": "ch:alpha", "body": "@bob", "ask": "bob"}, "add a message")
	refused(chatAnn, http.MethodPost, map[string]any{"channel": "ch:alpha", "body": "- "}, "the post is empty")
	refused(chatAnn, http.MethodPost, map[string]any{"channel": "dm:bob", "body": "@bob"}, "nothing but @bob")
	assert.NotContains(t, h.channels(chatAnn, ""), "dm:bob", "nothing was made for it")

	p := h.say(chatAnn, "@bob look")
	refused(chatAnn, http.MethodPatch, map[string]any{"post": p.ID, "body": "@bob"}, "nothing but @bob")
	rec := h.call(chatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": p.ID, "propose": true, "body": "@bob"})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "ann to bob", proposedState(t, rec.Body.Bytes()), "there it says who confirms")
	_, texts := h.history(chatAnn, "channel=ch:alpha")
	assert.Equal(t, []string{"@bob look"}, texts, "it stays as it was")
}
