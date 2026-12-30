package taskboard_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: what waits on the operator's answer reaches the phone by
// default; a plain notify-human message, often a status update, does not.
// A taskboard ask-operator question and a notify-human decision card are
// questions; the same notify-human without options is a message.
func TestPush_QuestionsForTheOperatorArePushedMessagesAreNot(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.f)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	require.NoError(t, db.GrantAgentPermission(h.worker, agentd.PermHumanNotify, "test"))

	rec := h.call(h.worker, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "Lane tint"})
	task := h.task(rec, http.StatusCreated)
	code, body := h.askOn(h.worker, task.ID, map[string]any{"title": "Lane colour?", "body": "secret context",
		"options": []map[string]any{{"label": "Amber"}, {"label": "Teal"}}})
	require.Equal(t, http.StatusCreated, code, body)
	got := flowtest.DrainPushes(t, p.Svc, 1)
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: Lane colour?", got[0].Payload.Title)
	assert.Contains(t, got[0].Payload.Body, "crew")
	assert.NotContains(t, got[0].Payload.Body, "secret context", "the question's context stays off the push")
	assert.Equal(t, "high", got[0].Header.Get("Urgency"))

	// A task made for a question asks it too, in a new window.
	p.Advance(2 * time.Minute)
	rec = h.call(h.worker, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{
		"title": "Ship on Friday?", "question": map[string]any{"options": []map[string]any{{"label": "Yes"}, {"label": "No"}}},
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	got = flowtest.DrainPushes(t, p.Svc, 1)
	assert.Equal(t, "tclaude: Ship on Friday?", got[0].Payload.Title, "a new window: the question itself")

	notifyHuman := func(body map[string]any) int64 {
		rec := testharness.Serve(h.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/notify-human", body), h.worker))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var created struct {
			ID int64 `json:"id"`
		}
		testharness.DecodeJSON(t, rec, &created)
		return created.ID
	}
	notifyHuman(map[string]any{"subject": "Status", "body": "CI is green."})
	agentd.WaitForBackgroundForTest()
	agentd.DrainPushForTest()
	assert.Empty(t, p.Svc.Pushes(), "a plain message is off for push by default")

	p.Advance(2 * time.Minute)
	id := notifyHuman(map[string]any{"subject": "Layout?", "body": "Pick one.", "options": []string{"Tabs", "Sidebar"}})
	got = flowtest.DrainPushes(t, p.Svc, 1)
	assert.Equal(t, "tclaude: Layout?", got[0].Payload.Title, "a decision card waits on the operator")
	assert.Equal(t, fmt.Sprintf("/?decide=%d", id), got[0].Payload.URL, "a tap opens the decision's form")
	assert.NotContains(t, got[0].Payload.Body, "Pick one.")
}

// Scenario: an agent that nobody named asks on a task. The push has the question's
// title, and nothing of what the agent's conversation is about.
func TestPush_AQuestionOfAnAgentWithoutAName(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.f)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	task := h.task(h.call(h.worker, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "Lane tint"}), http.StatusCreated)
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: h.worker, FirstPrompt: "the quincunx plan", Summary: "All about quincunx", IndexedAt: time.Now()}))
	code, body := h.askOn(h.worker, task.ID, map[string]any{"title": "Lane colour?", "body": "quincunx", "options": []map[string]any{{"label": "Amber"}, {"label": "Teal"}}})
	require.Equal(t, http.StatusCreated, code, body)
	got := flowtest.DrainPushes(t, p.Svc, 1)
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: Lane colour?", got[0].Payload.Title)
	assert.Contains(t, got[0].Payload.Body, " · crew")
	assert.NotContains(t, got[0].Payload.Body, "quincunx")
}

// Scenario: an agent asks three questions in a row. The first alerts; the
// next two, within the minute, replace it in place (same tag and topic, so
// the phone does not buzz again) with how many wait. After a quiet minute
// the next question alerts afresh.
func TestPush_QuestionsCollapsePerAsker(t *testing.T) {
	h := newTaskboardAssignFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.f)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	rec := h.call(h.worker, http.MethodPost, "/v1/groups/crew/taskboard/tasks", map[string]any{"title": "Lane tint"})
	task := h.task(rec, http.StatusCreated)
	ask := func(title string) flowtest.FakePush {
		code, body := h.askOn(h.worker, task.ID, map[string]any{"title": title, "options": []map[string]any{{"label": "Yes"}, {"label": "No"}}})
		require.Equal(t, http.StatusCreated, code, body)
		return flowtest.DrainPushes(t, p.Svc, 1)[0]
	}
	first := ask("Amber?")
	assert.Equal(t, "tclaude: Amber?", first.Payload.Title)
	p.Advance(20 * time.Second)
	second := ask("Teal?")
	assert.Equal(t, first.Payload.Tag, second.Payload.Tag, "a repeat replaces the first notification")
	assert.Equal(t, first.Header.Get("Topic"), second.Header.Get("Topic"))
	assert.Equal(t, "tclaude: 2 questions from tb-worker-2222 · crew", second.Payload.Title)
	assert.Equal(t, "Latest: Teal?", second.Payload.Body)
	p.Advance(50 * time.Second)
	third := ask("Mauve?")
	assert.Equal(t, first.Payload.Tag, third.Payload.Tag, "the window runs on from the latest question")
	assert.Contains(t, third.Payload.Title, "3 questions")

	p.Advance(61 * time.Second)
	fresh := ask("Grey?")
	assert.NotEqual(t, first.Payload.Tag, fresh.Payload.Tag, "after a quiet minute a question alerts afresh")
	assert.Equal(t, "tclaude: Grey?", fresh.Payload.Title)
}
