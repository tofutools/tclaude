package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

type foldSeen struct {
	ID     string `json:"id"`
	Body   string `json:"body"`
	Folded *struct {
		Fold    int64  `json:"fold"`
		Thread  string `json:"thread"`
		Name    string `json:"name"`
		Address string `json:"address"`
		ByName  string `json:"by_name"`
		New     bool   `json:"new"`
	} `json:"folded"`
}

type foldPage struct {
	First   foldSeen   `json:"first"`
	Replies []foldSeen `json:"replies"`
	Next    int64      `json:"next_changed_after"`
	Channel struct {
		Version int64 `json:"version"`
	} `json:"channel"`
}

func foldRead(t *testing.T, h *flowtest.ChatFlow, conv, query string) (out foldPage) {
	t.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/threads?limit=200&post="+query, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// foldedIn are the texts of the answers that are folded, with the thread that each went on in.
func foldedIn(page foldPage) map[string]string {
	out := map[string]string{}
	for _, p := range page.Replies {
		if p.Folded != nil {
			out[p.Body] = p.Folded.Thread
		}
	}
	return out
}

func foldSet(t *testing.T, h *flowtest.ChatFlow, conv, thread string, folded bool) (changed bool) {
	t.Helper()
	rec := h.Call(conv, http.MethodPost, "/v1/chat/folds", map[string]any{"thread": thread, "folded": folded})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Changed bool `json:"changed"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Changed
}

// Scenario: Bob makes a new thread and folds what it has in the old one. Everybody gets the posts
// whole and is told that they are folded, a reader who had the thread open too. Unfolding is for
// everybody again, and the record has each change once.
func TestChatFolds_ForEverybody(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "about everything")
	h.Send("", map[string]any{"thread": root.ID, "body": "one"})
	h.Send("", map[string]any{"thread": root.ID, "body": "two"})
	h.Send("", map[string]any{"thread": root.ID, "body": "stays"})
	posts := foldRead(t, h, "", root.ID).Replies
	since := foldRead(t, h, "", root.ID).Channel.Version

	made := makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{root.ID, posts[0].ID, posts[1].ID}, "name": "Numbers", "fold": true})
	both := map[string]string{"one": made.ID, "two": made.ID}
	page := foldRead(t, h, "", root.ID)
	assert.Equal(t, both, foldedIn(page))
	assert.Nil(t, page.First.Folded, "a thread's first post stays")
	assert.Equal(t, "Numbers", page.Replies[0].Folded.Name)
	assert.Equal(t, "bob", page.Replies[0].Folded.ByName)
	assert.Equal(t, "ch:alpha/main", page.Replies[0].Folded.Address)
	assert.Equal(t, both, foldedIn(foldRead(t, h, "", fmt.Sprintf("%s&changed_after=%d", root.ID, since))), "who has it open is told")

	assert.False(t, foldSet(t, h, flowtest.ChatAnn, made.ID, true), "it is folded")
	assert.True(t, foldSet(t, h, flowtest.ChatAnn, made.ID, false))
	assert.False(t, foldSet(t, h, "", made.ID, false))
	assert.Empty(t, foldedIn(foldRead(t, h, "", root.ID)))
	assert.True(t, foldSet(t, h, "", made.ID, true))
	d, err := db.Open()
	require.NoError(t, err)
	var rows int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM chat_folds`).Scan(&rows))
	assert.Equal(t, 3, rows, "no row without a change")

	// The last fold of a post counts.
	other := makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{posts[1].ID}, "fold": true})
	assert.Equal(t, map[string]string{"one": made.ID, "two": other.ID}, foldedIn(foldRead(t, h, "", root.ID)))

	// What went on nowhere shows again: a deleted copy's original, and a deleted thread's all.
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/posts?post="+other.ID, nil).Code)
	assert.Equal(t, both, foldedIn(foldRead(t, h, "", root.ID)))
	since = foldRead(t, h, "", root.ID).Channel.Version
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/posts?post="+made.ID, nil).Code)
	page = foldRead(t, h, "", fmt.Sprintf("%s&changed_after=%d", root.ID, since))
	assert.Empty(t, foldedIn(page))
	assert.NotEmpty(t, page.Replies, "who has it open is told")
}

