package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: an agent gives the operator options. The operator picks one, changes their
// mind, and takes that back; the question says each time what counts.
func TestChatChoices_PickAndPickAgain(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	q := h.AskColour(flowtest.ChatAnn, "operator")
	first := h.ChoiceThread("", q.ID).First
	require.NotNil(t, first.Choices)
	assert.Equal(t, "as now", first.Choices.Options[0].Description)
	assert.Equal(t, 2, first.Choices.Recommend)
	assert.Equal(t, "operator", first.Choices.Asked)
	assert.True(t, first.Choices.CanPick)
	assert.Empty(t, first.Choices.Picked)
	assert.False(t, h.ChoiceThread(flowtest.ChatBob, q.ID).First.Choices.CanPick, "bob is not asked")

	blue := h.Send("", map[string]any{"thread": q.ID, "question": q.ID, "pick": []int{1}})
	assert.Empty(t, h.Waiting("", "?on=me"), "a pick is an answer")
	now := h.ChoiceThread("", q.ID)
	assert.Equal(t, []int{1}, now.First.Choices.Picked)
	assert.Equal(t, "operator", now.First.Choices.PickedBy)
	assert.Equal(t, blue.ID, now.First.Choices.Answer)
	assert.True(t, now.First.Choices.CanPick)
	assert.Greater(t, now.First.Version, first.Version)
	require.Len(t, now.Replies, 1)
	assert.Equal(t, "Blue", now.Replies[0].Body)

	green := h.Send("", map[string]any{"thread": q.ID, "pick": []int{2}, "body": "But darker."})
	now = h.ChoiceThread(flowtest.ChatAnn, q.ID)
	assert.Equal(t, []int{2}, now.First.Choices.Picked)
	answer := now.Replies[1]
	assert.Equal(t, "Green (was: Blue)\nBut darker.", answer.Body)
	require.NotNil(t, answer.Pick)
	assert.Equal(t, q.ID, answer.Pick.Question)
	assert.Equal(t, []string{"Green"}, answer.Pick.Labels)
	assert.Equal(t, []string{"Blue"}, answer.Pick.Was)
	assert.Equal(t, "But darker.", answer.Pick.Words)

	// Editing changes the words, whether they come with the first line or without.
	for _, text := range []string{"Much darker.", "Green (was: Blue)\nMuch darker."} {
		rec := h.Call("", http.MethodPatch, "/v1/chat/posts", map[string]any{"post": green.ID, "body": text})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "Green (was: Blue)\nMuch darker.", h.ChoiceThread("", q.ID).Replies[1].Body)
	}

	rec := h.Call("", http.MethodPatch, "/v1/chat/posts", map[string]any{"post": green.ID, "body": ""})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "Green (was: Blue)", h.ChoiceThread("", q.ID).Replies[1].Body, "without words the line stays")

	before := h.ChoiceThread("", q.ID).First.Version
	require.Equal(t, http.StatusOK, h.Call("", http.MethodDelete, "/v1/chat/posts?post="+green.ID, nil).Code)
	now = h.ChoiceThread("", q.ID)
	assert.Equal(t, []int{1}, now.First.Choices.Picked, "the pick before counts again")
	assert.Greater(t, now.First.Version, before)
	assert.Nil(t, now.Replies[1].Pick)
}

