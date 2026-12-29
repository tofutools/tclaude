package agentd_test

import (
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc/agentipctest"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitstore"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// asClientOf makes the client's own requests come to the daemon, as that agent's.
// It returns how many POSTs there were.
func asClientOf(t *testing.T, f *testharness.Flow, conv string) *int {
	t.Helper()
	socket := filepath.Join(agentipctest.ShortSocketDir(t), "s.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	count := new(int)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			*count++
		}
		f.Mux.ServeHTTP(w, agentd.AsAgentPeer(r, conv))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	t.Setenv(agentipc.SocketEnv, socket)
	return count
}

func objectsOf(repo string) string { return filepath.Join(repo, ".git", "objects") }

func borrowFrom(t *testing.T, repo string, others ...string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(objectsOf(repo), "info", "alternates"), []byte(strings.Join(others, "\n")+"\n"), 0o600))
}

// Scenario: a sandboxed agent wants a worktree of a repository that borrows
// objects, from one that borrows itself. Its tclaude shows link by link that it
// can read them, and the worktree is made. When it can't read one, none is.
func TestReadProof_WorktreeOfARepositoryThatBorrows(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const conv = "parent-rpwt-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", conv, harness.DefaultName, harness.ClaudeSandboxInherit)
	repo, parent := initRepoOnMain(t)
	middle, _ := initRepoOnMain(t)
	last, _ := initRepoOnMain(t)
	borrowFrom(t, repo, objectsOf(middle))
	borrowFrom(t, middle, objectsOf(last))

	prepare := func(branch string) (agentwire.WorktreePrepareResponse, error) {
		var resp agentwire.WorktreePrepareResponse
		err := agent.DaemonRequestWithWriteProof(http.MethodPost, "/v1/worktrees/prepare", func(token string) any {
			return agentwire.WorktreePrepareRequest{Repo: repo, Branch: branch, Base: "main", WriteProofToken: token}
		}, &resp, agentwire.DaemonOpts{})
		return resp, err
	}
	requests := asClientOf(t, f, conv)
	made, err := prepare("one")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(parent, "repo-one"), made.Path)
	assert.Equal(t, 4, *requests, "the write-proof, the two links, and it's made")

	// Somebody who isn't asked over the client sees what to do, and gets no name
	// of what the one that can't be read borrows from.
	body := map[string]any{"repo": repo, "branch": "two", "base": "main"}
	rec := agentReq(t, f, conv, http.MethodPost, "/v1/worktrees/prepare", body)
	assert.NotContains(t, rec.Body.String(), middle, "not before it has shown that it can write in the repository")
	write := decodeWriteProofChallenge(t, rec)
	answerChallenge(t, write)
	body["write_proof_token"] = write.WriteProof.Token
	rec = agentReq(t, f, conv, http.MethodPost, "/v1/worktrees/prepare", body)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	var question struct {
		Code, Error string
		ReadProof   agentwire.ReadProof `json:"read_proof"`
	}
	testharness.DecodeJSON(t, rec, &question)
	assert.Equal(t, agentwire.ReadProofRequiredCode, question.Code)
	assert.Contains(t, question.Error, "update tclaude")
	assert.Equal(t, []string{objectsOf(middle)}, question.ReadProof.Folders)
	assert.NotContains(t, rec.Body.String(), last)

	// A wrong answer isn't one, and a question is answered once.
	for range 2 {
		r := testharness.JSONRequest(t, http.MethodPost, "/v1/worktrees/prepare", body)
		r.Header.Set(agentwire.ReadProofHeader, question.ReadProof.Token+" "+strings.Repeat("00", 32))
		rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(r, conv))
		assert.Contains(t, rec.Body.String(), agentwire.ReadProofRequiredCode)
	}

	if os.Geteuid() != 0 {
		packs := filepath.Join(objectsOf(last), "pack")
		require.NoError(t, os.Chmod(packs, 0))
		t.Cleanup(func() { _ = os.Chmod(packs, 0o755) })
		_, err = prepare("two")
		require.ErrorContains(t, err, "borrows objects from "+objectsOf(last)+", which can't be read from here")
	}
	assert.NoDirExists(t, filepath.Join(parent, "repo-two"))
	assert.NotContains(t, worktree.BranchesIn(repo), "two")

	// One that is there is named, when what git says of it is the repository's own.
	there, err := prepare("one")
	require.NoError(t, err)
	assert.Equal(t, made.Path, there.Path)
	named, aside := filepath.Join(repo, ".git", "worktrees", "repo-one", "gitdir"), filepath.Join(t.TempDir(), "aside")
	require.NoError(t, os.Rename(named, aside))
	require.NoError(t, os.Symlink(aside, named))
	_, err = prepare("one")
	require.ErrorContains(t, err, "is a link that leads out of the git directory")
	require.NoError(t, os.Remove(named))
	require.NoError(t, os.Rename(aside, named))
}

