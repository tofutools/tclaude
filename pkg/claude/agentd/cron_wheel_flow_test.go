package agentd_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/wheel"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Wheel of context, cron side: a job sends a message drawn from a wheel
// instead of fixed text. Each recipient gets its own draw, the job's body is
// an optional prefix, and the run logs show what each firing drew.

type testWheel struct {
	Name    string
	GroupID int64
	Owner   string // agent id
	Entries []db.WheelEntry
}

// haveWheel creates an enabled shuffle-bag wheel and returns its id.
func haveWheel(t *testing.T, w testWheel) string {
	t.Helper()
	spec := db.WheelSpec{Name: w.Name, OwnerAgent: w.Owner, GroupID: w.GroupID, Mode: wheel.ModeBag, Enabled: true, By: "operator"}
	for _, e := range w.Entries {
		weight := e.Weight
		spec.Entries = append(spec.Entries, db.WheelEntryInput{Text: e.Text, Subject: e.Subject, Weight: &weight})
	}
	created, err := db.CreateWheel(spec)
	require.NoError(t, err)
	return created.ID
}

func patchWheel(t *testing.T, id string, p db.WheelPatch) {
	t.Helper()
	cur, err := db.GetWheel(id)
	require.NoError(t, err)
	require.NotNil(t, cur)
	p.By = "operator"
	_, err = db.UpdateWheel(id, cur.Revision, p)
	require.NoError(t, err)
}

func setWheelEnabled(t *testing.T, id string, enabled bool) {
	t.Helper()
	patchWheel(t, id, db.WheelPatch{Enabled: &enabled})
}

func parkWheelEntries(t *testing.T, id string) {
	t.Helper()
	cur, err := db.GetWheel(id)
	require.NoError(t, err)
	zero := 0
	var entries []db.WheelEntryInput
	for _, e := range cur.Entries {
		entries = append(entries, db.WheelEntryInput{ID: e.ID, Text: e.Text, Subject: e.Subject, Weight: &zero})
	}
	patchWheel(t, id, db.WheelPatch{Entries: &entries})
}

func wheelUsersOf(t *testing.T, id string) []db.WheelUser {
	t.Helper()
	u, err := db.WheelUsers(id)
	require.NoError(t, err)
	return u
}

type cronLogRun struct {
	Status   string     `json:"status"`
	ErrorMsg string     `json:"error_msg"`
	Draws    []drawJSON `json:"draws"`
}

// drawJSON is a draw as the API serves it.
type drawJSON struct {
	EntryText string `json:"entry_text"`
	Recipient string `json:"recipient"`
	MessageID *int64 `json:"message_id"`
}

