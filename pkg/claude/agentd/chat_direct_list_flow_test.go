package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

type chatDirectRow struct {
	ID, Address   string
	Closed, Waits bool
	RecentAt      string `json:"recent_at"`
	LastSeq       int64  `json:"last_seq"`
	Unread        *struct{ Posts, Named int }
}

// directRow is the row of the operator's direct message with the agent.
func (h *chatFlow) directRow(conv string) chatDirectRow {
	h.t.Helper()
	address := "dm:" + chatAgentID(h.t, conv)
	rec := h.call("", http.MethodGet, "/v1/chat/channels", nil)
	var out struct{ Channels []chatDirectRow }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, c := range out.Channels {
		if c.Address == address {
			return c
		}
	}
	h.t.Fatal("no direct message with " + conv)
	return chatDirectRow{}
}

func (h *chatFlow) directList(body map[string]any) int {
	h.t.Helper()
	return h.call("", http.MethodPost, "/v1/chat/direct", body).Code
}

// Scenario: the operator closes a direct message. It counts nowhere, and is back, with what
// was new in it, as soon as they open it or something new comes.
func TestChatDirectList_CloseAndBack(t *testing.T) {
	h := newChatFlow(t)
	h.mustPost(chatAnn, "dm:operator", "done with it")
	row := h.directRow(chatAnn)
	require.NotNil(t, row.Unread)
	assert.False(t, row.Closed)
	assert.NotEmpty(t, row.RecentAt)
	assert.Equal(t, 1, h.marks().ForYou)

	require.Equal(t, http.StatusOK, h.directList(map[string]any{"channel": row.ID, "closed": true, "seq": row.LastSeq}))
	shut := h.directRow(chatAnn)
	assert.True(t, shut.Closed)
	assert.Nil(t, shut.Unread)
	assert.Zero(t, h.marks().ForYou, "no number without a row that it is of")

	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}).Code)

	require.Equal(t, http.StatusOK, h.directList(map[string]any{"channel": "dm:" + chatAgentID(t, chatAnn)}))
	back := h.directRow(chatAnn)
	assert.False(t, back.Closed)
	assert.Equal(t, row.Unread, back.Unread, "neither closing read it, nor marking all as read meanwhile")

	require.Equal(t, http.StatusOK, h.directList(map[string]any{"channel": row.ID, "closed": true}))
	h.mustPost(chatAnn, "dm:operator", "one more thing")
	back = h.directRow(chatAnn)
	assert.False(t, back.Closed)
	require.NotNil(t, back.Unread)
	assert.Equal(t, 2, back.Unread.Posts)

	require.Equal(t, http.StatusOK, h.directList(map[string]any{"channel": row.ID, "closed": true, "seq": row.LastSeq}))
	assert.False(t, h.directRow(chatAnn).Closed, "a post that the page did not know of yet still shows")
}

// Scenario: a question waits in a direct message that is closed. It still waits for the
// operator.
func TestChatDirectList_WhatWaits(t *testing.T) {
	h := newChatFlow(t)
	h.send(chatAnn, map[string]any{"channel": "dm:operator", "body": "which?", "ask": "operator"})
	row := h.directRow(chatAnn)
	assert.True(t, row.Waits)
	require.Equal(t, http.StatusOK, h.directList(map[string]any{"channel": row.ID, "closed": true}))
	assert.True(t, h.directRow(chatAnn).Closed)
	assert.Equal(t, 1, h.marks().Waiting)
}

func TestChatDirectList_OnlyTheOperatorsOwn(t *testing.T) {
	h := newChatFlow(t)
	h.mustPost(chatAnn, "dm:operator", "hello")
	h.mustPost(chatAnn, "dm:"+chatAgentID(t, chatBob), "between us")
	var out struct {
		Channels []struct{ ID, Along string }
	}
	require.NoError(t, json.Unmarshal(h.call("", http.MethodGet, "/v1/chat/channels?along=1", nil).Body.Bytes(), &out))
	between := ""
	for _, c := range out.Channels {
		if c.Along == "direct" {
			between = c.ID
		}
	}
	require.NotEmpty(t, between)
	id := h.directRow(chatAnn).ID
	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodPost, "/v1/chat/direct", map[string]any{"channel": id, "closed": true}).Code)
	assert.Equal(t, http.StatusBadRequest, h.directList(map[string]any{"channel": "ch:alpha/main", "closed": true}))
	assert.Equal(t, http.StatusBadRequest, h.directList(map[string]any{"channel": between, "closed": true}))
	assert.NotContains(t, h.call(chatAnn, http.MethodGet, "/v1/chat/channels", nil).Body.String(), "recent_at", "an agent has no such list")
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