// Scenario: what is new to a reader isn't folded away unseen: they are told that it is new, and
// what names them stays until they read it. So does a question until it has its answer.
func TestChatFolds_WhatIsNewOrWaits(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "about everything")
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "seen"})
	foldRead(t, h, flowtest.ChatAnn, root.ID)
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "news"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "@ann look"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "red or blue?", "ask": "operator"})
	made := makeCopy(t, h, "", map[string]any{"posts": []string{root.ID}, "all_after": true, "fold": true})

	page := foldRead(t, h, flowtest.ChatAnn, root.ID)
	assert.Equal(t, map[string]string{"seen": made.ID, "news": made.ID}, foldedIn(page))
	assert.Equal(t, []bool{false, true}, []bool{page.Replies[0].Folded.New, page.Replies[1].Folded.New})
	assert.Contains(t, foldedIn(foldRead(t, h, flowtest.ChatAnn, root.ID)), "@ann look", "it is read now")
	h.Send("", map[string]any{"thread": root.ID, "body": "blue"})
	assert.Contains(t, foldedIn(foldRead(t, h, flowtest.ChatBob, root.ID)), "red or blue?", "it has its answer")
}

// Scenario: an agent folds a thread that the operator has never opened. What names the operator
// stays there for them.
func TestChatFolds_TheOperatorNamedInAThreadNeverOpened(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "about everything")
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "one"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "@operator look"})
	made := makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{root.ID}, "all_after": true, "fold": true})
	assert.Equal(t, map[string]string{"one": made.ID}, foldedIn(foldRead(t, h, "", root.ID)))
	assert.Len(t, foldedIn(foldRead(t, h, flowtest.ChatAnn, root.ID)), 2)
}

// Scenario: the posts went on in a channel that Ann can't read. Nothing tells Ann of it, and Ann
// can't unfold there.
func TestChatFolds_NobodyLearnsOfAChannel(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "about everything")
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "one"})
	rec := h.Call("", http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "secret", "private": true, "members": []string{"bob"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	made := makeCopy(t, h, "", map[string]any{"posts": []string{root.ID}, "all_after": true, "channel": "ch:alpha/secret", "fold": true})
	assert.Len(t, foldedIn(foldRead(t, h, "", root.ID)), 1)
	rec = h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?post="+root.ID, nil)
	assert.NotContains(t, rec.Body.String(), "secret")
	assert.NotContains(t, rec.Body.String(), made.ID)
	assert.NotEqual(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/folds", map[string]any{"thread": made.ID, "folded": false}).Code)
	assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodPost, "/v1/chat/folds", map[string]any{"thread": root.ID, "folded": true}).Code, "it has no copies")
}

// Scenario: the command line has one line for the fold, that says how to see the posts.
func TestChatFolds_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "about everything")
	one := h.Send("", map[string]any{"thread": root.ID, "body": "number one"})
	h.Send("", map[string]any{"thread": root.ID, "body": "number two"})
	made := makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{root.ID}, "all_after": true, "name": "Numbers"})
	read := func(args ...string) string {
		out, errs, rc := h.Cli(flowtest.ChatBob, append([]string{"thread", root.ID}, args...)...)
		require.Zero(t, rc, errs)
		return out
	}
	assert.Contains(t, read(), "number one", "not without being asked")
	out, errs, rc := h.Cli(flowtest.ChatBob, "fold", made.ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "are folded where they came from")
	out = read()
	assert.NotContains(t, out, "number ")
	assert.Contains(t, out, "▸ 2 posts continued in ch:alpha/main, thread "+made.ID+" (Numbers), folded by bob, ")
	assert.Contains(t, out, "--all prints them")
	assert.Contains(t, read("--all"), "number two")
	out = read("--around", one.ID)
	assert.Contains(t, out, "number one", "it was asked for")
	assert.Contains(t, out, "▸ 1 post continued")
	_, errs, rc = h.Cli(flowtest.ChatBob, "unfold", made.ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, read(), "number two")
}
