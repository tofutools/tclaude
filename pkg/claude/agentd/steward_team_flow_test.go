package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

var proofAsked = regexp.MustCompile(`write access under \[([^\] ]+)\].*\.tclaude-write-proof-([0-9a-f]+)`)

// The Steward builds a team for a task, with the rights that it has by default and the sudo
// that its skills have it ask for: to the end, asking only where it gives what it has not
// itself, and the owners that it makes stay owners when it is gone.
func TestStewardTeam(t *testing.T) {
	c := newStewardCarryFlow(t)
	f := c.F
	asked, restore := agentd.StubCountingApprovalForTest(true)
	t.Cleanup(restore)
	f.HaveGroup("other")
	require.Equal(t, http.StatusOK, f.AsHuman().SpawnWith("other", map[string]any{"name": "first"}).Code)
	require.Equal(t, http.StatusCreated, createProfile(t, f, map[string]any{"name": "rights", "harness": "claude",
		"permission_overrides": map[string]any{agentd.PermGroupsMembersSpawn: "grant"}}).Code, "the operator's")
	steward := c.Summon()

	send := func(askHuman bool, path string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		once := func() *httptest.ResponseRecorder {
			method := http.MethodPost
			if path == "/v1/groups/task" {
				method = http.MethodPatch
			}
			req := testharness.JSONRequest(t, method, path, body)
			if askHuman {
				req.Header.Set("X-Tclaude-Ask-Human", "5s")
			}
			return testharness.Serve(f.Mux, agentd.AsAgentPeer(req, steward))
		}
		rec := once()
		// As the command does it: a file in the directory proves that it may write there.
		if m := proofAsked.FindStringSubmatch(rec.Body.String()); m != nil {
			require.NoError(t, os.WriteFile(filepath.Join(m[1], ".tclaude-write-proof-"+m[2]), nil, 0o600))
			body["write_proof_token"] = m[2]
			rec = once()
		}
		return rec
	}
	// do wants a step to pass with this many popups.
	do := func(popups int32, path string, body map[string]any) map[string]any {
		t.Helper()
		before := asked()
		rec := send(true, path, body)
		require.Less(t, rec.Code, 300, "%s: %s", path, rec.Body.String())
		assert.Equal(t, popups, asked()-before, "popups of %s %v", path, body)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	owners := func(group string) []string {
		t.Helper()
		g, err := db.GetAgentGroupByName(group)
		require.NoError(t, err)
		require.NotNil(t, g)
		rows, err := db.ListAgentGroupOwners(g.ID)
		require.NoError(t, err)
		var convs []string
		for _, row := range rows {
			convs = append(convs, row.ConvID)
		}
		return convs
	}

	do(1, "/v1/sudo", map[string]any{"duration": "30m", "reason": "a team for the task", "slugs": []string{
		agentd.PermGroupsCreate, agentd.PermAgentSpawn, agentd.PermTemplatesManage, agentd.PermTemplatesUse, agentd.PermGroupsOwnersManage,
		agentd.PermProfilesManage, agentd.PermRolesManage}})

	// Its own group, a lead that owns it, and workers.
	do(0, "/v1/groups", map[string]any{"name": "task", "default_context": "Do it."})
	do(0, "/v1/groups/task", map[string]any{"default_cwd": t.TempDir(), "default_context": "Do it well."})
	lead := do(0, "/v1/groups/task/spawn", map[string]any{"name": "lead", "is_owner": true})["conv_id"].(string)
	second := do(0, "/v1/groups/task/spawn", map[string]any{"name": "second"})["conv_id"].(string)
	do(0, "/v1/groups/task/owners", map[string]any{"conv": second})
	// Owning a group doesn't give links.
	do(1, "/v1/groups/task/links", map[string]any{"to": "other", "mode": "members->members"})

	// Rights at birth take permissions.grant, which no sudo gives: the operator is asked, once,
	// also when the directory has to be proved.
	withRights := map[string]any{"name": "w1", "profile": "rights"}
	refused := send(false, "/v1/groups/task/spawn", withRights)
	require.Equal(t, http.StatusForbidden, refused.Code)
	assert.Contains(t, refused.Body.String(), "X-Tclaude-Ask-Human", "a refusal says how to ask; the command says --ask-human for it")
	worker := do(1, "/v1/groups/task/spawn", withRights)["conv_id"].(string)
	slugs, err := db.ListAgentPermissionsForConv(worker)
	require.NoError(t, err)
	assert.Contains(t, slugs, agentd.PermGroupsMembersSpawn)

	do(0, "/v1/spawn-profiles", map[string]any{"name": "plain", "harness": "claude"})
	do(1, "/v1/spawn-profiles", map[string]any{"name": "mine", "harness": "claude",
		"permission_overrides": map[string]any{agentd.PermHumanNotify: "grant"}})
	do(1, "/v1/roles", map[string]any{"name": "reporter", "brief": "Report.", "permissions": []string{agentd.PermHumanNotify}})
	do(1, "/v1/groups/task", map[string]any{"default_profile": "mine"})

	// A template made for the task, deployed into a group of its own.
	do(0, "/v1/templates", map[string]any{"name": "team", "agents": []any{
		map[string]any{"name": "lead", "is_owner": true}, map[string]any{"name": "dev"}}})
	do(0, "/v1/templates/team/deploy", map[string]any{"group_name": "made", "mission": "Do it.", "cwd": t.TempDir()})
	do(0, "/v1/templates", map[string]any{"name": "team2", "agents": []any{
		map[string]any{"name": "lead", "is_owner": true, "permissions": []string{agentd.PermHumanNotify, agentd.PermGroupsMembersSpawn}}}})
	do(1, "/v1/templates/team2/deploy", map[string]any{"group_name": "made2", "mission": "Do it.", "cwd": t.TempDir()})

	// An owner of a group that is not the Steward's: by popup, and no less an owner.
	third := do(1, "/v1/groups/other/spawn", map[string]any{"name": "third", "is_owner": true, "cwd": t.TempDir()})["conv_id"].(string)

	made, made2 := owners("made"), owners("made2")
	require.Len(t, made, 1)
	require.Len(t, made2, 1)
	c.ShutDown(steward)
	assert.Subset(t, owners("task"), []string{lead, second}, "the Steward is gone, its owners stay")
	assert.Equal(t, made, owners("made"))
	assert.Equal(t, made2, owners("made2"))
	assert.Contains(t, owners("other"), third)
	next := c.Summon()
	require.NotEqual(t, steward, next)
	assert.Subset(t, owners("task"), []string{lead, second}, "and with the next Steward")
}
