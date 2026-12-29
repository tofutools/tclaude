package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/gitwork"
)

func TestPrepareGroupRepositoryCloneNormalizesGitHubForms(t *testing.T) {
	destination := filepath.Join(t.TempDir(), "nested", "repo")
	for _, tc := range []struct {
		name, repository, transport, cloneURL string
	}{
		{"short ssh", "acme/payments", "ssh", "git@github.com:acme/payments.git"},
		{"bare host", "github.com/acme/payments", "https", "https://github.com/acme/payments.git"},
		{"web https", "https://github.com/acme/payments.git", "https", "https://github.com/acme/payments.git"},
		{"scp copied", "git@github.com:acme/payments.git", "ssh", "git@github.com:acme/payments.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := prepareGroupRepositoryClone(&groupRepositoryClone{
				Repository: tc.repository, Transport: tc.transport, Destination: destination,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.cloneURL, plan.CloneURL)
			assert.Equal(t, "https://github.com/acme/payments", plan.WebURL)
			assert.Equal(t, "acme/payments", plan.Label)
		})
	}
}

func TestPrepareGroupRepositoryCloneAcceptsEmptyDestinationAndRejectsNonEmpty(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	require.NoError(t, os.Mkdir(empty, 0o755))
	_, err := prepareGroupRepositoryClone(&groupRepositoryClone{
		Repository: "acme/repo", Transport: "https", Destination: empty,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(empty, "keep"), []byte("data"), 0o644))
	_, err = prepareGroupRepositoryClone(&groupRepositoryClone{
		Repository: "acme/repo", Transport: "https", Destination: empty,
	})
	assert.ErrorContains(t, err, "not empty")
}

func TestCloneGroupRepositoryCreatesMissingParents(t *testing.T) {
	destination := filepath.Join(t.TempDir(), "one", "two", "repo")
	previous := runGroupRepositoryClone
	t.Cleanup(func() { runGroupRepositoryClone = previous })
	runGroupRepositoryClone = func(_ context.Context, cloneURL, gotDestination string) (gitwork.Updated, error) {
		assert.Equal(t, "git@github.com:acme/repo.git", cloneURL)
		assert.Equal(t, destination, gotDestination)
		info, err := os.Stat(filepath.Dir(destination))
		require.NoError(t, err)
		assert.True(t, info.IsDir())
		return gitwork.Updated{}, os.Mkdir(destination, 0o755)
	}
	require.NoError(t, cloneGroupRepository(&preparedGroupRepositoryClone{
		CloneURL: "git@github.com:acme/repo.git", Destination: destination,
	}))
}

func TestCloneGroupRepositoryTellsWhatDidNotRun(t *testing.T) {
	setupTestDB(t)
	previous := runGroupRepositoryClone
	t.Cleanup(func() { runGroupRepositoryClone = previous })
	done := gitwork.Updated{Begun: true, Fetched: gitwork.Fetched{
		LeftOut: []gitallow.Note{{ID: "1", Repo: t.TempDir(), Kind: gitallow.Hook, Name: "post-checkout"}},
		Failed:  []gitwork.ProgramFailed{{Kind: gitallow.Filter, Name: "filter.up.smudge", ExitCode: 3, Output: "private"}},
	}}
	runGroupRepositoryClone = func(context.Context, string, string) (gitwork.Updated, error) { return done, nil }
	plan := &preparedGroupRepositoryClone{Label: "acme/repo", Destination: filepath.Join(t.TempDir(), "repo")}
	require.NoError(t, cloneGroupRepository(plan))
	messages, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, db.MaxHumanMessagesPage)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0].Subject, "acme/repo")
	assert.Contains(t, messages[0].Body, "post-checkout did not run")
	assert.Contains(t, messages[0].Body, "filter.up.smudge failed")
	assert.NotContains(t, messages[0].Body, "private")

	done.NotFetched = errors.New("no large files")
	err = cloneGroupRepository(plan)
	assert.ErrorContains(t, err, "no large files")
	assert.ErrorContains(t, err, plan.Destination)
}

func TestGroupCloneUsesEditedRepositoryWorkspace(t *testing.T) {
	setupTestDB(t)
	_, err := db.CreateAgentGroup("source", "source description")
	require.NoError(t, err)
	source, err := db.GetAgentGroupByName("source")
	require.NoError(t, err)
	destination := filepath.Join(t.TempDir(), "checkout")
	previous := runGroupRepositoryClone
	t.Cleanup(func() { runGroupRepositoryClone = previous })
	runGroupRepositoryClone = func(_ context.Context, _, gotDestination string) (gitwork.Updated, error) {
		require.Equal(t, destination, gotDestination)
		return gitwork.Updated{}, os.Mkdir(gotDestination, 0o755)
	}
	body, err := json.Marshal(map[string]any{
		"new_name": "copy", "no_clone_members": true,
		"repository_clone": map[string]any{
			"repository": "acme/repo", "transport": "https",
			"destination": destination, "attach": true,
		},
	})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	handleGroupClone(w, AsHumanPeer(httptest.NewRequest(http.MethodPost, "/v1/groups/source/clone", bytes.NewReader(body))), source)
	require.Equal(t, http.StatusOK, w.Code, "%s", w.Body.String())
	clone, err := db.GetAgentGroupByName("copy")
	require.NoError(t, err)
	require.NotNil(t, clone)
	assert.Equal(t, destination, clone.DefaultCwd)
	assert.Equal(t, "https://github.com/acme/repo", clone.AttachmentURL)
}

