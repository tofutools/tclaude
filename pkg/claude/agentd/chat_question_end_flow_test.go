package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type chatAskedView struct {
	Words     bool
	CanEnd    bool `json:"can_end"`
	CanReopen bool `json:"can_reopen"`
	Ended     *struct {
		By  struct{ ID, Name string }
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
	assert.Equal(t, []string{"Not relevant any more."}, texts)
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
	assert.False(t, view.CanEnd)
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
