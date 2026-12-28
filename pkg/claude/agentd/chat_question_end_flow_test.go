package agentd_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
)

type chatAskedView struct {
	Words      bool
	CanEnd     bool `json:"can_end"`
	CanReopen  bool `json:"can_reopen"`
	CanDismiss bool `json:"can_dismiss"`
	Ended      *struct {
		By  struct{ ID, Name string }
		How string
		Why string
	}
}

func (h *chatFlow) asked(conv, thread, id string) (chatAskedView, []string) {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	type post struct {
		ID, Body string
		Question *chatAskedView
	}
	var out struct {
		First   post
		Replies []post
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	var view chatAskedView
	texts := []string{}
	for i, p := range append([]post{out.First}, out.Replies...) {
		if p.ID == id && p.Question != nil {
			view = *p.Question
		}
		if i > 0 {
			texts = append(texts, p.Body)
		}
	}
	return view, texts
}

func (h *chatFlow) endQuestion(conv, id string, body map[string]any) int {
	h.t.Helper()
	body["question"] = id
	return h.call(conv, http.MethodPatch, "/v1/chat/questions", body).Code
}

// Scenario: an agent asks the operator, with options and without, and then needs no answer.
// It withdraws the question: that waits for nobody, takes no pick, and says who and why.
func TestChatQuestionEnd_WhoAskedWithdraws(t *testing.T) {
	h := newChatFlow(t)
	q := h.askColour(chatAnn, "operator")
	plain := h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "May I?", "ask": "operator"})
	require.Len(t, h.waiting("", "?on=me"), 2)
	assert.Equal(t, http.StatusForbidden, h.endQuestion(chatBob, q.ID, map[string]any{"end": true}), "it is not Bob's")

	out, _, rc := h.cli(chatAnn, "withdraw", plain.ID)
	require.Zero(t, rc)
	assert.Contains(t, out, "Nobody was told")
	assert.Equal(t, []string{q.ID}, h.waiting("", "?on=me"))
	view, texts := h.asked("", plain.ID, plain.ID)
	assert.Empty(t, texts)
	require.NotNil(t, view.Ended)
	assert.Equal(t, "ann", view.Ended.By.Name)

	out, _, rc = h.cli(chatAnn, "withdraw", q.ID, "Settled in the design")
	require.Zero(t, rc)
	assert.Contains(t, out, "in its thread")
	assert.Empty(t, h.waiting("", "?on=me"))
	view, texts = h.asked("", q.ID, q.ID)
	assert.Equal(t, []string{"I don't need an answer any more: Settled in the design"}, texts)
	assert.Equal(t, "Settled in the design", view.Ended.Why)
	assert.True(t, view.CanReopen)
	assert.False(t, view.CanEnd)
	assert.Equal(t, http.StatusConflict, h.sendCode("", map[string]any{"thread": q.ID, "pick": []int{1}}))
	assert.False(t, h.choiceThread("", q.ID).First.Choices.CanPick)
	out, _, _ = h.cli(chatAnn, "thread", q.ID)
	assert.Contains(t, out, "Withdrawn (ann): Settled in the design")

	require.Equal(t, http.StatusOK, h.endQuestion("", q.ID, map[string]any{"end": false}))
	assert.Equal(t, []string{q.ID}, h.waiting("", "?on=me"), "it is asked again")
	view, _ = h.asked("", q.ID, q.ID)
	assert.Nil(t, view.Ended)
	assert.True(t, view.CanEnd)
	h.send("", map[string]any{"thread": q.ID, "pick": []int{1}})
	assert.Equal(t, http.StatusConflict, h.endQuestion("", q.ID, map[string]any{"end": true}), "it has its answer")
}