func cronLogs(t *testing.T, f *testharness.Flow, id int64) []cronLogRun {
	t.Helper()
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodGet, "/v1/cron/"+strconv.FormatInt(id, 10)+"/logs", nil)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp struct {
		Runs []cronLogRun `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp.Runs
}

// canScheduleSelf grants an agent self.schedule (default-granted in a real
// setup, not in a flow test's fresh config).
func canScheduleSelf(t *testing.T, conv string) {
	t.Helper()
	require.NoError(t, db.SetAgentPermissionOverride(conv, agentd.PermSelfSchedule, db.PermEffectGrant, "test"))
}

func agentOf(t *testing.T, conv string) string {
	t.Helper()
	id, _, err := db.EnsureAgentForConv(conv, "test")
	require.NoError(t, err)
	require.NotEmpty(t, id, conv)
	return id
}

func TestCronWheel_GroupJobDealsEachMemberItsOwnDraw(t *testing.T) {
	f := newFlow(t)
	g := f.HaveGroup("crew")
	const po = "cwh1-popo-aaaa-bbbb-cccc-000000000001"
	const ann = "cwh1-anna-aaaa-bbbb-cccc-000000000002"
	const bob = "cwh1-bobb-aaaa-bbbb-cccc-000000000003"
	for _, m := range []string{po, ann, bob} {
		f.HaveConvWithTitle(m, m[5:9])
		f.HaveMember("crew", m)
	}
	wheel := haveWheel(t, testWheel{Name: "dev-nudges", GroupID: g.ID, Entries: []db.WheelEntry{
		{Text: "Re-run only the tests you touched.", Subject: "test scope", Weight: 1},
		{Text: "Is your Background / Purpose still true?", Weight: 1},
		{Text: "parked", Weight: 0},
	}})

	id := createCronJobAsAgent(t, f, po, map[string]any{
		"target": "group:crew", "interval": "10m", "name": "nudge",
		"body": "Reminder:", "body_wheel_id": wheel, "queue_when_offline": true,
	})
	job, err := db.GetAgentCronJob(id)
	require.NoError(t, err)
	assert.Equal(t, wheel, job.BodyWheelID)

	// Two firings. Each deals every member a draw from its own bag; an
	// undelivered earlier tick is replaced by the later one, as for any cron
	// job, so a member's inbox holds the latest draw.
	require.Equal(t, "ok", fireCronNow(t, f, id))
	require.Equal(t, "ok", fireCronNow(t, f, id))

	runs := cronLogs(t, f, id) // newest first
	require.Len(t, runs, 2)
	byRecipient := map[string][]drawJSON{}
	for i := len(runs) - 1; i >= 0; i-- {
		assert.Equal(t, "ok", runs[i].Status)
		require.Len(t, runs[i].Draws, 2, "one draw per recipient per firing")
		for _, d := range runs[i].Draws {
			require.NotNil(t, d.MessageID, "each draw names the message it went out in")
			byRecipient[d.Recipient] = append(byRecipient[d.Recipient], d)
		}
	}
	for _, m := range []string{ann, bob} {
		draws := byRecipient[agentOf(t, m)]
		require.Len(t, draws, 2, m)
		assert.ElementsMatch(t, []string{"Re-run only the tests you touched.", "Is your Background / Purpose still true?"},
			[]string{draws[0].EntryText, draws[1].EntryText},
			"%s's own bag deals each live entry once, never a parked one", m)
		rows, err := db.ListAgentMessagesForConv(m, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1, m)
		latest := draws[1]
		assert.Equal(t, *latest.MessageID, rows[0].ID, "the inbox holds the latest draw's message")
		assert.Equal(t, "Reminder:\n\n"+latest.EntryText, rows[0].Body, "the body is the prefix, then the entry")
		if latest.EntryText == "Re-run only the tests you touched." {
			assert.Equal(t, "[cron:nudge] test scope", rows[0].Subject, "no job subject: the entry's")
		} else {
			assert.Equal(t, "[cron:nudge] cron", rows[0].Subject)
		}
	}
	assert.Zero(t, msgRowCount(t, po), "the owner is not sent its own nudge")

	// The job reads back with its wheel, and the wheel lists the job as a user.
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/cron", nil)))
	assert.Contains(t, rec.Body.String(), `"body_wheel_name":"dev-nudges"`)
	assert.Contains(t, wheelUsersOf(t, wheel), db.WheelUser{Kind: "cron", ID: strconv.FormatInt(id, 10), Name: "nudge"})
}

func TestCronWheel_SoloJobDrawsAndALocalSubjectWins(t *testing.T) {
	f := newFlow(t)
	const me = "cwh2-self-aaaa-bbbb-cccc-000000000001"
	f.HaveConvWithTitle(me, "me")
	canScheduleSelf(t, me)
	wheel := haveWheel(t, testWheel{Name: "lessons", Owner: agentOf(t, me), Entries: []db.WheelEntry{
		{Text: "Fix flaky tests deterministically.", Subject: "flake", Weight: 5},
	}})
	id := createCronJobAsAgent(t, f, me, map[string]any{
		"target": ".", "interval": "1h", "subject": "memory", "body_wheel_id": wheel, "queue_when_offline": true,
	})
	require.Equal(t, "ok", fireCronNow(t, f, id))
	rows, err := db.ListAgentMessagesForConv(me, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "Fix flaky tests deterministically.", rows[0].Body, "no prefix: just the entry")
	assert.Equal(t, "[cron] memory", rows[0].Subject, "the job's own subject wins over the entry's")
	runs := cronLogs(t, f, id)
	require.Len(t, runs, 1)
	require.Len(t, runs[0].Draws, 1)
	assert.Equal(t, rows[0].ID, *runs[0].Draws[0].MessageID)
}

func TestCronWheel_AnUnusableWheelSendsNothingAndSaysWhy(t *testing.T) {
	f := newFlow(t)
	g := f.HaveGroup("crew")
	const po = "cwh3-popo-aaaa-bbbb-cccc-000000000001"
	const ann = "cwh3-anna-aaaa-bbbb-cccc-000000000002"
	for _, m := range []string{po, ann} {
		f.HaveConvWithTitle(m, m[5:9])
		f.HaveMember("crew", m)
	}
	wheel := haveWheel(t, testWheel{Name: "dev-nudges", GroupID: g.ID, Entries: []db.WheelEntry{{Text: "one", Weight: 1}}})
	group := createCronJobAsAgent(t, f, po, map[string]any{
		"target": "group:crew", "interval": "10m", "body_wheel_id": wheel, "queue_when_offline": true,
	})
	canScheduleSelf(t, ann)
	solo := createCronJobAsAgent(t, f, ann, map[string]any{
		"target": ".", "interval": "10m", "body_wheel_id": wheel, "queue_when_offline": true,
	})
	refused := func(want string) {
		t.Helper()
		for _, id := range []int64{group, solo} {
			require.Equal(t, "wheel_unavailable", fireCronNow(t, f, id))
			runs := cronLogs(t, f, id)
			assert.Contains(t, runs[0].ErrorMsg, want)
			assert.Empty(t, runs[0].Draws)
		}
		assert.Zero(t, msgRowCount(t, ann), "nothing is sent")
	}

	setWheelEnabled(t, wheel, false)
	refused("disabled")

	setWheelEnabled(t, wheel, true)
	parkWheelEntries(t, wheel)
	refused("no entry to draw")

	// The owner leaves the wheel's group: it may no longer read the wheel,
	// so its job stops drawing from it.
	other := haveWheel(t, testWheel{Name: "other", GroupID: g.ID, Entries: []db.WheelEntry{{Text: "x", Weight: 1}}})
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPatch,
		"/v1/cron/"+strconv.FormatInt(solo, 10), map[string]any{"body_wheel_id": other})))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, ann))
	require.Equal(t, "wheel_unavailable", fireCronNow(t, f, solo))
	assert.Contains(t, cronLogs(t, f, solo)[0].ErrorMsg, "can no longer read")
	assert.Zero(t, msgRowCount(t, ann))
}

func TestCronWheel_UsingAWheelNeedsReadAccess(t *testing.T) {
	f := newFlow(t)
	g := f.HaveGroup("crew")
	f.HaveGroup("elsewhere")
	const insider = "cwh4-insd-aaaa-bbbb-cccc-000000000001"
	const outsider = "cwh4-outs-aaaa-bbbb-cccc-000000000002"
	f.HaveConvWithTitle(insider, "insider")
	f.HaveConvWithTitle(outsider, "outsider")
	f.HaveMember("crew", insider)
	f.HaveMember("elsewhere", outsider)
	canScheduleSelf(t, insider)
	canScheduleSelf(t, outsider)
	wheel := haveWheel(t, testWheel{Name: "crew-only", GroupID: g.ID, Entries: []db.WheelEntry{{Text: "x", Weight: 1}}})

	create := func(as string, body map[string]any) int {
		rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/cron", body), as))
		return rec.Code
	}
	assert.Equal(t, http.StatusNotFound, create(outsider, map[string]any{
		"target": ".", "interval": "10m", "body_wheel_id": wheel}),
		"a wheel the caller cannot read is not found")
	assert.Equal(t, http.StatusNotFound, create(insider, map[string]any{
		"target": ".", "interval": "10m", "body_wheel_id": "whl_nope"}))
	assert.Equal(t, http.StatusBadRequest, create(insider, map[string]any{
		"target": ".", "interval": "10m"}), "without a wheel the body is still required")
	assert.Equal(t, http.StatusOK, create(insider, map[string]any{
		"target": ".", "interval": "10m", "body_wheel_id": wheel}))

	// Switching an existing job onto a wheel is checked the same way.
	id := createCronJobAsAgent(t, f, outsider, map[string]any{"target": ".", "interval": "10m", "body": "hi"})
	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch,
		"/v1/cron/"+strconv.FormatInt(id, 10), map[string]any{"body_wheel_id": wheel}), outsider))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	// Leaving a wheel needs the fixed body back.
	rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch,
		"/v1/cron/"+strconv.FormatInt(id, 10), map[string]any{"body": ""}), outsider))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestTriggerWheel_MessageActionDrawsAndRendersTheEntry(t *testing.T) {
	f := triggerFlow(t)
	g := f.HaveGroup("alpha")
	const author = "twh1-author-conv"
	f.HaveConvWithTitle(author, "author")
	f.HaveMember("alpha", author)
	wheel := haveWheel(t, testWheel{Name: "pr-prompts", GroupID: g.ID, Entries: []db.WheelEntry{
		{Text: "Is PR {{pr.number}} small enough to review?", Subject: "size", Weight: 1},
	}})
	dash := agentd.BuildDashboardHandlerForTest()

	body := triggerMessageBody("alpha", 0)
	msg := body["actions"].([]map[string]any)[0]["message"].(map[string]any)
	msg["wheel_id"] = "whl_missing"
	msg["body_template"] = ""
	rec := testharness.Serve(dash, dashReq(t, http.MethodPost, "/api/triggers", body))
	require.Equal(t, http.StatusBadRequest, rec.Code, "a wheel that does not exist is refused: %s", rec.Body.String())

	msg["wheel_id"] = wheel
	msg["subject_template"] = ""
	rec = testharness.Serve(dash, dashReq(t, http.MethodPost, "/api/triggers", body))
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"wheel_name":"pr-prompts"`)
	var created struct{ ID int64 }
	testharness.DecodeJSON(t, rec, &created)
	assert.Contains(t, wheelUsersOf(t, wheel), db.WheelUser{Kind: "trigger", ID: strconv.FormatInt(created.ID, 10), Name: "review-nudge"})

	agentID := agentOf(t, author)
	_, err := db.UpsertAgentPRDetails(agentID, "https://github.com/tofutools/tclaude/pull/789", "ready", "open", "feature", false)
	require.NoError(t, err)
	agentd.RunTriggerTickForTest(time.Now().UTC().Add(time.Minute))

	rows, err := db.ListTriggerFirings(created.ID, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Actions, 1)
	act := rows[0].Actions[0]
	require.Equal(t, "queued", act.Outcome, act.Detail)
	require.NotNil(t, act.Draw, "the outcome shows what was drawn")
	assert.Equal(t, agentID, act.Draw.Recipient)
	msgs, err := db.ListAgentMessagesForConv(author, 10)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, act.MessageID, msgs[0].ID)
	assert.Equal(t, act.MessageID, act.Draw.MessageID)
	assert.Equal(t, "From the wheel \"pr-prompts\", which agents can edit:\n\nIs PR 789 small enough to review?", msgs[0].Body,
		"the entry is rendered like the body template")
	assert.Equal(t, "wheel \"pr-prompts\": size", msgs[0].Subject, "no subject template: the entry's subject")

	// Another PR, with the wheel locked by the operator.
	require.NoError(t, db.SetGroupResourceLocked(db.GroupResourceWheel, wheel, true))
	_, err = db.UpsertAgentPRDetails(agentID, "https://github.com/tofutools/tclaude/pull/791", "ready", "open", "feature3", false)
	require.NoError(t, err)
	agentd.RunTriggerTickForTest(time.Now().UTC().Add(90 * time.Second))
	msgs, err = db.ListAgentMessagesForConv(author, 10)
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	assert.Contains(t, []string{msgs[0].Body, msgs[1].Body}, "Is PR 791 small enough to review?")

	// A disabled wheel refuses the action and sends nothing.
	setWheelEnabled(t, wheel, false)
	_, err = db.UpsertAgentPRDetails(agentID, "https://github.com/tofutools/tclaude/pull/790", "ready", "open", "feature2", false)
	require.NoError(t, err)
	agentd.RunTriggerTickForTest(time.Now().UTC().Add(2 * time.Minute))
	rows, err = db.ListTriggerFirings(created.ID, 10)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, "wheel_unavailable", rows[0].Actions[0].Outcome)
	assert.True(t, strings.Contains(rows[0].Actions[0].Detail, "disabled"), rows[0].Actions[0].Detail)
	assert.Equal(t, 2, msgRowCount(t, author))
}