// Scenario: an object folder that is a link isn't used, nor are such refs.
func TestReadProof_TheRepositorysOwnObjects(t *testing.T) {
	for _, name := range []string{"objects", "refs"} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("alpha")
			const conv = "parent-rpln-aaaa-bbbb-cccc-111111111111"
			haveSpawnCapableSandboxParent(t, f, "alpha", conv, harness.DefaultName, harness.ClaudeSandboxInherit)
			repo, parent := initRepoOnMain(t)
			other, _ := initRepoOnMain(t)
			at := filepath.Join(repo, ".git", name)
			require.NoError(t, os.RemoveAll(at))
			require.NoError(t, os.Symlink(filepath.Join(other, ".git", name), at))
			asClientOf(t, f, conv)
			err := agent.DaemonRequestWithWriteProof(http.MethodPost, "/v1/worktrees/prepare", func(token string) any {
				return agentwire.WorktreePrepareRequest{Repo: repo, Branch: "one", Base: "main", WriteProofToken: token}
			}, nil, agentwire.DaemonOpts{})
			require.ErrorContains(t, err, "leads out of the git directory")
			assert.NoDirExists(t, filepath.Join(parent, "repo-one"))
		})
	}
}

// Scenario: an agent works in a worktree that the daemon made for it, and wants
// another one, and a team with one each, starting from there. What it borrows is
// asked for there as well.
func TestReadProof_FromAWorktreeOfTheDaemons(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const conv = "parent-rpwd-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", conv, harness.DefaultName, harness.ClaudeSandboxInherit)
	require.NoError(t, db.GrantAgentPermission(conv, agentd.PermTemplatesUse, "test"))
	repo, parent := initRepoOnMain(t)
	other, _ := initRepoOnMain(t)
	borrowFrom(t, repo, objectsOf(other))
	asClientOf(t, f, conv)
	prepare := func(from, branch string) {
		t.Helper()
		require.NoError(t, agent.DaemonRequestWithWriteProof(http.MethodPost, "/v1/worktrees/prepare", func(token string) any {
			return agentwire.WorktreePrepareRequest{Repo: from, Branch: branch, Base: "main", WriteProofToken: token}
		}, nil, agentwire.DaemonOpts{}))
	}
	prepare(repo, "one")
	one := filepath.Join(parent, "repo-one")
	prepare(one, "two")
	assert.DirExists(t, filepath.Join(parent, "repo-one-two"))

	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates",
		map[string]any{"name": "pair", "agents": []map[string]any{{"name": "lead"}, {"name": "dev"}}}).Code)
	for group, from := range map[string]string{"first": repo, "second": one} {
		var done instantiateResult
		require.NoError(t, agent.DaemonRequestWithWriteProof(http.MethodPost, "/v1/templates/pair/instantiate", func(token string) any {
			return map[string]any{"group_name": group, "cwd": from, "write_proof_token": token, "per_agent_worktrees": map[string]any{
				"repo": from, "branch_prefix": group, "from_branch": "main", "worktree_as_cwd": true}}
		}, &done, agentwire.DaemonOpts{Timeout: time.Minute}))
		assert.Equal(t, 2, done.Spawned, "%+v", done.Agents)
	}
}

// Scenario: the operator approves such a request in the popup. The proofs that
// come after it don't ask them again.
func TestReadProof_KeepsTheOperatorsApproval(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const conv = "parent-rpap-aaaa-bbbb-cccc-111111111111"
	haveSpawnCapableSandboxParent(t, f, "alpha", conv, harness.DefaultName, harness.ClaudeSandboxInherit)
	_, err := db.RevokeAgentPermission(conv, agentd.PermGroupsMembersSpawn)
	require.NoError(t, err)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	asked, restore := agentd.StubCountingApprovalForTest(true)
	t.Cleanup(restore)
	repo, parent := initRepoOnMain(t)
	other, _ := initRepoOnMain(t)
	borrowFrom(t, repo, objectsOf(other))
	asClientOf(t, f, conv)
	var resp agentwire.WorktreePrepareResponse
	require.NoError(t, agent.DaemonRequestWithWriteProof(http.MethodPost, "/v1/worktrees/prepare", func(token string) any {
		return agentwire.WorktreePrepareRequest{Repo: repo, Branch: "one", Base: "main", WriteProofToken: token}
	}, &resp, agentwire.DaemonOpts{AskHuman: 30 * time.Second}))
	assert.Equal(t, filepath.Join(parent, "repo-one"), resp.Path)
	assert.Equal(t, int32(1), asked())
}

