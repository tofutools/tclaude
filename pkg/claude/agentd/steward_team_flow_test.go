package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/testharness"
)

var proofAsked = regexp.MustCompile(`write access under \[([^\] ]+)\].*\.tclaude-write-proof-([0-9a-f]+)`)

// The Steward builds a team for a task, with the rights that it has by default and the one
// sudo that its skills have it ask for.
func TestStewardTeam_Probe(t *testing.T) {
	c := newStewardCarryFlow(t)
	f := c.f
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	asked, restore := agentd.StubCountingApprovalForTest(true)
	t.Cleanup(restore)
	f.HaveGroup("other")
	require.Equal(t, http.StatusOK, f.AsHuman().SpawnWith("other", map[string]any{"name": "fixture"}).Code)
	steward := c.summon()
	call := func(step, method, path string, body map[string]any) map[string]any {
		t.Helper()
		before := asked()
		send := func() *httptest.ResponseRecorder {
			req := testharness.JSONRequest(t, method, path, body)
			req.Header.Set("X-Tclaude-Ask-Human", "5s")
			return testharness.Serve(f.Mux, agentd.AsAgentPeer(req, steward))
		}
		rec := send()
		// As the command does it: a file in the directory proves that it may write there.
		if m := proofAsked.FindStringSubmatch(rec.Body.String()); m != nil {
			require.NoError(t, os.WriteFile(filepath.Join(m[1], ".tclaude-write-proof-"+m[2]), nil, 0o600))
			body["write_proof_token"] = m[2]
			rec = send()
		}
		text := rec.Body.String()
		if rec.Code < 300 || len(text) < 260 {
			text = text[:min(len(text), 260)]
		}
		t.Logf("STEP %-34s %d popups=%d %s", step, rec.Code, asked()-before, text)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	for _, slug := range []string{agentd.PermGroupsCreate, agentd.PermAgentSpawn, agentd.PermProfilesManage, agentd.PermTemplatesManage,
		agentd.PermTemplatesUse, agentd.PermGroupsOwnersManage, agentd.PermPermissionsGrant} {
		call("sudo "+slug, http.MethodPost, "/v1/sudo", map[string]any{"slugs": []string{slug}, "duration": "30m", "reason": "team"})
	}
	call("profile plain", http.MethodPost, "/v1/spawn-profiles", map[string]any{"name": "plain", "harness": "claude"})
	call("profile with rights", http.MethodPost, "/v1/spawn-profiles", map[string]any{"name": "rights", "harness": "claude",
		"permission_overrides": map[string]any{agentd.PermGroupsMembersSpawn: "grant"}})
	require.Equal(t, http.StatusCreated, createProfile(t, f, map[string]any{"name": "rights", "harness": "claude",
		"permission_overrides": map[string]any{agentd.PermGroupsMembersSpawn: "grant"}}).Code)
	call("create group", http.MethodPost, "/v1/groups", map[string]any{"name": "task", "default_context": "Do it."})
	call("settings", http.MethodPatch, "/v1/groups/task", map[string]any{"default_cwd": t.TempDir(), "default_context": "Do it well.", "default_profile": "plain"})
	lead := call("spawn lead as owner", http.MethodPost, "/v1/groups/task/spawn", map[string]any{"name": "lead", "is_owner": true})
	second := call("spawn second, plain", http.MethodPost, "/v1/groups/task/spawn", map[string]any{"name": "second"})
	call("spawn worker, profile with rights", http.MethodPost, "/v1/groups/task/spawn", map[string]any{"name": "w1", "profile": "rights"})
	call("spawn worker, overrides", http.MethodPost, "/v1/groups/task/spawn", map[string]any{"name": "w2",
		"permission_overrides": map[string]any{agentd.PermGroupsMembersSpawn: "grant"}})
	call("owners add", http.MethodPost, "/v1/groups/task/owners", map[string]any{"conv": second["conv_id"]})
	call("template with an owner", http.MethodPost, "/v1/templates", map[string]any{"name": "team", "agents": []any{
		map[string]any{"name": "lead", "is_owner": true}, map[string]any{"name": "dev"}}})
	call("deploy it", http.MethodPost, "/v1/templates/team/deploy", map[string]any{"group_name": "made", "mission": "Do it.", "cwd": t.TempDir()})
	call("template, lead with a right", http.MethodPost, "/v1/templates", map[string]any{"name": "team2", "agents": []any{
		map[string]any{"name": "lead", "is_owner": true, "permissions": []string{agentd.PermGroupsMembersSpawn}}, map[string]any{"name": "dev"}}})
	call("deploy it", http.MethodPost, "/v1/templates/team2/deploy", map[string]any{"group_name": "made2", "mission": "Do it.", "cwd": t.TempDir()})
	call("link", http.MethodPost, "/v1/groups/task/links", map[string]any{"to": "other", "mode": "members->members"})
	call("grant in its group", http.MethodPost, "/v1/permissions/grant", map[string]any{"target": lead["conv_id"],
		"slug": agentd.PermGroupsMembersRetire, "scope": map[string]any{"group": []string{"task"}}})
	call("grant with no limit", http.MethodPost, "/v1/permissions/grant", map[string]any{"target": lead["conv_id"], "slug": agentd.PermGroupsMembersRetire})
}