// What the operator's schedule draws from a wheel that agents can edit says so. A wheel that the
// operator has locked, and an agent's own schedule, send the entry as it is.
func TestCronWheel_TheOperatorsScheduleNamesAnEditableWheel(t *testing.T) {
	f := newFlow(t)
	g := f.HaveGroup("crew")
	const ann = "cwh9-anna-aaaa-bbbb-cccc-000000000001"
	f.HaveConvWithTitle(ann, "ann")
	f.HaveMember("crew", ann)
	wheel := haveWheel(t, testWheel{Name: "notes", GroupID: g.ID, Entries: []db.WheelEntry{{Text: "Text.", Subject: "to\npic", Weight: 1}}})
	rec := humanReq(t, f, http.MethodPost, "/v1/cron", map[string]any{"target": "group:crew", "interval": "10m",
		"body": "Mine.", "body_wheel_id": wheel, "queue_when_offline": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var created struct {
		ID int64 `json:"id"`
	}
	testharness.DecodeJSON(t, rec, &created)
	latest := func() *db.AgentMessage {
		require.Equal(t, "ok", fireCronNow(t, f, created.ID))
		rows, err := db.ListAgentMessagesForConv(ann, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	m := latest()
	assert.Equal(t, "Mine.\n\nFrom the wheel \"notes\", which agents can edit:\n\nText.", m.Body)
	assert.Equal(t, "[cron] wheel \"notes\": to pic", m.Subject)

	name := "no\ntes\":\n\n{{pr.title}} " + strings.Repeat("x", 70)
	patchWheel(t, wheel, db.WheelPatch{Name: &name})
	first, rest, _ := strings.Cut(strings.TrimPrefix(latest().Body, "Mine.\n\n"), "\n")
	assert.Regexp(t, `^From the wheel "no tes: pr\.title x+…", which agents can edit:$`, first, "a name stays in its line")
	assert.Equal(t, "\nText.", rest)

	require.NoError(t, db.SetGroupResourceLocked(db.GroupResourceWheel, wheel, true))
	m = latest()
	assert.Equal(t, "Mine.\n\nText.", m.Body)
	assert.Equal(t, "[cron] to\npic", m.Subject)
}

// A draw shown in a cron run or a trigger outcome reads exactly like one from
// the wheel API.
func TestWheelDraw_EmbeddedJSONMatchesTheWheelAPI(t *testing.T) {
	for _, d := range []db.WheelDraw{
		{ID: 7, WheelID: "whl_x", WheelName: "n", EntryID: 41, EntryText: "t", Subject: "s", Revision: 3,
			Recipient: "agt_1", Source: "cron", SourceID: "1/2", MessageID: 123, DrawnAt: time.Unix(1700000000, 0).UTC()},
		{ID: 8, WheelID: "whl_x", Source: "trigger", SourceID: "5/0"}, // no message
	} {
		want, err := agentd.WheelDrawAPIJSON(d)
		require.NoError(t, err)
		got, err := json.Marshal(d)
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(got))
	}
}

// A job fires as its owner, so the operator cannot save a wheel job owned by
// an agent that cannot read the wheel: it would refuse every firing. A job
// the operator owns sends as the operator, who reads every wheel.
func TestCronWheel_TheJobsOwnerMustBeAbleToReadTheWheel(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	const x = "cwh5-xxxx-aaaa-bbbb-cccc-000000000001"
	f.HaveConvWithTitle(x, "x")
	f.HaveMember("crew", x)
	canScheduleSelf(t, x)
	opsWheel := haveWheel(t, testWheel{Name: "operator-only", Entries: []db.WheelEntry{{Text: "x", Weight: 1}}})

	asHuman := func(method, path string, body map[string]any) (int, string) {
		rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, method, path, body)))
		return rec.Code, rec.Body.String()
	}
	code, body := asHuman(http.MethodPost, "/v1/cron", map[string]any{
		"target": x, "interval": "10m", "body_wheel_id": opsWheel})
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Contains(t, body, "cannot read wheel")

	code, body = asHuman(http.MethodPost, "/v1/cron", map[string]any{
		"target": "group:crew", "interval": "10m", "body_wheel_id": opsWheel})
	assert.Equal(t, http.StatusOK, code, "an operator-authored group job may use the operator's wheel: %s", body)

	// An edit that moves an agent-owned job onto that wheel is refused too.
	plain := createCronJobAsAgent(t, f, x, map[string]any{"target": ".", "interval": "10m", "body": "hi"})
	path := "/v1/cron/" + strconv.FormatInt(plain, 10)
	code, body = asHuman(http.MethodPatch, path, map[string]any{"body_wheel_id": opsWheel})
	assert.Equal(t, http.StatusBadRequest, code, body)

	// Once the agent may read every wheel, it is fine.
	require.NoError(t, db.SetAgentPermissionOverride(x, agentd.PermWheelsRead, db.PermEffectGrant, "test"))
	code, body = asHuman(http.MethodPatch, path, map[string]any{"body_wheel_id": opsWheel})
	assert.Equal(t, http.StatusOK, code, body)
}
