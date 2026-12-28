package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// machineSetups are the four things that go on by themselves, by id.
type machineSetups struct {
	job, trigger, order int64
	run                 string
}

// createSetups makes one of each through call: the linked machine's, or this operator's.
func createSetups(t *testing.T, h *peerProcessHarness, name string, call func(method, path string, body any) (int, string)) machineSetups {
	t.Helper()
	create := func(path string, body map[string]any) map[string]any {
		t.Helper()
		code, out := call(http.MethodPost, path, body)
		require.Contains(t, []int{http.StatusOK, http.StatusCreated}, code, "%s: %s", path, out)
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &m), out)
		return m
	}
	var s machineSetups
	create("/v1/cron", map[string]any{"name": name + "-job", "target": "group:crew", "interval": "1h", "body": "standup"})
	trigger := triggerMessageBody("crew", 0)
	trigger["name"] = name + " trigger"
	create("/api/triggers", trigger)
	order := standingOrderBody("group:crew", 0)
	order["name"] = name + "-order"
	create("/api/standing-orders", order)
	s.run = "run_" + name
	create("/v1/process/runs", map[string]any{"id": s.run, "templateId": "gate", "group": "crew", "authorizeProgramProfiles": []string{}})

	jobs, err := db.ListAgentCronJobs()
	require.NoError(t, err)
	for _, j := range jobs {
		if j.Name == name+"-job" {
			s.job = j.ID
		}
	}
	rules, err := db.ListTriggerRules()
	require.NoError(t, err)
	for _, r := range rules {
		if r.Name == name+" trigger" {
			s.trigger = r.ID
		}
	}
	orders, err := db.ListStandingOrders()
	require.NoError(t, err)
	for _, o := range orders {
		if o.Name == name+"-order" {
			s.order = o.ID
		}
	}
	require.NotZero(t, s.job)
	require.NotZero(t, s.trigger)
	require.NotZero(t, s.order)
	return s
}

// onHere is this node's operator at the dashboard and the CLI.
func onHere(t *testing.T, h *peerProcessHarness) func(method, path string, body any) (int, string) {
	dash := agentd.BuildDashboardHandlerForTest()
	return func(method, path string, body any) (int, string) {
		t.Helper()
		if strings.HasPrefix(path, "/api/") {
			rec := testharness.Serve(dash, dashReq(t, method, path, body))
			return rec.Code, rec.Body.String()
		}
		rec := fedHuman(t, h.F, method, path, body)
		return rec.Code, rec.Body.String()
	}
}

// goesOn says which of the four go on.
func goesOn(t *testing.T, s machineSetups) [4]bool {
	t.Helper()
	job, err := db.GetAgentCronJob(s.job)
	require.NoError(t, err)
	rule, err := db.GetTriggerRule(s.trigger)
	require.NoError(t, err)
	order, err := db.GetStandingOrder(s.order)
	require.NoError(t, err)
	run, err := db.GetProcessRun(s.run)
	require.NoError(t, err)
	return [4]bool{job.Enabled, rule.Enabled, order.Enabled, !run.Scope.Paused()}
}

var (
	allRunning = [4]bool{true, true, true, true}
	allPaused  = [4]bool{}
)

// newMachineSetups has a fully trusted machine set up one of each, and the operator here too.
func newMachineSetups(t *testing.T) (h *peerProcessHarness, theirs, own machineSetups) {
	t.Helper()
	h = newPeerProcessHarness(t)
	setFedTrustLevel(t, h.FedHarness, db.FederationTrustUnrestricted)
	theirs, own = createSetups(t, h, "theirs", h.Call), createSetups(t, h, "own", onHere(t, h))
	require.Equal(t, allRunning, goesOn(t, theirs))
	require.Equal(t, allRunning, goesOn(t, own))
	return h, theirs, own
}

func pausedNotices(t *testing.T) []*db.HumanMessage {
	t.Helper()
	all, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, 100)
	require.NoError(t, err)
	var out []*db.HumanMessage
	for _, m := range all {
		if strings.HasPrefix(m.Subject, "Paused: what ") {
			out = append(out, m)
		}
	}
	return out
}

