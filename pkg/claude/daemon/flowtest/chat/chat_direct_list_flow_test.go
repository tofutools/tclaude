package chat_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: the operator closes a direct message. It counts nowhere, and is back, with what
// was new in it, as soon as they open it or something new comes.
func TestChatDirectList_CloseAndBack(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatAnn, "dm:operator", "done with it")
	row := h.DirectRow(flowtest.ChatAnn)
	require.NotNil(t, row.Unread)
	assert.False(t, row.Closed)
	assert.NotEmpty(t, row.RecentAt)
	assert.Equal(t, 1, h.Marks().ForYou)

	require.Equal(t, http.StatusOK, h.DirectList(map[string]any{"channel": row.ID, "closed": true, "seq": row.LastSeq}))
	shut := h.DirectRow(flowtest.ChatAnn)
	assert.True(t, shut.Closed)
	assert.Nil(t, shut.Unread)
	assert.Zero(t, h.Marks().ForYou, "no number without a row that it is of")

	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}).Code)

	require.Equal(t, http.StatusOK, h.DirectList(map[string]any{"channel": "dm:" + flowtest.ChatAgentID(t, flowtest.ChatAnn)}))
	back := h.DirectRow(flowtest.ChatAnn)
	assert.False(t, back.Closed)
	assert.Equal(t, row.Unread, back.Unread, "neither closing read it, nor marking all as read meanwhile")

	require.Equal(t, http.StatusOK, h.DirectList(map[string]any{"channel": row.ID, "closed": true}))
	h.MustPost(flowtest.ChatAnn, "dm:operator", "one more thing")
	back = h.DirectRow(flowtest.ChatAnn)
	assert.False(t, back.Closed)
	require.NotNil(t, back.Unread)
	assert.Equal(t, 2, back.Unread.Posts)

	require.Equal(t, http.StatusOK, h.DirectList(map[string]any{"channel": row.ID, "closed": true, "seq": row.LastSeq}))
	assert.False(t, h.DirectRow(flowtest.ChatAnn).Closed, "a post that the page did not know of yet still shows")
}

// Scenario: a question waits in a direct message that is closed. It still waits for the
// operator.
func TestChatDirectList_WhatWaits(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:operator", "body": "which?", "ask": "operator"})
	row := h.DirectRow(flowtest.ChatAnn)
	assert.True(t, row.Waits)
	require.Equal(t, http.StatusOK, h.DirectList(map[string]any{"channel": row.ID, "closed": true}))
	assert.True(t, h.DirectRow(flowtest.ChatAnn).Closed)
	assert.Equal(t, 1, h.Marks().Waiting)
}

func TestChatDirectList_OnlyTheOperatorsOwn(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatAnn, "dm:operator", "hello")
	h.MustPost(flowtest.ChatAnn, "dm:"+flowtest.ChatAgentID(t, flowtest.ChatBob), "between us")
	var out struct {
		Channels []struct{ ID, Along string }
	}
	require.NoError(t, json.Unmarshal(h.Call("", http.MethodGet, "/v1/chat/channels?along=1", nil).Body.Bytes(), &out))
	between := ""
	for _, c := range out.Channels {
		if c.Along == "direct" {
			between = c.ID
		}
	}
	require.NotEmpty(t, between)
	id := h.DirectRow(flowtest.ChatAnn).ID
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/direct", map[string]any{"channel": id, "closed": true}).Code)
	assert.Equal(t, http.StatusBadRequest, h.DirectList(map[string]any{"channel": "ch:alpha/main", "closed": true}))
	assert.Equal(t, http.StatusBadRequest, h.DirectList(map[string]any{"channel": between, "closed": true}))
	assert.NotContains(t, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/channels", nil).Body.String(), "recent_at", "an agent has no such list")
}

func TestChatDirectList_HowMany(t *testing.T) {
	cfg := &config.Config{}
	assert.Equal(t, 10, cfg.ChatDirectShown())
	cfg.Chat = &config.ChatConfig{DirectShown: new(int)}
	assert.Zero(t, cfg.ChatDirectShown(), "0 is all")
	*cfg.Chat.DirectShown = -1
	assert.Contains(t, config.Validate(cfg), "chat.direct_shown must be a whole number from 0, not -1")
	assert.Equal(t, 10, cfg.ChatDirectShown())
	assert.Equal(t, 3, cfg.ChatUndoSeconds())
}