// Scenario: a pick goes to the question that was shown, by the one asked, while it is open.
func TestChatChoices_WhoCanPickAndWhen(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	q := h.AskColour(flowtest.ChatAnn, "bob")
	pick := func(more ...any) map[string]any {
		body := map[string]any{"thread": q.ID, "pick": []int{2}}
		for i := 0; i < len(more); i += 2 {
			body[more[i].(string)] = more[i+1]
		}
		return body
	}
	assert.Equal(t, http.StatusForbidden, h.SendCode("", pick()), "the operator is not asked")
	assert.Equal(t, http.StatusForbidden, h.SendCode(flowtest.ChatAnn, pick()))
	assert.Equal(t, http.StatusBadRequest, h.SendCode(flowtest.ChatBob, pick("pick", []int{3})))
	assert.Equal(t, http.StatusBadRequest, h.SendCode(flowtest.ChatBob, pick("pick", []int{0})))
	assert.Equal(t, http.StatusBadRequest, h.SendCode(flowtest.ChatBob, pick("pick", []int{1, 2})), "one of them")
	assert.Equal(t, http.StatusConflict, h.SendCode(flowtest.ChatBob, pick("question", "po_000000000000")))
	assert.Empty(t, h.ChoiceThread(flowtest.ChatBob, q.ID).Replies, "what is refused is not posted")

	// The same send twice picks once, also when another pick came between.
	first := h.Send(flowtest.ChatBob, pick("key", "k1"))
	h.Send(flowtest.ChatBob, pick("pick", []int{1}, "key", "k2"))
	assert.Equal(t, first.ID, h.Send(flowtest.ChatBob, pick("key", "k1")).ID)
	assert.Equal(t, http.StatusConflict, h.SendCode(flowtest.ChatBob, pick("pick", []int{1}, "key", "k1")), "another pick is no retry")
	assert.Equal(t, []int{1}, h.ChoiceThread(flowtest.ChatBob, q.ID).First.Choices.Picked)

	done := func(done bool) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": q.ID, "done": done}).Code)
	}
	open := h.ChoiceThread(flowtest.ChatBob, q.ID).First
	done(true)
	closed := h.ChoiceThread(flowtest.ChatBob, q.ID).First
	assert.False(t, closed.Choices.CanPick)
	assert.Greater(t, closed.Version, open.Version)
	assert.Equal(t, http.StatusConflict, h.SendCode(flowtest.ChatBob, pick()))
	done(false)
	assert.True(t, h.ChoiceThread(flowtest.ChatBob, q.ID).First.Choices.CanPick)

	// Something else is asked in the thread: the first question takes no pick any more.
	next := h.Send(flowtest.ChatAnn, map[string]any{"thread": q.ID, "body": "And the size?", "ask": "bob", "multi": true,
		"options": []map[string]any{{"label": "Small"}, {"label": "Large"}, {"label": "Huge"}}})
	assert.False(t, h.ChoiceThread(flowtest.ChatBob, q.ID).First.Choices.CanPick)
	assert.Equal(t, http.StatusConflict, h.SendCode(flowtest.ChatBob, pick("question", q.ID)))
	rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/waiting?on=me", nil)
	var waiting struct {
		Waiting []struct{ Question *flowtest.ChatChoicePost }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &waiting))
	require.Len(t, waiting.Waiting, 1)
	require.NotNil(t, waiting.Waiting[0].Question)
	assert.Equal(t, next.ID, waiting.Waiting[0].Question.ID)
	assert.True(t, waiting.Waiting[0].Question.Choices.CanPick)
	page := func(after int64) (ids []string, next int64, more bool) {
		t.Helper()
		rec := h.Call(flowtest.ChatBob, http.MethodGet, fmt.Sprintf("/v1/chat/threads?post=%s&limit=1&changed_after=%d", q.ID, after), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Replies []flowtest.ChatChoicePost
			Next    int64 `json:"next_changed_after"`
			More    bool
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		for _, p := range out.Replies {
			ids = append(ids, p.ID)
		}
		return ids, out.Next, out.More
	}
	var at int64
	for more := true; more; {
		_, at, more = page(at)
	}
	sizes := h.Send(flowtest.ChatBob, pick("pick", []int{3, 1, 3}))
	changed, _, more := page(at)
	assert.ElementsMatch(t, []string{next.ID, sizes.ID}, changed, "one change, so one page, whatever its limit")
	assert.False(t, more)
	replies := h.ChoiceThread(flowtest.ChatBob, q.ID).Replies
	assert.Equal(t, sizes.ID, replies[len(replies)-1].ID)
	assert.Equal(t, "Small, Huge", replies[len(replies)-1].Body)

	h.Send(flowtest.ChatAnn, map[string]any{"thread": q.ID, "body": "When?", "ask": "bob"})
	assert.Equal(t, http.StatusConflict, h.SendCode(flowtest.ChatBob, pick()), "a question without options takes no pick")
}

func TestChatChoices_WhatAQuestionCanGive(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	option := func(label string) map[string]any { return map[string]any{"label": label} }
	seven := []map[string]any{}
	for _, l := range strings.Split("abcdefg", "") {
		seven = append(seven, option(l))
	}
	for name, body := range map[string]map[string]any{
		"asks nobody":        {"options": flowtest.BlueOrGreen},
		"one":                {"ask": "bob", "options": flowtest.BlueOrGreen[:1]},
		"seven":              {"ask": "bob", "options": seven},
		"twice the same":     {"ask": "bob", "options": []map[string]any{option("Blue"), option(" blue")}},
		"no label":           {"ask": "bob", "options": []map[string]any{option("Blue"), option(" ")}},
		"two lines":          {"ask": "bob", "options": []map[string]any{option("Blue"), option("Gr\neen")}},
		"a long label":       {"ask": "bob", "options": []map[string]any{option("Blue"), option(strings.Repeat("x", db.ChatOptionLabelMax+1))}},
		"recommends another": {"ask": "bob", "options": flowtest.BlueOrGreen, "recommend": 3},
		"multi alone":        {"ask": "bob", "multi": true},
		"pick in no thread":  {"pick": []int{1}},
		"question alone":     {"question": "po_000000000000"},
	} {
		body["channel"], body["body"] = "ch:alpha", "x"
		assert.Equal(t, http.StatusBadRequest, h.SendCode(flowtest.ChatAnn, body), name)
	}
	_, texts := h.History(flowtest.ChatAnn, "channel=ch:alpha")
	assert.Empty(t, texts)
	first := h.AskColour(flowtest.ChatAnn, "bob")
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+first.ID, nil).Code)
	assert.Nil(t, h.ChoiceThread(flowtest.ChatAnn, first.ID).First.Choices)
	assert.Equal(t, http.StatusConflict, h.SendCode(flowtest.ChatBob, map[string]any{"thread": first.ID, "pick": []int{1}}))
}