func untrustBob(t *testing.T, h *peerProcessHarness, preview bool) *struct {
	Stops struct {
		Items []db.PeerSetup `json:"items"`
		Older bool           `json:"older"`
	} `json:"stops"`
	Stopped []db.PeerSetup `json:"stopped"`
} {
	t.Helper()
	out := &struct {
		Stops struct {
			Items []db.PeerSetup `json:"items"`
			Older bool           `json:"older"`
		} `json:"stops"`
		Stopped []db.PeerSetup `json:"stopped"`
	}{}
	rec := fedHuman(t, h.F, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": "bob", "preview": preview})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	testharness.DecodeJSON(t, rec, out)
	return out
}

// Scenario: a fully trusted machine set up a schedule, a trigger, a standing order and a run here.
// However the trust in it is lowered or ends, those are paused in the same step and listed in
// Messages; what the operator here made goes on.
func TestPeerSetups_StopWithTheTrust(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, h *peerProcessHarness){
		"restricted": func(t *testing.T, h *peerProcessHarness) {
			setFedTrustLevel(t, h.FedHarness, db.FederationTrustRestricted)
		},
		"untrusted": func(t *testing.T, h *peerProcessHarness) {
			require.Len(t, untrustBob(t, h, false).Stopped, 4)
		},
		"key revoked": func(t *testing.T, h *peerProcessHarness) {
			body := map[string]any{"old": h.Peer.Id.ID()}
			rec := fedHuman(t, h.F, http.MethodPost, "/v1/federation/identity/revoke", body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "theirs trigger", "the preview lists it")
			body["apply"] = true
			rec = fedHuman(t, h.F, http.MethodPost, "/v1/federation/identity/revoke", body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, theirs, own := newMachineSetups(t)
			end(t, h)
			assert.Equal(t, allPaused, goesOn(t, theirs))
			assert.Equal(t, allRunning, goesOn(t, own))
			told := pausedNotices(t)
			require.Len(t, told, 1)
			assert.Equal(t, "Paused: what bob set up here", told[0].Subject)
			for _, s := range []string{`"theirs-job"`, `"theirs trigger"`, `"theirs-order"`, "run_theirs"} {
				assert.Contains(t, told[0].Body, s)
			}
			assert.NotContains(t, told[0].Body, "own")
			assert.NotContains(t, told[0].Body, "before tclaude kept this", "nothing is from before")
		})
	}
}

// Scenario: before the operator untrusts or restricts a machine, the preview lists what stops and
// changes nothing.
func TestPeerSetups_ThePreviewListsAndChangesNothing(t *testing.T) {
	h, theirs, _ := newMachineSetups(t)
	seen := untrustBob(t, h, true)
	assert.Len(t, seen.Stops.Items, 4)
	assert.False(t, seen.Stops.Older)
	rec := fedHuman(t, h.F, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": "bob", "level": "restricted", "preview": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "theirs-order")
	assert.Equal(t, allRunning, goesOn(t, theirs))
	assert.Empty(t, pausedNotices(t))
}

// Scenario: Automations and the run lists say which machine set something up here, and once the
// trust in it was lowered, that it is paused for that. What the operator made has neither.
func TestPeerSetups_TheListsSayWhoseItIs(t *testing.T) {
	h, theirs, own := newMachineSetups(t)
	here := onHere(t, h)
	list := func(path string) string {
		code, out := here(http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, code, out)
		return out
	}
	const made = `"name":"bob","act":"made"`
	for path, n := range map[string]int{"/v1/cron": 1, "/api/triggers": 1, "/api/jobs": 2, "/v1/process/runs/" + theirs.run: 1, "/v1/process/runs/" + own.run: 0} {
		out := list(path)
		assert.Equal(t, n, strings.Count(out, made), "%s: %s", path, out)
		assert.NotContains(t, out, "trust-ended", path)
	}
	setFedTrustLevel(t, h.FedHarness, db.FederationTrustRestricted)
	for path, reason := range map[string]string{"/v1/cron": `"disabled_reason":"trust-ended"`, "/api/triggers": `"disabled_reason":"trust-ended"`,
		"/api/jobs": `"disabled_reason":"trust-ended"`, "/v1/process/runs/" + theirs.run: `"by":"system:trust-ended"`} {
		out := list(path)
		assert.Contains(t, out, made, path)
		assert.Contains(t, out, reason, path)
	}
	assert.Contains(t, list("/v1/process/runs"), made)
	h.Grant(t, agentd.PermProcessRunsRead, "")
	code, out := h.Call(http.MethodGet, "/v1/process/runs", nil)
	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, theirs.run)
	assert.NotContains(t, out, "madeBy", "a restricted machine isn't told who set a run up here")
}