// Scenario: the operator says that a question is not relevant any more, which whoever asked
// hears as an answer. Opened again it waits, whatever was written before.
func TestChatQuestionEnd_WhoIsAskedDismisses(t *testing.T) {
	h := newChatFlow(t)
	q := h.askColour(chatAnn, "operator")
	body := map[string]any{"end": true, "key": "k1"}
	require.Equal(t, http.StatusOK, h.endQuestion("", q.ID, body))
	require.Equal(t, http.StatusOK, h.endQuestion("", q.ID, body), "sent twice")
	view, texts := h.asked(chatAnn, q.ID, q.ID)
	assert.Equal(t, []string{"The operator dismissed the question. No option was chosen."}, texts)
	assert.Equal(t, "dismissed", view.Ended.How)
	require.NotNil(t, view.Ended)
	assert.Equal(t, "operator", view.Ended.By.ID)
	assert.Empty(t, h.waiting("", ""))
	require.NotEmpty(t, inboxOf(t, chatAnn), "Ann is told")

	require.Equal(t, http.StatusOK, h.endQuestion(chatAnn, q.ID, map[string]any{"end": false}))
	view, _ = h.asked("", q.ID, q.ID)
	assert.False(t, view.Words, "what ended it is no answer")
	assert.Equal(t, []string{q.ID}, h.waiting("", "?on=me"))
	assert.True(t, h.choiceThread("", q.ID).First.Choices.CanPick)
}

// Scenario: an answer in words settles a question with options, and one can still pick. An
// older question that is ended leaves the newer one of the thread waiting.
func TestChatQuestionEnd_WordsAndNewerQuestions(t *testing.T) {
	h := newChatFlow(t)
	q := h.askColour(chatAnn, "operator")
	before := h.choiceThread("", q.ID).First.Version
	h.send("", map[string]any{"thread": q.ID, "body": "Neither, make it red."})
	view, _ := h.asked("", q.ID, q.ID)
	assert.True(t, view.Words)
	assert.True(t, view.CanDismiss, "its options stand there still")
	theirs, _ := h.asked(chatAnn, q.ID, q.ID)
	assert.False(t, theirs.CanEnd, "Ann has her answer")
	first := h.choiceThread("", q.ID).First
	assert.True(t, first.Choices.CanPick)
	assert.Greater(t, first.Version, before, "a reader of changes gets it again")

	other := h.askColour(chatAnn, "operator")
	newer := h.send(chatAnn, map[string]any{"thread": other.ID, "body": "Or shall Bob choose?", "ask": "bob"})
	require.Equal(t, http.StatusOK, h.endQuestion("", other.ID, map[string]any{"end": true}))
	assert.Equal(t, []string{other.ID}, h.waiting(chatBob, "?on=me"), "Bob is still asked")
	require.Equal(t, http.StatusOK, h.endQuestion(chatAnn, newer.ID, map[string]any{"end": true}))
	assert.Empty(t, h.waiting(chatBob, "?on=me"))
	assert.Equal(t, http.StatusBadRequest, h.endQuestion("", h.send("", map[string]any{"channel": "ch:alpha", "body": "Hi"}).ID, map[string]any{"end": true}), "it asks nobody")
}

// Scenario: one thread has two questions to the same person, or one each way. Ending the
// older one, with a post in the thread, is no answer to the newer one, which goes on waiting.
func TestChatQuestionEnd_AnotherQuestionOfTheThreadWaits(t *testing.T) {
	h := newChatFlow(t)
	waited := func(conv string) string {
		t.Helper()
		var out struct {
			Waiting []struct{ Question *struct{ ID string } }
		}
		rec := h.call(conv, http.MethodGet, "/v1/chat/waiting?on=me", nil)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
		require.Len(t, out.Waiting, 1)
		require.NotNil(t, out.Waiting[0].Question, "the row names the question that waits")
		return out.Waiting[0].Question.ID
	}

	// Both ask the operator, who says that the older one is not relevant.
	older := h.askColour(chatAnn, "operator")
	newer := h.send(chatAnn, map[string]any{"thread": older.ID, "body": "Which size?", "ask": "operator"})
	require.Equal(t, http.StatusOK, h.endQuestion("", older.ID, map[string]any{"end": true}))
	assert.Equal(t, newer.ID, waited(""))
	view, _ := h.asked("", older.ID, newer.ID)
	assert.False(t, view.Words, "it is not answered")
	assert.True(t, view.CanEnd)
	h.send("", map[string]any{"thread": older.ID, "body": "Large"})
	assert.Empty(t, h.waiting("", "?on=me"))
	view, _ = h.asked("", older.ID, newer.ID)
	assert.True(t, view.Words)

	// The operator asks back, and Ann withdraws her own with a reason.
	asks := h.askColour(chatAnn, "operator")
	back := h.send("", map[string]any{"thread": asks.ID, "body": "What is it for?", "ask": "ann"})
	require.Equal(t, http.StatusOK, h.endQuestion(chatAnn, asks.ID, map[string]any{"end": true, "why": "found it"}))
	assert.Equal(t, back.ID, waited(chatAnn))
	view, _ = h.asked("", asks.ID, back.ID)
	assert.False(t, view.Words)
	assert.True(t, view.CanEnd)
}

