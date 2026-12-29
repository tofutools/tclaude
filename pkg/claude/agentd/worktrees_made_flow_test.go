package agentd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// With an agent, the worktree that was made for it is removed. Of the others it
// worked in, only those that the operator picked, as they were shown.
func TestWorktreesWithAnAgent(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("alpha")
	bridgeAgentClientToMux(t, f.Mux)
	mux := agentd.BuildDashboardHandlerForTest()
	repo, parent := initRepoOnMain(t)
	own, other := filepath.Join(parent, "repo-w"), filepath.Join(parent, "repo-other")
	spawn := func(name, cwd, branch string) string {
		t.Helper()
		stderr := new(bytes.Buffer)
		resp, rc := agent.RunSpawn(&agent.SpawnParams{Group: "alpha", Name: name, Cwd: cwd, Worktree: branch},
			new(bytes.Buffer), stderr, new(bytes.Buffer))
		require.Zero(t, rc, stderr.String())
		sess, err := db.FindSessionByConvID(resp.ConvID)
		require.NoError(t, err)
		require.NotNil(t, sess)
		f.MarkOffline(sess.TmuxSession)
		return resp.ConvID
	}
	type shown struct {
		Kind, Path, Branch string
		Removable, Unsaved bool
		Others             []struct {
			ID, Path, Branch, Why string
			Removable, Unsaved    bool
		}
	}
	look := func(conv string) (out shown) {
		t.Helper()
		rec := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodGet, "/api/agents/"+conv+"/worktree?retire=1", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		testharness.DecodeJSON(t, rec, &out)
		return out
	}
	retire := func(conv string, query url.Values) (int, string) {
		rec := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodPost, "/api/agents/"+conv+"/retire?"+query.Encode(), nil))
		return rec.Code, rec.Body.String()
	}
	_, err := worktree.AddWorktreeIn(repo, "other", "main", other)
	require.NoError(t, err)

	worker := spawn("worker", repo, "w")
	require.NoError(t, db.UpsertAgentWorkdir(worker, other, other, "other"))
	is := look(worker)
	assert.Equal(t, own, is.Path)
	require.Len(t, is.Others, 1)
	assert.Equal(t, other, is.Others[0].Path)
	assert.Equal(t, "edited", is.Others[0].Why)
	assert.Equal(t, "other", is.Others[0].Branch)
	assert.True(t, is.Others[0].Removable)
	assert.False(t, is.Unsaved || is.Others[0].Unsaved)

	// The second one there finds a worktree that was made for somebody else.
	second := spawn("second", repo, "w")
	sees := look(second)
	assert.Equal(t, "none", sees.Kind)
	require.Len(t, sees.Others, 1)
	assert.Equal(t, own, sees.Others[0].Path)
	assert.Equal(t, "started", sees.Others[0].Why)
	assert.False(t, sees.Others[0].Removable, "another agent works there")
	code, body := retire(second, url.Values{"shutdown": {"1"}, "delete_worktree": {"1"}})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "wasn't created for this agent")
	assert.DirExists(t, own)

	// Something unsaved came since.
	unsaved := filepath.Join(other, "unsaved")
	require.NoError(t, os.WriteFile(unsaved, nil, 0o600))
	picked := func() url.Values {
		return url.Values{"shutdown": {"1"}, "delete_worktree": {"1"}, "other_worktree": {is.Others[0].ID}}
	}
	code, body = retire(worker, picked())
	assert.Equal(t, http.StatusConflict, code, body)
	live, err := db.IsLiveAgentConv(worker)
	require.NoError(t, err)
	assert.True(t, live)
	assert.FileExists(t, unsaved)
	assert.DirExists(t, own)

	// Only the operator picks.
	asks := spawn("asks", repo, "")
	require.NoError(t, db.GrantAgentPermission(asks, "agent.retire", "test"))
	rec := agentReq(t, f, asks, http.MethodPost, "/v1/agent/"+worker+"/retire?"+picked().Encode(), nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	is = look(worker)
	assert.True(t, is.Others[0].Unsaved)
	code, body = retire(worker, picked())
	require.Equal(t, http.StatusOK, code, body)
	assert.NoDirExists(t, own)
	assert.NoDirExists(t, other)
	assert.Contains(t, worktree.BranchesIn(repo), "other")
	made, err := db.WorktreesMade()
	require.NoError(t, err)
	assert.Empty(t, made)

	// The dashboard makes one, and then starts a clone in it.
	rec = testharness.Serve(mux, testharness.JSONRequest(t, http.MethodPost, "/api/worktrees", map[string]any{"repo": repo, "branch": "clone"}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	cloned := filepath.Join(parent, "repo-clone")
	const source = "source-1111-2222-3333-4444"
	f.HaveConvWithTitle(source, "source")
	f.HaveAliveSession(source, "spwn-source", "tmux-source", repo)
	f.HaveMember("alpha", source)
	rec = testharness.Serve(mux, testharness.JSONRequest(t, http.MethodPost, "/api/agents/"+source+"/clone", map[string]any{"no_copy_conv": true, "cwd": cloned}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var clone struct {
		NewConv string `json:"new_conv"`
	}
	testharness.DecodeJSON(t, rec, &clone)
	assert.Equal(t, cloned, look(clone.NewConv).Path)

	// Something unsaved came after the dialog was opened.
	require.NoError(t, os.WriteFile(filepath.Join(cloned, "unsaved"), nil, 0o600))
	code, body = retire(clone.NewConv, url.Values{"delete_worktree": {"1"}, "expected_worktree": {cloned}, "expected_branch": {"clone"}, "expected_unsaved": {"0"}})
	assert.Equal(t, http.StatusConflict, code, body)
	assert.FileExists(t, filepath.Join(cloned, "unsaved"))

	// Deleting for good reads what was made for the agent before the record goes.
	last := spawn("last", repo, "last")
	require.True(t, look(last).Removable)
	rec = testharness.Serve(mux, testharness.JSONRequest(t, http.MethodDelete, "/api/agents/"+last+"?delete_worktree=1", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "worktree removed")
	assert.NoDirExists(t, filepath.Join(parent, "repo-last"))
}

// Unsaved changes are deleted with an agent only when the caller knew of them.
func TestRetireAsksAboutUnsavedChanges(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("alpha")
	bridgeAgentClientToMux(t, f.Mux)
	mux := agentd.BuildDashboardHandlerForTest()
	repo, parent := initRepoOnMain(t)
	spawn := func(name string, dirty bool) (conv, dir string) {
		t.Helper()
		stderr := new(bytes.Buffer)
		resp, rc := agent.RunSpawn(&agent.SpawnParams{Group: "alpha", Name: name, Cwd: repo, Worktree: name},
			new(bytes.Buffer), stderr, new(bytes.Buffer))
		require.Zero(t, rc, stderr.String())
		sess, err := db.FindSessionByConvID(resp.ConvID)
		require.NoError(t, err)
		require.NotNil(t, sess)
		f.MarkOffline(sess.TmuxSession)
		dir = filepath.Join(parent, "repo-"+name)
		if dirty {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "new-"+name), nil, 0o600))
		}
		return resp.ConvID, dir
	}
	live := func(conv string) bool {
		t.Helper()
		is, err := db.IsLiveAgentConv(conv)
		require.NoError(t, err)
		return is
	}
	post := func(h http.Handler, path string, body any) (int, string) {
		req := testharness.JSONRequest(t, http.MethodPost, path, body)
		if strings.HasPrefix(path, "/v1/") {
			req = agentd.AsHumanPeer(req)
		}
		rec := testharness.Serve(h, req)
		return rec.Code, rec.Body.String()
	}

	// One agent.
	one, oneDir := spawn("one", true)
	path := "/v1/agent/" + one + "/retire?shutdown=1&delete_worktree=1"
	code, body := post(f.Mux, path, nil)
	assert.Equal(t, http.StatusConflict, code, body)
	for _, says := range []string{`"code":"unsaved_changes"`, oneDir, `"count":1`, "new-one"} {
		assert.Contains(t, body, says)
	}
	assert.True(t, live(one))
	assert.DirExists(t, oneDir)
	code, body = post(f.Mux, path+"&discard_changes=1", nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.False(t, live(one))
	assert.NoDirExists(t, oneDir)

	// Deleting for good asks too.
	gone, goneDir := spawn("gone", true)
	del := func(query string) int {
		rec := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodDelete, "/api/agents/"+gone+"?delete_worktree=1"+query, nil))
		assert.Equal(t, rec.Code == http.StatusConflict, strings.Contains(rec.Body.String(), `"code":"unsaved_changes"`))
		return rec.Code
	}
	assert.Equal(t, http.StatusConflict, del(""))
	assert.True(t, live(gone))
	assert.DirExists(t, goneDir)
	assert.Equal(t, http.StatusOK, del("&discard_changes=1"))
	assert.NoDirExists(t, goneDir)

	// A group: one answer for all, before anything starts.
	clean, cleanDir := spawn("clean", false)
	two, twoDir := spawn("two", true)
	three, threeDir := spawn("three", true)
	for _, verb := range []string{"retire", "stand-down"} {
		code, body = post(f.Mux, "/v1/groups/alpha/"+verb+"?shutdown=1&delete_worktree=1", nil)
		assert.Equal(t, http.StatusConflict, code, body)
		assert.Contains(t, body, twoDir)
		assert.Contains(t, body, threeDir)
		assert.NotContains(t, body, cleanDir)
		assert.True(t, live(clean) && live(two) && live(three))
	}

	// The dashboard lists them, and only what was ticked goes.
	shown := func(mode string, convs ...string) map[string]string {
		t.Helper()
		code, body := post(mux, "/api/cleanup/unsaved", map[string]any{"agents": convs, "mode": mode})
		require.Equal(t, http.StatusOK, code, body)
		var is struct {
			Unsaved []struct{ ID, Path string }
		}
		require.NoError(t, json.Unmarshal([]byte(body), &is))
		ids := map[string]string{}
		for _, one := range is.Unsaved {
			ids[one.Path] = one.ID
		}
		return ids
	}
	ids := shown("retire", clean, two, three)
	require.Len(t, ids, 2)
	// Something came after it was shown, so the tick isn't for that.
	require.NoError(t, os.WriteFile(filepath.Join(threeDir, "later"), nil, 0o600))
	code, body = post(mux, "/api/groups/alpha/retire", map[string]any{"convs": []string{clean, two, three},
		"delete_worktree": true, "discard_changes": []string{ids[twoDir], ids[threeDir]}})
	require.Equal(t, http.StatusOK, code, body)
	assert.False(t, live(clean) || live(two) || live(three))
	assert.NoDirExists(t, cleanDir)
	assert.NoDirExists(t, twoDir)
	assert.DirExists(t, threeDir)
	assert.Contains(t, body, threeDir+" has unsaved changes")

	// The same in the cleanup of any agents.
	for _, mode := range []string{"retire", "delete"} {
		kept, keptDir := spawn("kept-"+mode, true)
		ticked, tickedDir := spawn("ticked-"+mode, true)
		code, body = post(mux, "/api/cleanup/agents", map[string]any{"agents": []string{kept, ticked}, "mode": mode,
			"include_online": true, "delete_worktrees": true, "discard_changes": []string{shown(mode, kept, ticked)[tickedDir]}})
		require.Equal(t, http.StatusOK, code, body)
		assert.DirExists(t, keptDir)
		assert.NoDirExists(t, tickedDir)
		assert.Contains(t, body, keptDir+" has unsaved changes")
	}
}