// Scenario: trusting the machine again switches nothing on. An agent can't switch on what was
// paused with the trust; the operator can, and then it is the operator's own: the next end of the
// trust leaves it alone. What the trusted machine switches on is its own again.
func TestPeerSetups_TheOperatorPicksWhatGoesOn(t *testing.T) {
	h, theirs, _ := newMachineSetups(t)
	setFedTrustLevel(t, h.FedHarness, db.FederationTrustRestricted)
	setFedTrustLevel(t, h.FedHarness, db.FederationTrustUnrestricted)
	require.Equal(t, allPaused, goesOn(t, theirs), "trusting it again switches nothing on")

	require.ErrorIs(t, db.SetAgentCronJobEnabledBy(theirs.job, true, db.ChangeBy{}), db.ErrTrustPause)
	here := onHere(t, h)
	code, out := here(http.MethodPost, fmt.Sprintf("/v1/cron/%d/enable", theirs.job), map[string]any{})
	require.Equal(t, http.StatusNoContent, code, out)
	code, out = here(http.MethodPost, "/v1/process/runs/"+theirs.run+"/resume", map[string]any{})
	require.Equal(t, http.StatusAccepted, code, out)
	rule, err := db.GetTriggerRule(theirs.trigger)
	require.NoError(t, err)
	code, out = h.Call(http.MethodPost, fmt.Sprintf("/api/triggers/%d/enable?row_version=%d", theirs.trigger, rule.RowVersion), nil)
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, [4]bool{true, true, false, true}, goesOn(t, theirs))

	stopped := untrustBob(t, h, false).Stopped
	require.Len(t, stopped, 1)
	assert.Equal(t, db.PeerSetupTrigger, stopped[0].Kind)
	assert.Equal(t, [4]bool{true, false, false, true}, goesOn(t, theirs))
}

// Scenario: the machine changes what the operator's schedule sends, and switches on a trigger that
// the operator had off. Both stop with the trust, and the list says that they were only changed.
// A new time alone leaves the schedule the operator's.
func TestPeerSetups_WhatTheMachineChanged(t *testing.T) {
	h, _, own := newMachineSetups(t)
	here := onHere(t, h)
	path := fmt.Sprintf("/v1/cron/%d", own.job)
	code, out := h.Call(http.MethodPatch, path, map[string]any{"interval": "2h"})
	require.Equal(t, http.StatusOK, code, out)
	job, err := db.GetAgentCronJob(own.job)
	require.NoError(t, err)
	assert.Empty(t, job.MadeBy, "a new time only")

	code, out = h.Call(http.MethodPatch, path, map[string]any{"body": "something else"})
	require.Equal(t, http.StatusOK, code, out)
	toggle := func(call func(string, string, any) (int, string), action string) {
		t.Helper()
		rule, err := db.GetTriggerRule(own.trigger)
		require.NoError(t, err)
		code, out := call(http.MethodPost, fmt.Sprintf("/api/triggers/%d/%s?row_version=%d", own.trigger, action, rule.RowVersion), nil)
		require.Equal(t, http.StatusOK, code, out)
	}
	toggle(here, "disable")
	toggle(h.Call, "enable")

	untrustBob(t, h, false)
	assert.Equal(t, [4]bool{false, false, true, true}, goesOn(t, own))
	body := pausedNotices(t)[0].Body
	assert.Contains(t, body, `"own-job", changed by bob`)
	assert.Contains(t, body, `"own trigger", switched on by bob`)
}

// Scenario: the trust ends between the machine's request and the moment it is stored: nothing new
// is set up.
func TestPeerSetups_NothingIsSetUpAfterTheTrustEnded(t *testing.T) {
	h := newPeerProcessHarness(t)
	setFedTrustLevel(t, h.FedHarness, db.FederationTrustUnrestricted)
	late := db.ChangeBy{Peer: h.Peer.Id.ID(), Full: true}
	setFedTrustLevel(t, h.FedHarness, db.FederationTrustRestricted)
	_, err := db.InsertAgentCronJob(&db.AgentCronJob{Name: "late", By: late, TargetKind: db.CronTargetGroup, GroupID: h.Group.ID,
		IntervalSeconds: 3600, Body: "x", Enabled: true})
	require.ErrorIs(t, err, db.ErrPeerTrustEnded)
}

