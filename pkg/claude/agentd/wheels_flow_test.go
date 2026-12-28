package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// firstPick always draws the first candidate, so draws are deterministic.
type firstPick struct{}

func (firstPick) IntN(int) int { return 0 }

type wheelOut struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
	Enabled  bool   `json:"enabled"`
	Locked   bool   `json:"locked"`
	Owner    *struct {
		Agent string `json:"agent"`
	} `json:"owner"`
	Group *struct {
		Name string `json:"name"`
	} `json:"group"`
	Entries []struct {
		ID      int64  `json:"id"`
		Text    string `json:"text"`
		Subject string `json:"subject"`
		Weight  int    `json:"weight"`
	} `json:"entries"`
	UsedBy []db.WheelUser `json:"used_by"`
}

type wheelHarness struct {
	t   *testing.T
	f   *testharness.Flow
	ids map[string]string // conv -> agent id
}

func (h *wheelHarness) operator(method, path string, body any) *httptest.ResponseRecorder {
	return testharness.Serve(agentd.BuildDashboardHandlerForTest(), drawingBoardDashReq(h.t, method, path, body))
}

func (h *wheelHarness) agent(conv, method, path string, body any) *httptest.ResponseRecorder {
	return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(h.t, method, path, body), conv))
}

func decodeWheel(t *testing.T, rec *httptest.ResponseRecorder, status int) wheelOut {
	t.Helper()
	require.Equal(t, status, rec.Code, "body=%s", rec.Body.String())
	var w wheelOut
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &w))
	return w
}