// Scenario: the operator says yes to one request of one agent. Whatever else is
// sent with the answer to its question asks them anew: another agent, another
// request, the same one twice, and the next one.
func TestReadProof_AnApprovalIsForOneRequest(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const conv, other = "parent-rpon-aaaa-bbbb-cccc-111111111111", "parent-rpot-aaaa-bbbb-cccc-222222222222"
	for _, c := range []string{conv, other} {
		haveSpawnCapableSandboxParent(t, f, "alpha", c, harness.DefaultName, harness.ClaudeSandboxInherit)
		_, err := db.RevokeAgentPermission(c, agentd.PermGroupsMembersSpawn)
		require.NoError(t, err)
	}
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	asked, restore := agentd.StubCountingApprovalForTest(true)
	t.Cleanup(restore)
	repo, _ := initRepoOnMain(t)
	lender, _ := initRepoOnMain(t)
	borrowFrom(t, repo, objectsOf(lender))

	type proofs struct{ write, read string }
	send := func(as, branch string, with proofs) *httptest.ResponseRecorder {
		t.Helper()
		body := map[string]any{"repo": repo, "branch": branch, "base": "main"}
		if with.write != "" {
			body["write_proof_token"] = with.write
		}
		r := testharness.JSONRequest(t, http.MethodPost, "/v1/worktrees/prepare", body)
		r.Header.Set("X-Tclaude-Ask-Human", "30s")
		r.Header.Set(agentwire.ReadProofHeader, with.read)
		return testharness.Serve(f.Mux, agentd.AsAgentPeer(r, as))
	}
	// approved has everything but the last step of a request that they said yes to.
	approved := func(branch string) proofs {
		t.Helper()
		before := asked()
		write := decodeWriteProofChallenge(t, send(conv, branch, proofs{}))
		answerChallenge(t, write)
		with := proofs{write: write.WriteProof.Token}
		var question struct {
			ReadProof agentwire.ReadProof `json:"read_proof"`
		}
		testharness.DecodeJSON(t, send(conv, branch, with), &question)
		seed, err := hex.DecodeString(question.ReadProof.Seed)
		require.NoError(t, err)
		require.Len(t, question.ReadProof.Folders, 1)
		sum, err := gitstore.Answer(t.Context(), question.ReadProof.Folders[0], seed)
		require.NoError(t, err)
		with.read = question.ReadProof.Token + " " + hex.EncodeToString(sum)
		require.Equal(t, before+1, asked())
		return with
	}

	with, before := approved("same"), asked()
	assert.Equal(t, http.StatusOK, send(conv, "same", with).Code)
	assert.Equal(t, before, asked())
	send(conv, "same", with)
	assert.Equal(t, before+1, asked(), "the next one")

	with, before = approved("agent"), asked()
	send(other, "agent", with)
	assert.Equal(t, before+1, asked(), "another agent")

	with, before = approved("request"), asked()
	send(conv, "another", with)
	assert.Equal(t, before+1, asked(), "another request")

	with, before = approved("twice"), asked()
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() { send(conv, "twice", with) })
	}
	both.Wait()
	assert.Equal(t, before+1, asked(), "the same at the same time")

	// With a yes to one request outstanding, a no to another one is a no.
	with = approved("yes")
	refuse, restoreNo := agentd.StubCountingApprovalForTest(false)
	assert.Equal(t, http.StatusForbidden, send(conv, "no", with).Code)
	assert.Equal(t, int32(1), refuse())
	restoreNo()
	assert.NotContains(t, worktree.BranchesIn(repo), "no")
}

// Scenario: fetch and push ask for it, too, before anything goes to the server. A
// question to the server alone needs no objects, so it doesn't.
func TestReadProof_GitProxy(t *testing.T) {
	f, rec := gitProxyWorld(t, []string{"github.com/tofutools/*"})
	haveLaunchedIn(t, gitProxyTestConv, rec.repoRoot, harness.DefaultName, harness.ClaudeSandboxInherit)
	other, _ := initRepoOnMain(t)
	require.NoError(t, os.MkdirAll(filepath.Join(objectsOf(rec.repoRoot), "info"), 0o755))
	borrowFrom(t, rec.repoRoot, objectsOf(other))
	for _, slug := range []string{agentd.PermGitRead, agentd.PermGitPush} {
		require.NoError(t, db.GrantAgentPermission(gitProxyTestConv, slug, "test"))
	}

	for _, verb := range []string{"fetch", "push"} {
		answer := gitProxyPost(t, f, "/v1/git/"+verb, map[string]any{})
		assert.Equal(t, http.StatusForbidden, answer.Code, answer.Body.String())
		assert.Contains(t, answer.Body.String(), agentwire.ReadProofRequiredCode)
	}
	assert.Empty(t, rec.networkCalls())
	assert.Equal(t, http.StatusOK, gitProxyPost(t, f, "/v1/git/ls-remote", map[string]any{}).Code)

	asClientOf(t, f, gitProxyTestConv)
	for _, verb := range []string{"fetch", "push"} {
		require.NoError(t, agentwire.DaemonRequest(http.MethodPost, "/v1/git/"+verb, map[string]any{}, nil, agentwire.DaemonOpts{}), verb)
	}
	assert.Len(t, rec.networkCalls(), 3)
}