// Scenario: a spawn of the machine waits for a free place. It ends in the same step as the trust,
// on lowering too, and is listed as not started.
func TestPeerSetups_AWaitingSpawnEndsWithTheTrust(t *testing.T) {
	fh := newFedHarness(t)
	trustedMachineQueues(t, fh)
	setFedTrustLevel(t, fh, db.FederationTrustRestricted)
	e := queueOutcome(t)
	assert.Equal(t, db.SpawnQueueFailed, e.State, "at once")
	assert.Equal(t, db.SpawnQueuePeerRestricted, e.Reason)
	told := pausedNotices(t)
	require.Len(t, told, 1)
	assert.Contains(t, told[0].Body, "not started:\n- \"waiter\"")
}

// Scenario: the machine deploys a template whose second wave waits for the first. The trust ends
// before that: the first agent stays, the later one never starts, and access that the machine
// handed out names it.
func TestPeerSetups_LaterWavesDontStart(t *testing.T) {
	fh := newFedHarness(t)
	setFedTrustLevel(t, fh, db.FederationTrustUnrestricted)
	require.Equal(t, http.StatusCreated, humanReq(t, fh.F, http.MethodPost, "/v1/templates", map[string]any{
		"name": "staged",
		"agents": []templateAgentSpec{
			{Name: "lead", Role: "lead", IsOwner: true, Wave: 0},
			{Name: "dev", Role: "dev", Wave: 1},
		},
	}).Code)
	rec := testharness.Serve(agentd.PeerViewHandler(fh.Peer.Id.ID()), testharness.JSONRequest(t, http.MethodPost,
		"/api/templates/staged/instantiate", map[string]any{"group_name": "raid", "mission": "m"}))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	agentd.WaitForBackgroundForTest()
	lead := memberByRole(t, "raid", "lead")
	require.NotEmpty(t, lead)
	g, err := db.GetAgentGroupByName("raid")
	require.NoError(t, err)
	owners, err := db.ListAgentGroupOwners(g.ID)
	require.NoError(t, err)
	require.Len(t, owners, 1)
	assert.Equal(t, "peer:"+fh.Peer.Id.ID(), owners[0].GrantedBy)

	setFedTrustLevel(t, fh, db.FederationTrustRestricted)
	settleWaveMember(t, fh.F, lead)
	assert.Empty(t, memberByRole(t, "raid", "dev"))
	assert.Equal(t, 1, memberCount(t, "raid"))
	c, err := db.GetWaveChoreography(g.ID)
	require.NoError(t, err)
	assert.Nil(t, c)
	told := pausedNotices(t)
	require.Len(t, told, 1)
	assert.Contains(t, told[0].Body, `"raid"`)
}

// Scenario: the group was paused before the trust ended: its schedules and standing orders are off
// with it, and the operator had paused the run. All of the machine's is listed all the same, and
// resuming the group brings back only what the operator here made.
func TestPeerSetups_ResumingAGroupBringsNothingBack(t *testing.T) {
	h, theirs, own := newMachineSetups(t)
	_, err := db.DisableGroupTargetCronJobsForRetire(h.Group.ID)
	require.NoError(t, err)
	_, err = db.DisableGroupTargetStandingOrdersForRetire(h.Group.ID)
	require.NoError(t, err)
	_, _, err = db.SetProcessRunPaused(theirs.run, true, "human:operator", db.ChangeBy{Operator: true})
	require.NoError(t, err)
	require.Equal(t, [4]bool{false, true, false, false}, goesOn(t, theirs))

	setFedTrustLevel(t, h.FedHarness, db.FederationTrustRestricted)
	told := pausedNotices(t)
	require.Len(t, told, 1)
	assert.Contains(t, told[0].Body, `"theirs-job" (off already)`)
	assert.Contains(t, told[0].Body, `"theirs-order" (off already)`)
	assert.Contains(t, told[0].Body, `(run_theirs) (off already)`)

	code, out := onHere(t, h)(http.MethodPost, "/v1/groups/crew/resume", map[string]any{})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, allRunning, goesOn(t, own), "the group's own come back")
	assert.Equal(t, allPaused, goesOn(t, theirs))
	job, err := db.GetAgentCronJob(theirs.job)
	require.NoError(t, err)
	assert.Equal(t, db.DisabledReasonTrustEnded, job.DisabledReason)
	order, err := db.GetStandingOrder(theirs.order)
	require.NoError(t, err)
	assert.Equal(t, db.DisabledReasonTrustEnded, order.DisabledReason)
	_, _, err = db.SetProcessRunPaused(theirs.run, false, "agent:someone", db.ChangeBy{})
	assert.ErrorIs(t, err, db.ErrTrustPause)
	assert.Empty(t, untrustBob(t, h, true).Stops.Items, "listed once")
}
