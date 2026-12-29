package agentd

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitstore"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// A repository can borrow objects from others (objects/info/alternates). When git
// works for an agent, it reads them in the ones that the agent can read itself.
// What its sandbox lets it read is the sandbox's to say, so the agent shows it:
// its tclaude calculates a sum over them, see gitstore and agentwire.ReadProof.
//
// As with the write-proof, people and agents without a sandbox aren't asked. Nor
// is anybody whose repository borrows nothing.

const (
	readProofTime = 2 * time.Minute
	// maxReadProofs are the open questions for one agent.
	maxReadProofs = 8
	// maxReadAnswers is more than one question has.
	maxReadAnswers = 32
	readSumTime    = 30 * time.Second
)

type readQuestion struct {
	convID  string
	seed    []byte
	objects string           // the repository's own folder
	shown   []string         // what was shown for it before, see gitstore.Paths
	asked   []gitstore.Store // in the order of the question
	expires time.Time
	// approvals are what the operator approved for this request; see
	// writeProofApprovalContinuation.
	approvals requestApprovals
}

var (
	readQuestionsMu sync.Mutex
	readQuestions   = map[string]readQuestion{}
	// readSums: these read much, so only two at a time.
	readSums = make(chan struct{}, 2)
)

// requireObjectsRead: the caller can read all that the repository, whose objects
// are in the folder objects, borrows from. That's a path without links, in a
// repository that is the caller's. The answer is what gitstore.View may
// use, nil for anything. Without one the response is written.
func requireObjectsRead(w http.ResponseWriter, r *http.Request, convID, objects string) (allowed []string, ok bool) {
	exempt, err := dirWriteProofCallerExempt(convID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "read proof: "+err.Error())
		return nil, false
	}
	if exempt {
		return nil, true
	}
	allowed = []string{}
	if question, sums, found := takeReadQuestion(r, convID); found && question.objects == objects {
		allowed = append(allowed, question.shown...)
		for i, store := range question.asked {
			if sum, err := readSum(r.Context(), store.Path, question.seed); err == nil && i < len(sums) && hmac.Equal(sum, sums[i]) {
				allowed = append(allowed, store.Path)
			}
		}
	}
	_, others, err := gitstore.Find(r.Context(), objects, allowed)
	if err != nil {
		writeError(w, http.StatusConflict, "repo_unresolved", err.Error())
		return nil, false
	}
	if len(others) == 0 {
		return allowed, true
	}
	seed, err := gitstore.Seed()
	token := newDirWriteProofToken()
	if err != nil || token == "" {
		writeError(w, http.StatusInternalServerError, "io", "read proof: no random numbers")
		return nil, false
	}
	putReadQuestion(token, readQuestion{convID: convID, seed: seed, objects: objects, shown: allowed, asked: others,
		expires: time.Now().Add(readProofTime), approvals: approvalsOf(r)})
	folders := make([]string, len(others))
	for i, store := range others {
		folders[i] = store.Named
	}
	writeJSON(w, http.StatusForbidden, map[string]any{
		"code": agentwire.ReadProofRequiredCode,
		// Seen only by those who can't answer, which is what to say to them.
		"error": fmt.Sprintf("this repository borrows objects from %s, and tclaude has to see that you can read there. "+
			"The tclaude that you call can't show it yet: update tclaude", strings.Join(folders, ", ")),
		"read_proof": agentwire.ReadProof{Token: token, Seed: hex.EncodeToString(seed), Folders: folders},
	})
	return nil, false
}

// requireRepositoryRead is requireObjectsRead for the repository whose root is,
// after its write-proof was shown: what a repository borrows from is told only to
// one who can write there. So without that it's nil, and requireDirWriteProof,
// which has to follow, asks for it. See borrowShown.
func requireRepositoryRead(w http.ResponseWriter, r *http.Request, convID, writeToken, root string) (allowed []string, ok bool) {
	if !dirWriteProofWaits(convID, writeToken, root) {
		return nil, true
	}
	common, err := repogit.Find(r.Context(), root)
	if err != nil {
		writeError(w, http.StatusConflict, "repo_unresolved", err.Error())
		return nil, false
	}
	if fault := refuseLinksOut(r.Context(), common); fault != nil {
		writeProxyFault(w, fault)
		return nil, false
	}
	gitDir := repogit.WorktreeDir(root, common)
	if gitDir != common {
		if fault := refuseLinksOut(r.Context(), canonicalProxyPath(gitDir)); fault != nil {
			writeProxyFault(w, fault)
			return nil, false
		}
	}
	if fault := requireOwnSettings(r.Context(), convID, root, gitDir, common); fault != nil {
		writeProxyFault(w, fault)
		return nil, false
	}
	return requireObjectsRead(w, r, convID, filepath.Join(common, "objects"))
}

