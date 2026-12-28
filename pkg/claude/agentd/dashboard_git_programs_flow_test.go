package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func gitProgramHook(content string) gitallow.Program {
	return gitallow.Program{Repo: "/work/app/.git", Kind: gitallow.Hook, Name: "post-checkout", Origin: ".git/hooks/post-checkout", Content: []byte(content)}
}

func gitProgramLeftOut(t *testing.T, content string) gitallow.Note {
	t.Helper()
	ok, notes, err := gitallow.Check([]gitallow.Program{gitProgramHook(content)})
	require.NoError(t, err)
	require.Equal(t, []bool{false}, ok)
	return notes[0]
}

func gitProgramCall(t *testing.T, method, path string, body, into any) *httptest.ResponseRecorder {
	t.Helper()
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, method, path, body))
	if into != nil {
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
	}
	return rec
}

type gitProgramShown struct {
	Fingerprint string `json:"fingerprint"`
	Now         struct{ Content string }
	Before      *struct{ Content string }
	CallsMore   []string `json:"calls_more"`
}

func TestGitProgramsDashboard_LookAllowAndTakeBack(t *testing.T) {
	newFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	path := "/api/git-programs/" + gitProgramLeftOut(t, "echo one\n").ID
	var shown gitProgramShown
	rec := gitProgramCall(t, http.MethodGet, path, nil, &shown)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "echo one\n", shown.Now.Content)
	assert.Nil(t, shown.Before)

	assert.Equal(t, http.StatusBadRequest, gitProgramCall(t, http.MethodPost, path+"/allow", map[string]any{}, nil).Code)
	assert.Equal(t, http.StatusConflict, gitProgramCall(t, http.MethodPost, path+"/allow", map[string]any{"fingerprint": "other"}, nil).Code)
	gitProgramCall(t, http.MethodPost, path+"/allow", map[string]any{"fingerprint": shown.Fingerprint}, &struct{}{})
	ok, _, err := gitallow.Check([]gitallow.Program{gitProgramHook("echo one\n")})
	require.NoError(t, err)
	assert.Equal(t, []bool{true}, ok)

	// Other content waits, and is shown beside what was allowed before.
	changed := gitProgramLeftOut(t, "echo two\n./more\n")
	assert.True(t, changed.Changed)
	shown = gitProgramShown{}
	gitProgramCall(t, http.MethodGet, "/api/git-programs/"+changed.ID, nil, &shown)
	require.NotNil(t, shown.Before)
	assert.Equal(t, "echo one\n", shown.Before.Content)
	assert.Equal(t, []string{"./more"}, shown.CallsMore)
	var list struct {
		Waiting, Allowed []struct {
			ID, Name string
			Changed  bool
		}
	}
	gitProgramCall(t, http.MethodGet, "/api/git-programs", nil, &list)
	require.Len(t, list.Waiting, 1)
	assert.True(t, list.Waiting[0].Changed)
	require.Len(t, list.Allowed, 1, "what was allowed before stays so")
	assert.False(t, list.Allowed[0].Changed)

	gitProgramCall(t, http.MethodDelete, path, nil, &struct{}{})
	assert.Equal(t, http.StatusNotFound, gitProgramCall(t, http.MethodDelete, path, nil, nil).Code)
	gitProgramLeftOut(t, "echo one\n")

	rows, err := db.ListAuditLog(db.AuditLogFilter{})
	require.NoError(t, err)
	verbs := map[string]string{}
	for _, row := range rows {
		verbs[row.Verb] += row.Detail // refused tries are there too, without a detail
	}
	for _, verb := range []string{"git-program.allow", "git-program.take-back"} {
		assert.Contains(t, verbs[verb], `hook "post-checkout" of "/work/app/.git"`, verb)
		assert.NotContains(t, verbs[verb], "echo", verb)
	}
}

// No linked machine, no other site's page and no agent gets to it.
func TestGitProgramsDashboard_OnlyThisMachinesOperator(t *testing.T) {
	fh := newFedHarness(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://localhost:12345"))
	path := "/api/git-programs/" + gitProgramLeftOut(t, "echo one\n").ID
	fingerprint := map[string]any{"fingerprint": gitProgramHook("echo one\n").Fingerprint(), "on": true}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/git-programs"}, {http.MethodGet, "/api/git-programs/worktree?repo=/work/app"}, {http.MethodGet, path}, {http.MethodPost, path + "/allow"}, {http.MethodDelete, path},
		{http.MethodPut, "/api/git-programs/without-asking"},
	} {
		rec := testharness.Serve(agentd.PeerViewHandler(fh.Peer.Id.ID()), testharness.JSONRequest(t, route.method, route.path, fingerprint))
		assert.Equal(t, http.StatusForbidden, rec.Code, route.path)
		assert.NotContains(t, rec.Body.String(), "echo")
		// The daemon's socket, which agents reach, doesn't have it at all.
		for _, at := range []string{route.path, strings.Replace(route.path, "/api/", "/v1/", 1)} {
			assert.Equal(t, http.StatusNotFound, testharness.Serve(fh.F.Mux, testharness.JSONRequest(t, route.method, at, fingerprint)).Code, at)
		}
	}
	on, err := gitallow.WithoutAsking()
	require.NoError(t, err)
	assert.False(t, on)
	req := testharness.JSONRequest(t, http.MethodPost, path+"/allow", fingerprint)
	req.Header.Set("Origin", "https://evil.invalid")
	assert.Equal(t, http.StatusForbidden, testharness.Serve(agentd.BuildDashboardHandlerForTest(), req).Code)
	gitProgramLeftOut(t, "echo one\n")
}

