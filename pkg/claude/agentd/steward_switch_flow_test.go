package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Making a stopped agent current moves the same audited seat without
// pretending it answered a check. Only Resume should launch a process.
func TestStewardSwitch_Offline(t *testing.T) {
	s := newStewardHandoverFlow(t)
	old := s.Summon()
	id := s.AgentID(handoverWorker)
	oldID := s.AgentID(old)
	preview := func(offline bool) map[string]any {
		t.Helper()
		url := "/api/steward/handover?agent=" + id
		if offline {
			url += "&offline=true"
		}
		rec := testharness.Serve(s.Dash, testharness.JSONRequest(t, http.MethodGet, url, nil))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var info map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &info))
		return info
	}
	confirm := func(info map[string]any, offline, ack bool, want int) string {
		t.Helper()
		rec := s.Post("/api/steward/switch", map[string]any{"agent": id, "review_token": info["review_token"], "offline": offline, "accept_extra": ack, "note": "Review the queue after you resume."})
		require.Equal(t, want, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	pane := rowForStewardTest(t, handoverWorker)
	s.F.MarkOffline(pane)
	require.NotEmpty(t, preview(true)["blocked_reason"], "an unsaved local agent cannot skip the check")
	saved := s.Post("/api/steward/alternatives", map[string]string{"agent_id": id})
	require.Equal(t, 201, saved.Code, saved.Body.String())
	ordinary := preview(false)
	require.NotEmpty(t, ordinary["blocked_reason"])
	confirm(ordinary, false, true, 409)
	confirm(ordinary, true, true, 409)
	first := preview(true)
	require.Empty(t, first["blocked_reason"], first)
	require.Equal(t, true, first["offline"])
	require.Equal(t, false, first["online"])
	confirm(first, false, true, 409)
	s.F.World.Tmux.MarkAlive(pane)
	online := preview(true)
	require.NotEmpty(t, online["blocked_reason"])
	confirm(online, true, true, 409)
	require.Contains(t, confirm(first, true, true, 409), "stale_review")
	s.F.MarkOffline(pane)
	// Now reproduce the operator's roster with both the seat and the candidate stopped.
	s.F.MarkOffline(rowForStewardTest(t, old))
	first = preview(true)
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermAgentRename, db.PermEffectGrant, "operator"))
	require.Contains(t, confirm(first, true, true, 409), "stale_review")
	fresh := preview(true)
	require.Contains(t, confirm(fresh, true, false, 409), "extra_access")
	require.Equal(t, s.AgentID(old), activeOf(s.Roster()))
	result := confirm(fresh, true, true, 200)
	require.Contains(t, result, `"offline":true`)
	require.Contains(t, result, `"brief_sent":true`)
	require.Contains(t, result, `"note_sent":true`)
	require.Equal(t, id, activeOf(s.Roster()))
	require.Equal(t, "standby", s.Roster()[oldID])
	for _, entry := range s.RosterRows() {
		require.False(t, entry.Online)
	}
	require.Equal(t, oldID, s.AgentID(old))
	require.Equal(t, id, s.AgentID(handoverWorker))
	require.NotEmpty(t, stewardOverride(t, handoverWorker, agentd.PermFleetRead))
	require.Empty(t, stewardOverride(t, old, agentd.PermFleetRead))
	confirm(fresh, true, true, 409)
}

func TestStewardSwitch_Confirmation(t *testing.T) {
	t.Run("review and cleanup", func(t *testing.T) { exerciseSwitch(t, false) })
	t.Run("note failure after commit", func(t *testing.T) { exerciseSwitch(t, true) })
}