// Scenario: an agent that is asked reads the options with the command that picks, in a
// channel and in a direct message, and the command works.
func TestChatChoices_AnAgentIsAsked(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	command := regexp.MustCompile(`Pick with: tclaude agent (message .* --pick 1)\. Or answer in words\. To pick none: tclaude agent chat (withdraw po_\w+)`)
	for name, ask := range map[string]map[string]any{
		"channel": {"channel": "ch:alpha", "ask": "bob"},
		"direct":  {"channel": "dm:bob", "ask": "bob"},
	} {
		t.Run(name, func(t *testing.T) {
			ask["body"], ask["options"], ask["recommend"] = "Which colour?", flowtest.BlueOrGreen, 2
			q := h.Send(flowtest.ChatAnn, ask)
			mail := flowtest.InboxOf(t, flowtest.ChatBob)
			require.NotEmpty(t, mail)
			newest := mail[0]
			for _, m := range mail {
				if m.ID > newest.ID {
					newest = m
				}
			}
			notice := agentd.MessageNudgeTextForTest(newest.ID)
			assert.Contains(t, notice, "Which colour?\n1. Blue: as now\n2. Green (recommended)\nPick with: ")
			out, errs, rc := h.Cli(flowtest.ChatBob, "thread", q.ID)
			require.Zero(t, rc, errs)
			assert.Contains(t, out, "1. Blue: as now\n")
			found := command.FindStringSubmatch(notice)
			require.NotNil(t, found)
			_, errs, rc = h.Cli(flowtest.ChatBob, strings.Fields(found[1])...)
			require.Zero(t, rc, errs)
			now := h.ChoiceThread(flowtest.ChatAnn, q.ID)
			assert.Equal(t, []int{1}, now.First.Choices.Picked)
			assert.Equal(t, flowtest.ChatAgentID(t, flowtest.ChatBob), now.First.Choices.PickedBy)
		})
	}
	// The answer to a direct message is mail to the one who asked, with the label.
	var texts []string
	for _, m := range flowtest.InboxOf(t, flowtest.ChatAnn) {
		texts = append(texts, m.Body)
	}
	assert.Contains(t, texts, "Blue")
}

func TestChatChoices_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	out, errs, rc := h.Cli(flowtest.ChatAnn, "message", "ch:alpha/main", "Which?", "--ask", "operator",
		"--option", "Blue: as now", "--option", "Green", "--option", "Red", "--recommend", "2", "--multi")
	require.Zero(t, rc, errs)
	id := regexp.MustCompile(`po_\w+`).FindString(out)
	out, _, _ = h.Cli("", "thread", id)
	assert.Contains(t, out, "    1. Blue: as now\n    2. Green (recommended)\n    3. Red\n    Pick with: tclaude agent message ")
	_, errs, rc = h.Cli("", "message", "ch:alpha/main", "--thread", id, "--pick", "3, 1", "Both.")
	require.Zero(t, rc, errs)
	out, _, _ = h.Cli(flowtest.ChatAnn, "thread", id)
	assert.Contains(t, out, "  * 1. Blue: as now\n    2. Green (recommended)\n  * 3. Red\n    * picked in po_")
	assert.Contains(t, out, "  Blue, Red\n  Both.\n")
	for _, args := range [][]string{
		{"--option", "Blue", "--option", "Green"},
		{"--multi", "--ask", "operator"},
		{"--pick", "1"},
		{"--thread", id, "--pick", "Blue"},
	} {
		_, _, rc = h.Cli("", append([]string{"message", "ch:alpha/main", "x"}, args...)...)
		assert.Equal(t, 3, rc, args)
	}
}