// Scenario: a newer question is ended or deleted. It holds nothing up: the older one can
// be picked, waits when it is opened again, and waits for nobody when it is ended.
func TestChatQuestionEnd_ANewerOneThatIsGone(t *testing.T) {
	h := newChatFlow(t)
	end := func(id string, end bool) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.endQuestion(chatAnn, id, map[string]any{"end": end}))
	}
	q := h.askColour(chatAnn, "operator")
	second := h.send(chatAnn, map[string]any{"thread": q.ID, "body": "Or this?", "ask": "operator"})
	assert.False(t, h.choiceThread("", q.ID).First.Choices.CanPick)
	end(second.ID, true)
	assert.True(t, h.choiceThread("", q.ID).First.Choices.CanPick)
	end(q.ID, true)
	assert.Empty(t, h.waiting("", "?on=me"))
	end(q.ID, false)
	assert.Equal(t, []string{q.ID}, h.waiting("", "?on=me"))
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+second.ID, nil).Code)
	assert.Equal(t, []string{q.ID}, h.waiting("", "?on=me"), "also once the ended one is deleted")

	end(q.ID, true)
	third := h.send(chatAnn, map[string]any{"thread": q.ID, "body": "Or that?", "ask": "operator"})
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+third.ID, nil).Code)
	end(q.ID, false)
	assert.Equal(t, []string{q.ID}, h.waiting("", "?on=me"))
	end(q.ID, true)
	assert.Empty(t, h.waiting("", "?on=me"))
}

// Scenario: no option fits, and the operator will say what to do instead. Ann hears that nothing
// was chosen and that she is to wait, which she can tell from a pick and from a plain dismissal.
func TestChatQuestionEnd_WillExplain(t *testing.T) {
	h := newChatFlow(t)
	q := h.askColour(chatAnn, "operator")
	h.send("", map[string]any{"thread": q.ID, "body": "Neither."})
	assert.Equal(t, http.StatusForbidden, h.endQuestion(chatAnn, q.ID, map[string]any{"end": true, "explain": true}), "Ann is not asked")
	assert.Equal(t, http.StatusBadRequest, h.endQuestion("", q.ID, map[string]any{"end": false, "explain": true}))
	require.Equal(t, http.StatusOK, h.endQuestion("", q.ID, map[string]any{"end": true, "explain": true}))
	view, texts := h.asked(chatAnn, q.ID, q.ID)
	const says = "The operator dismissed the question and will explain what to do instead. No option was chosen."
	assert.Equal(t, []string{"Neither.", says}, texts)
	require.NotNil(t, view.Ended)
	assert.Equal(t, "will_explain", view.Ended.How)
	assert.Equal(t, http.StatusConflict, h.sendCode("", map[string]any{"thread": q.ID, "pick": []int{1}}))
	var told []string
	for _, m := range inboxOf(t, chatAnn) {
		told = append(told, agentd.MessageNudgeTextForTest(m.ID))
	}
	assert.Contains(t, strings.Join(told, "\n"), says+"\n(Wait for that explanation")
	out, _, rc := h.cli(chatAnn, "thread", q.ID, "--json")
	require.Zero(t, rc)
	assert.Contains(t, out, `"how": "will_explain"`)
	assert.Contains(t, out, `"will_explain": true`, "on the answer")
	out, _, _ = h.cli(chatAnn, "thread", q.ID)
	assert.Contains(t, out, "Dismissed, no option was chosen; what to do instead is to be explained in the thread")
	assert.Contains(t, out, "Whoever asked: Wait for that explanation")
}

