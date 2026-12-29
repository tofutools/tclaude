package agentd_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const folderImporter = "importer-aaaa-bbbb-cccc-111111111111"

// importWithProof sends an import as an agent that answers the question for a proof.
func importWithProof(t *testing.T, send func(token string) *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	ch := decodeWriteProofChallenge(t, send(""))
	answerChallenge(t, ch)
	return send(ch.WriteProof.Token)
}

// haveImporter makes an agent that may import groups, in the given sandbox, and a group's file.
func haveImporter(t *testing.T, f *testharness.Flow, sandbox string) []byte {
	t.Helper()
	f.HaveGroup("home")
	f.HaveMember("home", folderImporter)
	haveLaunchedIn(t, folderImporter, f.World.HomeDir, harness.DefaultName, sandbox)
	require.NoError(t, db.GrantAgentPermission(folderImporter, agentd.PermGroupsImport, "test"))
	return confirmGroupArchive(t, "visiting")
}

func sendImport(f *testharness.Flow, archive []byte, path, into, as, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path+"?"+url.Values{"into": {into}, "as": {as}}.Encode(), bytes.NewReader(archive))
	r.Header.Set("Content-Type", "application/zip")
	r.Header.Set(agentwire.WriteProofHeader, token)
	return testharness.Serve(f.Mux, agentd.AsAgentPeer(r, folderImporter))
}

func requireNoGroup(t *testing.T, name string) {
	t.Helper()
	g, err := db.GetAgentGroupByName(name)
	require.NoError(t, err)
	require.Nil(t, g, "nothing is made")
}

// Scenario: an agent in a sandbox imports a group. The preview names the folder that it has to
// show. The import makes nothing before that, and then lands in the folder itself, also when a
// link led there.
func TestGroupImportFolder_AgentInASandboxShowsIt(t *testing.T) {
	f := newFlow(t)
	archive := haveImporter(t, f, harness.ClaudeSandboxInherit)
	dir := testutil.CanonicalTempDir(t)
	link := filepath.Join(testutil.CanonicalTempDir(t), "link")
	require.NoError(t, os.Symlink(dir, link))

	rec := sendImport(f, archive, "/v1/groups/import/inspect", link, "landed", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var insp struct {
		WriteProofDirs []string `json:"write_proof_dirs"`
		TargetDirError string   `json:"target_dir_error"`
	}
	testharness.DecodeJSON(t, rec, &insp)
	assert.Equal(t, []string{dir}, insp.WriteProofDirs)
	assert.Empty(t, insp.TargetDirError)

	ch := decodeWriteProofChallenge(t, sendImport(f, archive, "/v1/groups/import", link, "landed", ""))
	assert.Equal(t, []string{dir}, ch.WriteProof.Dirs)
	requireNoGroup(t, "landed")

	// The file isn't there, so the agent can't write there.
	rec = sendImport(f, archive, "/v1/groups/import", link, "landed", ch.WriteProof.Token)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "write_proof_failed")
	requireNoGroup(t, "landed")

	// A proof is for its folder.
	ch = decodeWriteProofChallenge(t, sendImport(f, archive, "/v1/groups/import", link, "landed", ""))
	answerChallenge(t, ch)
	other := testutil.CanonicalTempDir(t)
	again := decodeWriteProofChallenge(t, sendImport(f, archive, "/v1/groups/import", other, "landed", ch.WriteProof.Token))
	assert.Equal(t, []string{other}, again.WriteProof.Dirs)
	requireNoGroup(t, "landed")

	rec = importWithProof(t, func(token string) *httptest.ResponseRecorder {
		return sendImport(f, archive, "/v1/groups/import", link, "landed", token)
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var done struct {
		TargetDir string `json:"target_dir"`
	}
	testharness.DecodeJSON(t, rec, &done)
	assert.Equal(t, dir, done.TargetDir)
}

// Scenario: the CLI answers the question by itself, and leaves nothing in the folder.
func TestGroupImportFolder_TheCLIAnswers(t *testing.T) {
	f := newFlow(t)
	archive := haveImporter(t, f, harness.ClaudeSandboxInherit)
	repo, _ := initRepoOnMain(t)
	before, err := os.ReadDir(repo)
	require.NoError(t, err)
	asClientOf(t, f, folderImporter)
	path := "/v1/groups/import?" + url.Values{"into": {repo}, "as": {"landed"}}.Encode()
	require.NoError(t, agent.DaemonPostRawWithWriteProof(path, "application/zip", archive, nil))
	g, err := db.GetAgentGroupByName("landed")
	require.NoError(t, err)
	require.NotNil(t, g)
	after, err := os.ReadDir(repo)
	require.NoError(t, err)
	assert.Len(t, after, len(before))
}

// Scenario: the folder isn't there. The preview says so, and the import refuses it.
func TestGroupImportFolder_HasToBeThere(t *testing.T) {
	f := newFlow(t)
	archive := haveImporter(t, f, harness.ClaudeSandboxInherit)
	missing := filepath.Join(testutil.CanonicalTempDir(t), "missing")
	rec := sendImport(f, archive, "/v1/groups/import/inspect", missing, "landed", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "has to be there already")
	rec = sendImport(f, archive, "/v1/groups/import", missing, "landed", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "has to be there already")
	requireNoGroup(t, "landed")
}

// Scenario: an agent without a sandbox isn't asked.
func TestGroupImportFolder_WithoutASandbox(t *testing.T) {
	f := newFlow(t)
	archive := haveImporter(t, f, harness.ClaudeSandboxOff)
	dir := testutil.CanonicalTempDir(t)
	rec := sendImport(f, archive, "/v1/groups/import/inspect", dir, "landed", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "write_proof_dirs")
	rec = sendImport(f, archive, "/v1/groups/import", dir, "landed", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