func TestDashboardCreateGroupClonesAndAttachesRepository(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	destination := filepath.Join(t.TempDir(), "new", "repo")
	previous := runGroupRepositoryClone
	t.Cleanup(func() { runGroupRepositoryClone = previous })
	runGroupRepositoryClone = func(_ context.Context, _, gotDestination string) (gitwork.Updated, error) {
		require.Equal(t, destination, gotDestination)
		return gitwork.Updated{}, os.Mkdir(gotDestination, 0o755)
	}
	body, err := json.Marshal(map[string]any{
		"name": "repo-team",
		"repository_clone": map[string]any{
			"repository": "github.com/acme/repo", "transport": "ssh",
			"destination": destination, "attach": true,
		},
	})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	serveDashboardGroups(w, dashboardRequest(http.MethodPost, "/api/groups", string(body)))
	require.Equal(t, http.StatusCreated, w.Code, "body=%s", w.Body.String())

	group, err := db.GetAgentGroupByName("repo-team")
	require.NoError(t, err)
	require.NotNil(t, group)
	assert.Equal(t, destination, group.DefaultCwd)
	assert.Equal(t, "https://github.com/acme/repo", group.AttachmentURL)
	assert.Equal(t, "acme/repo", group.AttachmentLabel)
}

func TestDashboardCreateGroupCloneFailureKeepsGroupUncreated(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	destination := filepath.Join(t.TempDir(), "missing-parent", "repo")
	previous := runGroupRepositoryClone
	t.Cleanup(func() { runGroupRepositoryClone = previous })
	runGroupRepositoryClone = func(context.Context, string, string) (gitwork.Updated, error) {
		return gitwork.Updated{}, errors.New("Permission denied (publickey).")
	}
	body, err := json.Marshal(map[string]any{
		"name": "failed-team",
		"repository_clone": map[string]any{
			"repository": "acme/repo", "transport": "ssh", "destination": destination,
		},
	})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	serveDashboardGroups(w, dashboardRequest(http.MethodPost, "/api/groups", string(body)))
	assert.Equal(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	assert.Contains(t, w.Body.String(), "Permission denied (publickey)")
	group, err := db.GetAgentGroupByName("failed-team")
	require.NoError(t, err)
	assert.Nil(t, group)
	_, err = os.Stat(filepath.Dir(destination))
	assert.NoError(t, err, "the clone parent is created automatically before git runs")
}

func TestDashboardCreateGroupValidatesParentBeforeCloning(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	destination := filepath.Join(t.TempDir(), "must-not-clone", "repo")
	previous := runGroupRepositoryClone
	t.Cleanup(func() { runGroupRepositoryClone = previous })
	cloneCalls := 0
	runGroupRepositoryClone = func(context.Context, string, string) (gitwork.Updated, error) {
		cloneCalls++
		return gitwork.Updated{}, nil
	}
	body, err := json.Marshal(map[string]any{
		"name": "orphan-risk", "parent": "missing-parent",
		"repository_clone": map[string]any{
			"repository": "github.com/acme/repo", "transport": "https", "destination": destination,
		},
	})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	serveDashboardGroups(w, dashboardRequest(http.MethodPost, "/api/groups", string(body)))
	assert.Equal(t, http.StatusNotFound, w.Code, "body=%s", w.Body.String())
	assert.Zero(t, cloneCalls)
	_, err = os.Stat(filepath.Dir(destination))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestTemplateInstantiateClonesBeforeCreatingGroup(t *testing.T) {
	setupTestDB(t)
	_, err := db.CreateGroupTemplate(&db.GroupTemplate{Name: "empty-template"})
	require.NoError(t, err)
	destination := filepath.Join(t.TempDir(), "template", "repo")
	previous := runGroupRepositoryClone
	t.Cleanup(func() { runGroupRepositoryClone = previous })
	runGroupRepositoryClone = func(_ context.Context, _, gotDestination string) (gitwork.Updated, error) {
		require.Equal(t, destination, gotDestination)
		return gitwork.Updated{}, os.Mkdir(gotDestination, 0o755)
	}
	body, err := json.Marshal(map[string]any{
		"group_name": "template-repo-team",
		"repository_clone": map[string]any{
			"repository": "acme/template-repo", "transport": "https",
			"destination": destination, "attach": true,
		},
	})
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/v1/templates/empty-template/instantiate", bytes.NewReader(body))
	r.SetPathValue("name", "empty-template")
	r = asDashboardHumanPeer(r)
	w := httptest.NewRecorder()
	handleTemplateInstantiate(w, r)
	require.Equal(t, http.StatusCreated, w.Code, "body=%s", w.Body.String())

	group, err := db.GetAgentGroupByName("template-repo-team")
	require.NoError(t, err)
	require.NotNil(t, group)
	assert.Equal(t, destination, group.DefaultCwd)
	assert.Equal(t, "https://github.com/acme/template-repo", group.AttachmentURL)
}