// The switch is off until the operator turns it on, and is no entry of the list.
func TestGitProgramsDashboard_WithoutAsking(t *testing.T) {
	newFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	gitProgramLeftOut(t, "echo one\n")
	const path = "/api/git-programs/without-asking"
	holds := func(want bool) {
		t.Helper()
		on, err := gitallow.WithoutAsking()
		require.NoError(t, err)
		assert.Equal(t, want, on)
		var list struct {
			WithoutAsking    bool `json:"without_asking"`
			Waiting, Allowed []json.RawMessage
		}
		gitProgramCall(t, http.MethodGet, "/api/git-programs", nil, &list)
		assert.Equal(t, want, list.WithoutAsking)
		assert.Len(t, list.Waiting, 1)
		assert.Empty(t, list.Allowed)
	}
	holds(false)
	assert.Equal(t, http.StatusBadRequest, gitProgramCall(t, http.MethodPut, path, map[string]any{}, nil).Code)
	holds(false)
	for _, on := range []bool{true, true, false, false} {
		gitProgramCall(t, http.MethodPut, path, map[string]any{"on": on}, &struct{}{})
		holds(on)
	}
	rows, err := db.ListAuditLog(db.AuditLogFilter{})
	require.NoError(t, err)
	said := map[string]bool{}
	for _, row := range rows {
		if row.Verb == "git-program.without-asking" {
			said[row.Detail] = true
		}
	}
	assert.True(t, said["on"] && said["off"], "%v", said)
}

// Every way to a new worktree says what was left out and what failed; what a hook printed, only the operator gets.
func TestGitOutcome_EveryWayToAWorktree(t *testing.T) {
	f := newFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f.HaveGroup("alpha")
	const parent = "parent-hook-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", parent, harness.DefaultName, harness.ClaudeSandboxInherit)
	require.NoError(t, db.GrantAgentPermission(parent, agentd.PermTemplatesUse, "test"))
	repo, _ := initRepoOnMain(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "hooks", "post-checkout"), []byte("#!/bin/sh\necho what it printed\nexit 3\n"), 0o755))
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "one", "agents": []map[string]any{{"name": "dev"}},
	}).Code)

	prepare := func(branch string) map[string]any {
		return map[string]any{"repo": repo, "branch": branch, "base": "main"}
	}
	deploy := func(group string) map[string]any {
		return map[string]any{"group_name": group, "task": "x", "cwd": repo,
			"per_agent_worktrees": map[string]any{"repo": repo, "branch_prefix": group, "from_branch": "main", "worktree_as_cwd": true}}
	}
	ways := map[string]struct {
		do       func(run string) *httptest.ResponseRecorder
		operator bool
	}{
		"page": {func(run string) *httptest.ResponseRecorder {
			return gitProgramCall(t, http.MethodPost, "/api/worktrees", map[string]any{"repo": repo, "branch": "page" + run, "from_branch": "main"}, nil)
		}, true},
		"operator's CLI": {func(run string) *httptest.ResponseRecorder {
			return humanReq(t, f, http.MethodPost, "/v1/worktrees/prepare", prepare("cli"+run))
		}, true},
		"agent": {func(run string) *httptest.ResponseRecorder {
			return agentReqProof(t, f, parent, http.MethodPost, "/v1/worktrees/prepare", prepare("agent"+run))
		}, false},
		"operator's deployment": {func(run string) *httptest.ResponseRecorder {
			return humanReq(t, f, http.MethodPost, "/v1/templates/one/instantiate", deploy("mine"+run))
		}, true},
		"agent's deployment": {func(run string) *httptest.ResponseRecorder {
			return agentReqProof(t, f, parent, http.MethodPost, "/v1/templates/one/instantiate", deploy("theirs"+run))
		}, false},
	}
	outcome := func(name, run string) (out agentwire.GitOutcome, body string) {
		rec := ways[name].do(run)
		require.Less(t, rec.Code, 300, "%s: %s", name, rec.Body)
		var answer struct {
			agentwire.GitOutcome
			Agents []agentwire.GitOutcome
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer), name)
		if len(answer.Agents) == 1 {
			return answer.Agents[0], rec.Body.String()
		}
		return answer.GitOutcome, rec.Body.String()
	}
	var id string
	for name := range ways {
		out, _ := outcome(name, "1")
		require.Len(t, out.Programs, 1, name)
		assert.Equal(t, "post-checkout", out.Programs[0].Name, name)
		assert.Empty(t, out.Failed, name)
		id = out.Programs[0].ID
	}
	var shown gitProgramShown
	gitProgramCall(t, http.MethodGet, "/api/git-programs/"+id, nil, &shown)
	gitProgramCall(t, http.MethodPost, "/api/git-programs/"+id+"/allow", map[string]any{"fingerprint": shown.Fingerprint}, &struct{}{})
	for name, way := range ways {
		out, body := outcome(name, "2")
		assert.Empty(t, out.Programs, name)
		require.Len(t, out.Failed, 1, name)
		assert.Equal(t, 3, out.Failed[0].ExitCode, name)
		assert.Equal(t, way.operator, strings.Contains(body, "what it printed"), name)
	}
}
