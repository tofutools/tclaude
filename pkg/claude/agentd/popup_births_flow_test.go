package agentd_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// A popup for a new agent, a scribe, a role or a spawn profile says first which rights it gives
// and to whom, also those that come by a profile or a role that the request only names.
func TestPopup_BirthsSayWhatNewAgentsGet(t *testing.T) {
	const spawn, everyNew = "/v1/groups/alpha/spawn", "Every new agent"
	for _, tc := range []struct {
		name, method, path, body string
		says, not                []string
	}{
		{"a spawn with nothing", http.MethodPost, spawn, `{"name":"kid"}`,
			[]string{`A new agent in the group alpha, named "kid"`, "no rights of its own"}, []string{"Spawn profile"}},
		{"a spawn with rights", http.MethodPost, spawn, `{"name":"kid","is_owner":true,"permission_overrides":{"human.notify":"grant","agent.spawn":"deny"}}`,
			[]string{"owner of its group", "- human.notify", "denied: agent.spawn"}, []string{"no rights"}},
		{"a spawn by a profile and its role", http.MethodPost, spawn, `{"profile":"wide"}`,
			[]string{`named "prof-kid"`, "- human.notify", "- agent.spawn", `Spawn profile: "wide"`}, nil},
		{"a spawn with no body", http.MethodPost, spawn, "", []string{"A new agent in the group alpha", "no rights of its own"}, nil},
		{"a limit that reads like another", http.MethodPost, spawn, `{"name":"kid","permission_overrides":{"agent.spawn":{"effect":"grant","scope":{"group":["alpha","x sandbox_profile=strict"]}}}}`,
			[]string{`agent.spawn, limited to group "alpha" or "x sandbox_profile=strict"`}, nil},
		{"a scribe", http.MethodPost, "/v1/scribe", `{"name":"scr","slugs":["human.notify"],"exclusive":true,"brief":"b"}`,
			[]string{`A new scribe`, `named "scr"`, "- human.notify", "denied: every other permission"}, nil},
		{"a role", http.MethodPost, "/v1/roles", `{"name":"r2","permissions":["human.notify"]}`,
			[]string{everyNew + ` with the role "r2"`, "- human.notify"}, []string{"until now"}},
		{"a role with another name", http.MethodPatch, "/v1/roles/spawner", `{"name":"r3"}`,
			[]string{everyNew + ` with the role "r3", named "spawner" until now`, "no rights of its own"}, nil},
		{"a profile", http.MethodPost, "/v1/spawn-profiles", `{"name":"p2","is_owner":true,"role_refs":["spawner"]}`,
			[]string{everyNew + `, in any group, by the spawn profile "p2"`, "owner of its group", "- agent.spawn"}, nil},
		{"a profile changed", http.MethodPatch, "/v1/spawn-profiles/wide", `{"name":"wide"}`,
			[]string{everyNew + `, in any group, by the spawn profile "wide"`, "no rights of its own"}, []string{"until now"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPopupFlow(t)
			require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
				map[string]any{"name": "spawner", "permissions": []string{"agent.spawn"}}).Code)
			require.Equal(t, http.StatusCreated, createProfile(t, f, map[string]any{"name": "wide", "agent_name": "prof kid",
				"role_refs": []string{"spawner"}, "permission_overrides": map[string]any{"human.notify": "grant"}}).Code)
			shown, restore := agentd.StubCapturingApprovalForTest(false)
			t.Cleanup(restore)
			rec := askPopup(f, tc.method, tc.path, tc.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Len(t, *shown, 1, rec.Body.String())
			first, _, found := strings.Cut((*shown)[0].Body, "\n\nRequest:\n")
			require.True(t, found)
			for _, says := range tc.says {
				assert.Contains(t, first, says)
			}
			for _, not := range tc.not {
				assert.NotContains(t, first, not)
			}
		})
	}
}