// borrowShown: with a write-proof that was asked for (proved), requireRepositoryRead
// has had its say. Otherwise the response is written.
func borrowShown(w http.ResponseWriter, proved bool, allowed []string) bool {
	if proved && allowed == nil {
		writeError(w, http.StatusConflict, "repo_unresolved", "the proofs for this request came at the same time as another one's; ask again")
		return false
	}
	return true
}

func readSum(ctx context.Context, path string, seed []byte) ([]byte, error) {
	select {
	case readSums <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-readSums }()
	ctx, cancel := context.WithTimeout(ctx, readSumTime)
	defer cancel()
	return gitstore.Answer(ctx, path, seed)
}

func putReadQuestion(token string, question readQuestion) {
	readQuestionsMu.Lock()
	defer readQuestionsMu.Unlock()
	var theirs []string
	for at, q := range readQuestions {
		if time.Now().After(q.expires) {
			delete(readQuestions, at)
		} else if q.convID == question.convID {
			theirs = append(theirs, at)
		}
	}
	if len(theirs) >= maxReadProofs {
		delete(readQuestions, slices.MinFunc(theirs, func(a, b string) int {
			return readQuestions[a].expires.Compare(readQuestions[b].expires)
		}))
	}
	readQuestions[token] = question
}

// readAnswer is the token of the question that the request answers, and the
// answers.
func readAnswer(r *http.Request) (token string, sums [][]byte) {
	fields := strings.Fields(r.Header.Get(agentwire.ReadProofHeader))
	if len(fields) < 2 || len(fields) > maxReadAnswers {
		return "", nil
	}
	for _, field := range fields[1:] {
		sum, err := hex.DecodeString(field)
		if err != nil {
			return "", nil
		}
		sums = append(sums, sum)
	}
	return fields[0], sums
}

// takeReadQuestion is the question that the request answers, with the answers.
// It can be answered once.
func takeReadQuestion(r *http.Request, convID string) (readQuestion, [][]byte, bool) {
	token, sums := readAnswer(r)
	readQuestionsMu.Lock()
	defer readQuestionsMu.Unlock()
	question, found := readQuestions[token]
	if !found || question.convID != convID || time.Now().After(question.expires) {
		return readQuestion{}, nil, false
	}
	delete(readQuestions, token)
	return question, sums, true
}

// takeReadApprovals takes the approvals from the question that the request
// answers, if this one is among them.
func takeReadApprovals(r *http.Request, convID string, c writeProofApprovalContinuation) (requestApprovals, bool) {
	token, _ := readAnswer(r)
	readQuestionsMu.Lock()
	defer readQuestionsMu.Unlock()
	question, found := readQuestions[token]
	if !found || question.convID != convID || time.Now().After(question.expires) || !question.approvals.has(c) {
		return requestApprovals{}, false
	}
	approvals := question.approvals
	question.approvals = requestApprovals{}
	readQuestions[token] = question
	return approvals, true
}

// requireTemplateProofs are both proofs for a deployment, the one for reading for
// its worktrees, if it has some. Those of its later waves too: what was shown goes
// with it, and the repository is the one that was proved.
func requireTemplateProofs(w http.ResponseWriter, r *http.Request, convID, writeToken, cwd, worktreePath string, worktrees *db.WavePerAgentWorktrees, codexGitCommonDir string) (
	resolvedCwd, resolvedWorktree, resolvedCodexGitCommonDir string, proofDirs []string, proofToken string, ok bool,
) {
	var allowed []string
	if convID != "" && worktrees != nil {
		if allowed, ok = requireRepositoryRead(w, r, convID, writeToken, worktrees.Repo); !ok {
			return "", "", "", nil, "", false
		}
	}
	resolvedCwd, resolvedWorktree, repo, resolvedCodexGitCommonDir, proofDirs, proofToken, ok := requireTemplateDirWriteProof(w, r, convID, writeToken,
		cwd, worktreePath, templateRepoAnchor(worktrees), codexGitCommonDir)
	if !ok || worktrees != nil && !borrowShown(w, proofToken != "", allowed) {
		return "", "", "", nil, "", false
	}
	if worktrees != nil {
		worktrees.Repo = repo
		if allowed != nil {
			worktrees.Borrow = &allowed
		}
	}
	return resolvedCwd, resolvedWorktree, resolvedCodexGitCommonDir, proofDirs, proofToken, true
}