func exerciseSwitch(t *testing.T, failNote bool) {
	s := newStewardHandoverFlow(t)
	checkReady := func(conv string) {
		id := s.AgentID(conv)
		body := map[string]any{"agent_id": id}
		saved := s.Post("/api/steward/alternatives", body)
		require.Equal(t, 201, saved.Code, saved.Body.String())
		w := s.Post("/api/steward/check", body)
		require.Equal(t, 200, w.Code, w.Body.String())
		msgs, err := db.ListAgentMessagesForConv(conv, 1)
		require.NoError(t, err)
		require.NotEmpty(t, msgs)
		msg := msgs[0]
		_, reply, ok := strings.Cut(msg.Body, "exact text: ")
		require.True(t, ok)
		req := testharness.JSONRequest(t, http.MethodPost, fmt.Sprintf("/v1/messages/%d/reply", msg.ID), map[string]string{"body": reply})
		require.Equal(t, 200, testharness.Serve(s.F.Mux, agentd.AsAgentPeer(req, conv)).Code)
	}
	view := func(conv string) map[string]any {
		t.Helper()
		rec := testharness.Serve(s.Dash, testharness.JSONRequest(t, http.MethodGet, "/api/steward/handover?agent="+s.AgentID(conv), nil))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	token := func(conv string) map[string]any {
		info := view(conv)
		return map[string]any{"agent": s.AgentID(conv), "review_token": info["review_token"], "accept_extra": true}
	}
	send := func(body map[string]any, status int) string {
		t.Helper()
		rec := s.Post("/api/steward/switch", body)
		require.Equal(t, status, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	job := func(name, ownerConv string, enabled bool) int64 {
		group, err := db.GetAgentGroupByName("team")
		require.NoError(t, err)
		id, err := db.InsertAgentCronJob(&db.AgentCronJob{
			Name: name, OwnerConv: ownerConv, TargetKind: db.CronTargetGroup, GroupID: group.ID,
			IntervalSeconds: 600, Body: "check in", ActionKind: db.CronActionMessage, Enabled: enabled,
		})
		require.NoError(t, err)
		return id
	}

	if failNote {
		s.Summon()
		s.MustHandover(handoverWorker, "keep")
		id := job("returning", handoverWorker, true)
		s.MustHandover(handoverOther, "roster")
		checkReady(handoverWorker)
		input := token(handoverWorker)
		input["note"] = "simulate failed note"
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`CREATE TRIGGER reject_note BEFORE INSERT ON agent_messages WHEN NEW.body='simulate failed note' BEGIN SELECT RAISE(ABORT,'delivery failed'); END`)
		require.NoError(t, err)
		result := send(input, 200)
		require.Contains(t, result, `"brief_sent":true`)
		require.Contains(t, result, `"note_sent":false`)
		require.Contains(t, result, "handoff note")
		require.Equal(t, s.AgentID(handoverWorker), activeOf(s.Roster()))
		row, err := db.GetAgentCronJob(id)
		require.NoError(t, err)
		require.True(t, row.Enabled)
		send(input, 409)
		return
	}
	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Steward.Name = "concierge"
	require.NoError(t, config.Save(cfg))
	previous := s.Summon()
	group, err := db.GetAgentGroupByName("steward")
	require.NoError(t, err)
	original, err := db.FindMemberInGroup(group.ID, previous)
	require.NoError(t, err)
	require.NotNil(t, original)
	refused := token(handoverWorker)
	send(refused, 409)
	checkReady(handoverWorker)
	send(refused, 409)
	input := token(handoverWorker)
	require.NoError(t, db.SetAgentPermissionOverride(handoverWorker, agentd.PermAgentRename, db.PermEffectGrant, "dashboard"))
	send(input, 409)
	input = token(handoverWorker)
	input["accept_extra"] = false
	send(input, 409)
	input["accept_extra"] = true
	input["note"] = strings.Repeat("x", 801)
	send(input, 400)
	delete(input, "note")
	require.Equal(t, s.AgentID(previous), activeOf(s.Roster()))
	running := job("running", previous, true)
	manual := job("manual", previous, false)
	send(input, 409)
	input = token(handoverWorker)
	require.Contains(t, fmt.Sprint(view(handoverWorker)["jobs"]), "running")
	require.NotContains(t, fmt.Sprint(view(handoverWorker)["jobs"]), "manual")
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec("UPDATE agent_cron_jobs SET body=? WHERE id=?", "different action", running)
	require.NoError(t, err)
	send(input, 409)
	input = token(handoverWorker)
	_, err = d.Exec(`CREATE TRIGGER reject_pause BEFORE UPDATE ON agent_cron_jobs BEGIN SELECT RAISE(ABORT,'pause failed'); END`)
	require.NoError(t, err)
	send(input, 500)
	require.Equal(t, s.AgentID(previous), activeOf(s.Roster()))
	require.Empty(t, stewardOverride(t, handoverWorker, agentd.PermFleetRead))
	_, err = d.Exec("DROP TRIGGER reject_pause")
	require.NoError(t, err)
	input["note"] = "Only the approved handoff text."
	body := send(input, 200)
	require.Contains(t, body, `"note_sent":true`)
	require.Contains(t, body, `"brief_sent":true`)
	require.Equal(t, s.AgentID(handoverWorker), activeOf(s.Roster()))
	require.Equal(t, "standby", s.Roster()[s.AgentID(previous)])
	send(input, 409)
	rows, err := db.ListAgentMessagesForConv(handoverWorker, 30)
	require.NoError(t, err)
	n := 0
	for _, row := range rows {
		if row.Body == input["note"] {
			n++
		}
	}
	require.Equal(t, 1, n)

	row, err := db.GetAgentCronJob(running)
	require.NoError(t, err)
	require.Equal(t, db.CronDisabledReasonStewardStandby, row.DisabledReason)
	row, err = db.GetAgentCronJob(manual)
	require.NoError(t, err)
	require.NotEqual(t, db.CronDisabledReasonStewardStandby, row.DisabledReason)

	// Reproduce a legacy handover that moved the seat but left membership.
	require.NoError(t, db.AddAgentGroupMember(original))
	require.NoError(t, db.OfferStewardPermissions(s.AgentID(previous), db.StewardRecordOpened))
	cleanup := map[string]any{"active_agent": s.AgentID(handoverWorker), "agent": s.AgentID(previous),
		"review_token": view(handoverWorker)["review_token"]}
	rec := s.Post("/api/steward/switch/cleanup", cleanup)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Equal(t, s.AgentID(handoverWorker), activeOf(s.Roster()))
	require.Empty(t, view(handoverWorker)["retained_access"])
	require.Equal(t, 409, s.Post("/api/steward/switch/cleanup", cleanup).Code)

	// Go from the first replacement to a third agent, then back to the
	// original. Both addresses must follow the seat even with all three live.
	agents := []string{previous, handoverWorker, handoverOther}
	for i, current := range []string{handoverWorker, handoverOther, previous} {
		if i > 0 {
			checkReady(current)
			send(token(current), http.StatusOK)
			require.Len(t, s.Roster(), 3)
		}
		require.Equal(t, s.AgentID(current), activeOf(s.Roster()))
		for _, address := range []string{"steward", "concierge"} {
			body := fmt.Sprintf("delivery %d via %s", i, address)
			rec := s.Post("/api/operator-message", map[string]string{"to": address, "body": body})
			require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
			var recipients []string
			for _, conv := range agents {
				rows, err := db.ListAgentMessagesForConv(conv, 1)
				require.NoError(t, err)
				if len(rows) > 0 && rows[0].Body == body {
					recipients = append(recipients, conv)
				}
			}
			require.Equal(t, []string{current}, recipients, body)
		}
	}
}

func TestStewardSwitch_RunningRosterAssignment(t *testing.T) {
	s := newStewardHandoverFlow(t)
	previous := s.Summon()
	id := s.AgentID(handoverWorker)
	preview := func() map[string]any {
		t.Helper()
		rec := testharness.Serve(s.Dash, testharness.JSONRequest(t, http.MethodGet, "/api/steward/handover?agent="+id+"&manual=true", nil))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var info map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &info))
		return info
	}
	require.NotEmpty(t, preview()["blocked_reason"])
	rec := s.Post("/api/steward/alternatives", map[string]string{"agent_id": id})
	require.Equal(t, 201, rec.Code, rec.Body.String())
	review := preview()
	require.Empty(t, review["blocked_reason"])
	require.Equal(t, true, review["manual"])
	require.Equal(t, true, review["online"])
	require.Equal(t, "unchecked", review["readiness"])
	body := map[string]any{"agent": id, "review_token": review["review_token"], "accept_extra": true}
	require.Equal(t, 409, s.Post("/api/steward/switch", body).Code)
	body["manual"] = true
	body["offline"] = true
	require.Equal(t, 400, s.Post("/api/steward/switch", body).Code)
	delete(body, "offline")
	pane := rowForStewardTest(t, handoverWorker)
	s.F.MarkOffline(pane)
	require.Equal(t, 409, s.Post("/api/steward/switch", body).Code)
	require.Equal(t, s.AgentID(previous), activeOf(s.Roster()))
	s.F.World.Tmux.MarkAlive(pane)
	row, err := db.FindSessionByConvID(handoverWorker)
	require.NoError(t, err)
	require.NotNil(t, row)
	row.CreatedAt = row.CreatedAt.Add(time.Minute)
	require.NoError(t, db.SaveSession(row))
	require.Equal(t, 409, s.Post("/api/steward/switch", body).Code)
	body["review_token"] = preview()["review_token"]
	rec = s.Post("/api/steward/switch", body)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Equal(t, id, activeOf(s.Roster()))
	require.Equal(t, pane, rowForStewardTest(t, handoverWorker))
	require.Equal(t, 409, s.Post("/api/steward/switch", body).Code)
}