func drawnTexts(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var out struct {
		Draws []struct {
			Text  string `json:"text"`
			Entry *struct {
				Text string `json:"text"`
			} `json:"entry"`
		} `json:"draws"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	texts := []string{}
	for _, d := range out.Draws {
		if d.Entry != nil {
			texts = append(texts, d.Entry.Text)
		} else {
			texts = append(texts, d.Text)
		}
	}
	return texts
}

func newWheelHarness(t *testing.T, convs ...string) *wheelHarness {
	f := newFlow(t)
	agentd.SetWheelRandForTest(t, firstPick{})
	h := &wheelHarness{t: t, f: f, ids: map[string]string{}}
	for _, conv := range convs {
		f.HaveConvWithTitle(conv, conv)
		id, _, err := db.EnsureAgentForConv(conv, "test")
		require.NoError(t, err)
		h.ids[conv] = id
	}
	return h
}

// An agent keeps a wheel of its own as a memory: it creates it, appends to
// it and draws from it with no grant, and nobody else reads it.
func TestWheels_AgentKeepsItsOwnWheelAsMemory(t *testing.T) {
	const keeper, other = "wheel-keeper-1111", "wheel-other-2222"
	h := newWheelHarness(t, keeper, other)

	w := decodeWheel(t, h.agent(keeper, http.MethodPost, "/v1/wheels", map[string]any{
		"name": "lessons", "mode": "bag", "entries": []any{map[string]any{"text": "a", "weight": 10}, map[string]any{"text": "b", "weight": 10}},
	}), http.StatusCreated)
	require.NotNil(t, w.Owner)
	assert.Equal(t, h.ids[keeper], w.Owner.Agent, "an agent's wheel is its own")

	assert.Equal(t, []string{"a"}, drawnTexts(t, h.agent(keeper, http.MethodPost, "/v1/wheels/"+w.ID+"/draw", nil)))
	// A dry run shows what comes next and moves nothing on.
	assert.Equal(t, []string{"b", "a", "b"}, drawnTexts(t, h.agent(keeper, http.MethodPost, "/v1/wheels/"+w.ID+"/draw", map[string]any{"n": 3, "dry_run": true})))

	// An append joins the running round instead of dealing a new bag.
	long := "## Lesson\n\nline one\nline two\n"
	rec := h.agent(keeper, http.MethodPost, "/v1/wheels/"+w.ID+"/entries", map[string]any{"text": long, "subject": "multi-line", "weight": 10})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"b", long, "a"}, drawnTexts(t, h.agent(keeper, http.MethodPost, "/v1/wheels/"+w.ID+"/draw", map[string]any{"n": 3})),
		"the round goes on with b, then the appended entry, kept as written; then a new round")

	// The draw log keeps what was drawn, subject included.
	rec = h.agent(keeper, http.MethodGet, "/v1/wheels/"+w.ID+"/draws", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var log struct {
		Draws []struct {
			EntrySubject string `json:"entry_subject"`
			Source       string `json:"source"`
			Recipient    string `json:"recipient"`
		} `json:"draws"`
	}
	testharness.DecodeJSON(t, rec, &log)
	require.Len(t, log.Draws, 4)
	assert.Equal(t, "multi-line", log.Draws[1].EntrySubject)
	assert.Equal(t, "manual", log.Draws[0].Source)
	assert.Equal(t, h.ids[keeper], log.Draws[0].Recipient)

	// Another agent neither reads nor lists it.
	rec = h.agent(other, http.MethodGet, "/v1/wheels/"+w.ID, nil)
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), agentd.PermWheelsRead)
	rec = h.agent(other, http.MethodGet, "/v1/wheels", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"wheels":[]}`, rec.Body.String())
	stored, err := db.GetWheel(w.ID)
	require.NoError(t, err)
	assert.True(t, agentd.CanAgentReadWheel(h.ids[keeper], stored), "the owner reads it at fire time")
	assert.False(t, agentd.CanAgentReadWheel(h.ids[other], stored))
	rec = h.agent(keeper, http.MethodPost, "/v1/wheels/"+w.ID+"/draw", map[string]any{"recipient": "not-an-agent"})
	assert.Equal(t, http.StatusBadRequest, rec.Code, "a recipient is an agent id: %s", rec.Body.String())

	// wheels.read reaches it; drawing for its owner still needs write.
	require.NoError(t, db.GrantAgentPermission(other, agentd.PermWheelsRead, "test"))
	assert.True(t, agentd.CanAgentReadWheel(h.ids[other], stored))
	decodeWheel(t, h.agent(other, http.MethodGet, "/v1/wheels/"+w.ID, nil), http.StatusOK)
	rec = h.agent(other, http.MethodPost, "/v1/wheels/"+w.ID+"/draw", map[string]any{"recipient": h.ids[keeper]})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// Retiring the keeper takes its wheels.
	rec = testharness.Serve(h.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/agent/"+keeper+"/retire?shutdown=0&delete_worktree=0", nil)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, h.operator(http.MethodGet, "/api/wheels/"+w.ID, nil).Code)
}

// A wheel linked to a group is its members' to read, draw from and append
// to; an operator lock refuses their changes (the owner's too) but not
// draws; edits are compare-and-set; a wheel in use is not deleted.
func TestWheels_GroupWheelLockCASAndInUse(t *testing.T) {
	const member, outsider = "wheel-member-3333", "wheel-outsider-4444"
	h := newWheelHarness(t, member, outsider)
	h.f.HaveGroup("design")
	h.f.HaveMember("design", member)

	w := decodeWheel(t, h.operator(http.MethodPost, "/api/wheels", map[string]any{
		"name": "standup", "group": "design", "entries": []any{map[string]any{"text": "one"}, map[string]any{"text": "two"}},
	}), http.StatusCreated)
	assert.Nil(t, w.Owner, "the operator's wheel has no owner agent")
	require.NotNil(t, w.Group)

	decodeWheel(t, h.agent(member, http.MethodGet, "/v1/wheels/"+w.ID, nil), http.StatusOK)
	assert.Equal(t, []string{"one"}, drawnTexts(t, h.agent(member, http.MethodPost, "/v1/wheels/"+w.ID+"/draw", nil)))
	rec := h.agent(outsider, http.MethodGet, "/v1/wheels/"+w.ID, nil)
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), agentd.PermGroupsResourcesRead)
	stored, err := db.GetWheel(w.ID)
	require.NoError(t, err)
	assert.True(t, agentd.CanAgentReadWheel(h.ids[member], stored), "membership reads it at fire time")
	assert.False(t, agentd.CanAgentReadWheel(h.ids[outsider], stored))

	// The lock refuses the member's change and keeps its draws.
	require.Equal(t, http.StatusOK, h.operator(http.MethodPost, "/api/resource-locks", map[string]any{"kind": "wheel", "id": w.ID, "locked": true}).Code)
	rec = h.agent(member, http.MethodPost, "/v1/wheels/"+w.ID+"/entries", map[string]any{"text": "three"})
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "resource_locked")
	assert.Equal(t, []string{"one"}, drawnTexts(t, h.agent(member, http.MethodPost, "/v1/wheels/"+w.ID+"/draw", nil)), "weighted: the first pick again")
	locked := decodeWheel(t, h.operator(http.MethodGet, "/api/wheels/"+w.ID, nil), http.StatusOK)
	assert.True(t, locked.Locked)
	// The lock does not bind the operator: the dashboard still edits it.
	edited := decodeWheel(t, h.operator(http.MethodPatch, "/api/wheels/"+w.ID, map[string]any{"revision": locked.Revision, "enabled": false}), http.StatusOK)
	assert.False(t, edited.Enabled)
	w = decodeWheel(t, h.operator(http.MethodPatch, "/api/wheels/"+w.ID, map[string]any{"revision": edited.Revision, "enabled": true}), http.StatusOK)
	require.Equal(t, http.StatusOK, h.operator(http.MethodPost, "/api/resource-locks", map[string]any{"kind": "wheel", "id": w.ID, "locked": false}).Code)

	// The command locks it for the operator only: a locked wheel's entries go
	// out as their own words. groups.resources.lock does not change that.
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(member, agentd.PermGroupsResourcesLock, db.PermEffectGrant, `{"group":["design"]}`, "test"))
	lock := func(locked bool) map[string]any { return map[string]any{"kind": "wheel", "id": w.ID, "locked": locked} }
	rec = h.agent(member, http.MethodPost, "/v1/resource-locks", lock(true))
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "the operator's own words")
	assert.False(t, decodeWheel(t, h.operator(http.MethodGet, "/api/wheels/"+w.ID, nil), http.StatusOK).Locked)
	byCommand := func(locked bool) int {
		return testharness.Serve(h.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/resource-locks", lock(locked)))).Code
	}
	require.Equal(t, http.StatusOK, byCommand(true))
	assert.True(t, decodeWheel(t, h.operator(http.MethodGet, "/api/wheels/"+w.ID, nil), http.StatusOK).Locked)
	require.Equal(t, http.StatusOK, byCommand(false))
	_, err = db.RevokeAgentPermission(member, agentd.PermGroupsResourcesLock)
	require.NoError(t, err)

	// A patch at a stale revision is refused with the wheel as it is now.
	name := "daily standup"
	rec = h.agent(member, http.MethodPatch, "/v1/wheels/"+w.ID, map[string]any{"revision": w.Revision - 1, "name": name})
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "revision_conflict")
	w2 := decodeWheel(t, h.agent(member, http.MethodPatch, "/v1/wheels/"+w.ID, map[string]any{"revision": w.Revision, "name": name}), http.StatusOK)
	assert.Equal(t, name, w2.Name)
	assert.Equal(t, w.Revision+1, w2.Revision)

	// A wheel a cron job draws from is not deleted; the refusal names it.
	t.Cleanup(db.RegisterWheelUsers(func(id string) ([]db.WheelUser, error) {
		if id == w.ID {
			return []db.WheelUser{{Kind: "cron", ID: "7", Name: "morning"}}, nil
		}
		return nil, nil
	}))
	rec = h.operator(http.MethodDelete, "/api/wheels/"+w.ID+"?revision="+strconv.FormatInt(w2.Revision, 10), nil)
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), `"wheel_in_use"`)
	assert.Contains(t, rec.Body.String(), `"morning"`)
	assert.Equal(t, "morning", decodeWheel(t, h.operator(http.MethodGet, "/api/wheels/"+w.ID, nil), http.StatusOK).UsedBy[0].Name)
}