// Scenario: the same in a direct message, which reaches an agent another way.
func TestChatQuestionEnd_WillExplainInADirectMessage(t *testing.T) {
	h := newChatFlow(t)
	q := h.send(chatAnn, map[string]any{"channel": "dm:operator", "body": "Which colour?", "ask": "operator", "options": blueOrGreen})
	require.Equal(t, http.StatusOK, h.endQuestion("", q.ID, map[string]any{"end": true, "explain": true}))
	var told []string
	for _, m := range inboxOf(t, chatAnn) {
		told = append(told, agentd.MessageNudgeTextForTest(m.ID))
	}
	assert.Contains(t, strings.Join(told, "\n"), "No option was chosen.\n(Wait for that explanation")
}

// Scenario: an agent is asked, and no option fits. Once it only dismissed the question, it cannot
// say afterwards that an explanation follows.
func TestChatQuestionEnd_AnAgentDismisses(t *testing.T) {
	h := newChatFlow(t)
	q := h.askColour(chatAnn, "bob")
	_, errs, rc := h.cli(chatBob, "withdraw", q.ID, "--explain")
	require.Zero(t, rc, errs)
	_, texts := h.asked(chatAnn, q.ID, q.ID)
	assert.Equal(t, []string{"bob dismissed the question and will explain what to do instead. No option was chosen."}, texts)
	q = h.askColour(chatAnn, "bob")
	_, errs, rc = h.cli(chatBob, "withdraw", q.ID)
	require.Zero(t, rc, errs)
	_, _, rc = h.cli(chatBob, "withdraw", q.ID, "--explain")
	assert.NotZero(t, rc)
}

// Scenario: "Dismiss" is sent again with its key after the question was opened again.
// The answer says how it stands now.
func TestChatQuestionEnd_ARetrySaysHowItStands(t *testing.T) {
	h := newChatFlow(t)
	q := h.askColour(chatAnn, "operator")
	body := map[string]any{"question": q.ID, "end": true, "key": "k1"}
	require.Contains(t, h.call("", http.MethodPatch, "/v1/chat/questions", body).Body.String(), `"ended":true`)
	require.Equal(t, http.StatusOK, h.endQuestion(chatAnn, q.ID, map[string]any{"end": false}))
	assert.Contains(t, h.call("", http.MethodPatch, "/v1/chat/questions", body).Body.String(), `"ended":false`)
	assert.Equal(t, []string{q.ID}, h.waiting("", "?on=me"))
}

// Scenario: Ann asks Bob twice while Bob is away, and withdraws the first. Bob is told that
// no answer is needed only once both are withdrawn.
func TestChatQuestionEnd_WhatWaitsForAnAgentSaysSo(t *testing.T) {
	h := newChatFlow(t)
	q := h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "Blue?", "ask": "bob"})
	second := h.send(chatAnn, map[string]any{"thread": q.ID, "body": "Large?", "ask": "bob"})
	const over = "needs no answer any more"
	text := func() string {
		t.Helper()
		mail := inboxOf(t, chatBob)
		require.Len(t, mail, 1)
		return agentd.MessageNudgeTextForTest(mail[0].ID)
	}
	require.Equal(t, http.StatusOK, h.endQuestion(chatAnn, q.ID, map[string]any{"end": true}))
	assert.Contains(t, text(), "; asks you")
	assert.NotContains(t, text(), over)
	require.Equal(t, http.StatusOK, h.endQuestion(chatAnn, second.ID, map[string]any{"end": true}))
	assert.Contains(t, text(), over)
}