// What cannot be done, or not be shown as what it does, is refused before the operator is asked.
func TestPopup_BirthsRefusedBeforeAsking(t *testing.T) {
	for _, tc := range []struct{ name, method, path, body, says string }{
		{"a field that nobody knows", http.MethodPost, "/v1/groups/alpha/spawn", `{"name":"kid","is_ownr":true}`, "is_ownr"},
		{"a field twice", http.MethodPost, "/v1/groups/alpha/spawn", `{"name":"kid","is_owner":false,"Is_Owner":true}`, "Is_Owner"},
		{"no such profile", http.MethodPost, "/v1/groups/alpha/spawn", `{"profile":"none"}`, "does not exist"},
		{"no such permission", http.MethodPost, "/v1/scribe", `{"name":"scr","slugs":["no.such"],"brief":"b"}`, "no.such"},
		{"no such role", http.MethodPatch, "/v1/roles/none", `{"name":"none"}`, "no role"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPopupFlow(t)
			shown, restore := agentd.StubCapturingApprovalForTest(true)
			t.Cleanup(restore)
			rec := askPopup(f, tc.method, tc.path, tc.body)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.says)
			assert.Empty(t, *shown)
		})
	}
}

// One popup is enough for an agent that may neither make a role nor give what it gives.
func TestPopup_BirthsAskOnce(t *testing.T) {
	f := newPopupFlow(t)
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	rec := askPopup(f, http.MethodPost, "/v1/roles", `{"name":"r2","permissions":["human.notify"]}`)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Len(t, *shown, 1)
	rec = askPopup(f, http.MethodPost, "/v1/spawn-profiles", `{"name":"p2","role_refs":["r2"]}`)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Len(t, *shown, 2)
}

// When a profile is changed while the operator reads, they are asked again for what it gives now.
func TestPopup_BirthsAskAgainWhenItGivesMoreNow(t *testing.T) {
	f := newPopupFlow(t)
	require.Equal(t, http.StatusCreated, createProfile(t, f, map[string]any{"name": "p"}).Code)
	asked := 0
	t.Cleanup(agentd.StubApprovalFuncForTest(func(body string) bool {
		asked++
		if asked == 1 {
			assert.Contains(t, body, "no rights of its own")
			p, err := db.ResolveSpawnProfile("p")
			require.NoError(t, err)
			p.PermissionOverrides = map[string]db.PermissionOverride{agentd.PermHumanNotify: {Effect: db.PermEffectGrant}}
			require.NoError(t, db.UpdateSpawnProfile(p))
			return true
		}
		assert.Contains(t, body, "- human.notify")
		return false
	}))
	rec := askPopup(f, http.MethodPost, "/v1/groups/alpha/spawn", `{"name":"kid","profile":"p"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, 2, asked)
}

// The popup of a spawn says where the thread with its task goes, and only when there is one.
func TestPopup_ASpawnSaysWhereItsTaskGoes(t *testing.T) {
	h := newChatFlow(t)
	h.Create(chatAnn, "alpha", "ops")
	rec := h.Call(chatAnn, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "hush", "private": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	for _, tc := range []struct{ body, says string }{
		{`{"name":"w","initial_message":"do it"}`, "Its task starts a thread in ch:alpha/main"},
		{`{"name":"w","initial_message":"do it","chat_channel":"ops"}`, "Its task starts a thread in ch:alpha/ops"},
		{`{"name":"w","initial_message":"do it","chat_channel":"ch:alpha/hush"}`, "ch:alpha/hush, and it is let into that channel"},
		{`{"name":"w","initial_message":"do it","chat_channel":"none"}`, ""},
		{`{"name":"w"}`, ""},
	} {
		shown, restore := agentd.StubCapturingApprovalForTest(false)
		req := httptest.NewRequest(http.MethodPost, "/v1/groups/alpha/spawn", strings.NewReader(tc.body))
		req.Header.Set("X-Tclaude-Ask-Human", "5s")
		rec := testharness.Serve(h.F.Mux, agentd.AsAgentPeer(req, chatAnn))
		restore()
		require.Len(t, *shown, 1, rec.Body.String())
		first, _, _ := strings.Cut((*shown)[0].Body, "\n\nRequest:\n")
		if tc.says == "" {
			assert.NotContains(t, first, "thread", tc.body)
			continue
		}
		assert.Contains(t, first, tc.says)
	}
	assert.Empty(t, h.StartPosts("", "channel=ch:alpha"), "asking posts nothing")
}
