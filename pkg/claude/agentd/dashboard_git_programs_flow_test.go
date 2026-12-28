package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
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
	fingerprint := map[string]any{"fingerprint": gitProgramHook("echo one\n").Fingerprint()}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/git-programs"}, {http.MethodGet, "/api/git-programs/worktree?repo=/work/app"}, {http.MethodGet, path}, {http.MethodPost, path + "/allow"}, {http.MethodDelete, path},
	} {
		rec := testharness.Serve(agentd.PeerViewHandler(fh.Peer.Id.ID()), testharness.JSONRequest(t, route.method, route.path, fingerprint))
		assert.Equal(t, http.StatusForbidden, rec.Code, route.path)
		assert.NotContains(t, rec.Body.String(), "echo")
		// The daemon's socket, which agents reach, doesn't have it at all.
		for _, at := range []string{route.path, strings.Replace(route.path, "/api/", "/v1/", 1)} {
			assert.Equal(t, http.StatusNotFound, testharness.Serve(fh.Mux, testharness.JSONRequest(t, route.method, at, fingerprint)).Code, at)
		}
	}
	req := testharness.JSONRequest(t, http.MethodPost, path+"/allow", fingerprint)
	req.Header.Set("Origin", "https://evil.invalid")
	assert.Equal(t, http.StatusForbidden, testharness.Serve(agentd.BuildDashboardHandlerForTest(), req).Code)
	gitProgramLeftOut(t, "echo one\n")
}
