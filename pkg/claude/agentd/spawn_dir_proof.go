package agentd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// Spawn-dir write-proof — the launch-DIRECTORY half of the spawn sandbox
// guard. spawn_sandbox_guard.go stops an agent from minting a child with a
// looser sandbox MODE than its own; this file stops the remaining escape
// through the mode's anchor point: sandboxes grant write access rooted at
// the launch cwd, so an agent that picks the child's launch directory picks
// where that write access lands. Without a check, a parent whose own sandbox
// cannot touch /some/dir could spawn a child INTO /some/dir and use the
// child as its writable proxy there.
//
// The daemon cannot see the parent's sandbox policy (it is harness-specific,
// lives in settings files, and may not even exist for a raw caller), so
// instead the parent proves the capability directly: agentd hands out a
// single-use random token, the parent creates an empty file named after the
// token in every caller-selected launch/repository directory — a write its own
// sandbox must allow — and retries; agentd verifies the files exist, deletes
// them, and lets the spawn proceed. Sandbox-profile roots are authorized by
// policy-lineage containment instead: the right to write existing descendants
// does not imply the right to create a marker in the root itself.
// `tclaude agent spawn` runs inside the calling agent's
// sandbox, so it answers the challenge transparently; an agent whose sandbox
// forbids the write gets a clear refusal instead of an escape.
//
// Humans are exempt (they are the trust root everywhere else in agentd), as
// are parents whose launch is fully open (Claude `off`, Codex
// `danger-full-access` — they can already write anywhere), and spawns whose
// CHILD gets no write access at its cwd (Codex `read-only`). BOTH exemptions
// are read from the harness-builtin mode AND the sandbox implementation: a
// tclaude-layer launch records the same no-confinement mode while tclaude's own
// wall confines it, and a tclaude-layer child takes cwd write whatever its
// harness-native mode says.

const (
	// dirWriteProofCode is the error code of the 403 challenge response.
	// The CLI (pkg/claude/agent) and the flow-test harness key on it.
	dirWriteProofCode = "write_proof_required"

	// dirWriteProofFilePrefix + token is the proof file's name. Hidden
	// (dot-prefixed) because it is transient plumbing: agentd deletes it as
	// part of verification, and the CLI best-effort removes it on failure.
	dirWriteProofFilePrefix = clcommon.SpawnDirWriteProofPrefix

	// dirWriteProofMaxPerConv caps outstanding challenges per caller so a
	// looping agent cannot grow the challenge table unboundedly; minting
	// past the cap evicts the caller's oldest outstanding challenge.
	dirWriteProofMaxPerConv = 8
)

// dirWriteProofTTL is how long a minted challenge token stays valid. A var
// (not a const) so unit tests can exercise expiry without sleeping.
var dirWriteProofTTL = 2 * time.Minute

type dirWriteChallenge struct {
	// token is the daemon-minted token this challenge is stored under. The
	// proof filename is built from it rather than from the request's echo of
	// it, so paths the daemon creates or removes never carry request data.
	token   string
	convID  string
	dirs    []string // symlink-resolved, deduped, sorted
	expires time.Time
	// approvals are what the operator approved for this request.
	approvals requestApprovals
}

// requestApprovals are what the operator approved for one request: one for each
// popup. They go with it from proof to proof, but not for longer than until.
//
// They are only ever in one place: with the request that is being answered, or
// with the one question that it was answered with. So a yes is good for one
// request, also when it's sent twice at the same time, and when the answer is
// anything but a question, it's used up.
type requestApprovals struct {
	list  []writeProofApprovalContinuation
	until time.Time
}

// approvalsTime is enough for a request with every proof.
const approvalsTime = 5 * time.Minute

func approvalsOf(r *http.Request) requestApprovals {
	given, _ := r.Context().Value(writeProofApprovalContextKey{}).(requestApprovals)
	return given
}

func (a requestApprovals) has(c writeProofApprovalContinuation) bool {
	return slices.Contains(a.list, c) && time.Now().Before(a.until)
}

// approve notes it for the proofs that this request may still be asked for.
func (a requestApprovals) approve(r *http.Request, c writeProofApprovalContinuation) {
	if a.until.IsZero() {
		a.until = time.Now().Add(approvalsTime)
	}
	if !slices.Contains(a.list, c) {
		a.list = append(slices.Clone(a.list), c)
	}
	*r = *r.WithContext(context.WithValue(r.Context(), writeProofApprovalContextKey{}, a))
}

// writeProofApprovalContinuation carries a one-shot human approval across the
// write-proof challenge/retry handshake. The challenge is only minted after
// the first request has passed its permission gate. Binding the continuation
// to the caller, resolved authorization target, permission, endpoint, and
// canonical body (excluding only the proof token) lets the proved retry skip a
// duplicate popup without widening the approval to another operation.
type writeProofApprovalContinuation struct {
	perm        string
	authTarget  string
	method      string
	path        string
	rawQuery    string
	fingerprint [sha256.Size]byte
}

type writeProofApprovalContextKey struct{}

type humanApprovalContextKey struct{}

type humanApprovalContinuation struct {
	perm       string
	authTarget string
}

var (
	dirWriteChallengeMu sync.Mutex
	dirWriteChallenges  = map[string]dirWriteChallenge{}
)

// mintDirWriteChallenge registers a fresh single-use challenge for convID
// over the (already resolved) dirs and returns its token. "" on the
// crypto/rand failure path — callers turn that into a 500.
func mintDirWriteChallenge(convID string, dirs []string, approvals requestApprovals) string {
	token := newDirWriteProofToken()
	if token == "" {
		return ""
	}

	dirWriteChallengeMu.Lock()
	defer dirWriteChallengeMu.Unlock()
	now := time.Now()
	callerTokens := make([]string, 0, dirWriteProofMaxPerConv)
	for tok, ch := range dirWriteChallenges {
		if now.After(ch.expires) {
			delete(dirWriteChallenges, tok)
			continue
		}
		if ch.convID == convID {
			callerTokens = append(callerTokens, tok)
		}
	}
	if len(callerTokens) >= dirWriteProofMaxPerConv {
		oldest := callerTokens[0]
		for _, tok := range callerTokens[1:] {
			if dirWriteChallenges[tok].expires.Before(dirWriteChallenges[oldest].expires) {
				oldest = tok
			}
		}
		delete(dirWriteChallenges, oldest)
	}
	dirWriteChallenges[token] = dirWriteChallenge{
		token:     token,
		convID:    convID,
		dirs:      dirs,
		expires:   now.Add(dirWriteProofTTL),
		approvals: approvals,
	}
	return token
}

// dirWriteProofTokenRE is the shape newDirWriteProofToken mints: 16 random
// bytes, hex-encoded.
var dirWriteProofTokenRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newDirWriteProofToken() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

// markWriteProofHumanApproval annotates a request after the human approves it.
// If the handler subsequently emits a write-proof challenge, the challenge
// inherits this tightly scoped continuation. Non-proof-gated handlers simply
// ignore the annotation.
func markWriteProofHumanApproval(r *http.Request, perm, authTarget string) {
	markHumanApprovalContinuation(r, perm, authTarget)
	continuation, _, ok := writeProofContinuationForRequest(r, perm, authTarget)
	if !ok {
		return
	}
	approvalsOf(r).approve(r, *continuation)
}

// markHumanApprovalContinuation records that this exact in-flight operation
// was approved by the human. Unlike the write-proof continuation it never
// crosses requests, so it does not need to canonicalise or retain request body
// data. Repeated permission gates in the same handler consume this same
// audited trust-root signal.
func markHumanApprovalContinuation(r *http.Request, perm, authTarget string) {
	if r == nil {
		return
	}
	continuation := humanApprovalContinuation{perm: perm, authTarget: authTarget}
	*r = *r.WithContext(context.WithValue(r.Context(), humanApprovalContextKey{}, continuation))
}

func hasHumanApprovalContinuation(r *http.Request, perm, authTarget string) bool {
	if r == nil {
		return false
	}
	continuation, ok := r.Context().Value(humanApprovalContextKey{}).(humanApprovalContinuation)
	return ok && continuation.perm == perm && continuation.authTarget == authTarget
}

// operatorApprovedRequest says, after the gates, whether the operator approved this request of
// the agent's in the popup, for whichever permission it was asked.
func operatorApprovedRequest(r *http.Request, convID string) bool {
	continuation, ok := r.Context().Value(humanApprovalContextKey{}).(humanApprovalContinuation)
	return ok && continuation.authTarget == convID
}

// hasWriteProofApprovalContinuation reports whether this proved retry is the
// exact operation the human already approved before the daemon challenged for
// a proof. It takes the approval, see requestApprovals, and leaves the token: the
// proof gate later consumes and validates that and the files.
func hasWriteProofApprovalContinuation(r *http.Request, convID, perm, authTarget string) bool {
	if proofComesInHeader(r) && !approvalsWait(r.Header.Get(agentwire.WriteProofHeader), convID) {
		return false // before the whole file is read
	}
	continuation, token, ok := writeProofContinuationForRequest(r, perm, authTarget)
	if !ok {
		return false
	}
	if approvalsOf(r).has(*continuation) {
		return true // it's with the request already
	}
	approvals, ok := takeReadApprovals(r, convID, *continuation)
	if !ok {
		approvals, ok = takeWriteApprovals(token, convID, *continuation)
	}
	if !ok {
		return false
	}
	approvals.approve(r, *continuation)
	return true
}

// takeWriteApprovals takes the approvals from the question with the token, if
// this one is among them.
func takeWriteApprovals(token, convID string, c writeProofApprovalContinuation) (requestApprovals, bool) {
	dirWriteChallengeMu.Lock()
	defer dirWriteChallengeMu.Unlock()
	challenge, ok := dirWriteChallenges[token]
	if !ok || challenge.convID != convID || time.Now().After(challenge.expires) || !challenge.approvals.has(c) {
		return requestApprovals{}, false
	}
	approvals := challenge.approvals
	challenge.approvals = requestApprovals{}
	dirWriteChallenges[token] = challenge
	return approvals, true
}

// writeProofContinuationForRequest canonicalises a JSON request after removing
// only write_proof_token. The client adds that field between the challenge and
// proved retry; every human-visible/action-bearing field must remain identical.
// The body is restored byte-for-byte for the permission preview and handler.
func writeProofContinuationForRequest(r *http.Request, perm, authTarget string) (*writeProofApprovalContinuation, string, bool) {
	if r == nil || r.Body == nil {
		return nil, "", false
	}
	if proofComesInHeader(r) {
		return uploadContinuation(r, perm, authTarget)
	}
	// Proof-gated CLI operations use bounded JSON bodies. Do not inspect
	// streaming or non-JSON payloads here: permission gates also protect binary
	// attachment uploads, whose body must remain untouched until the endpoint's
	// own size/timeout-aware reader consumes it.
	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if (contentType != "application/json" && !strings.HasPrefix(contentType, "application/json;")) ||
		r.ContentLength < 0 || r.ContentLength > maxApprovalRestoreBody {
		return nil, "", false
	}
	original := r.Body
	body, err := io.ReadAll(io.LimitReader(original, maxApprovalRestoreBody+1))
	_ = original.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil || len(body) > maxApprovalRestoreBody {
		return nil, "", false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, "", false
	}
	token := ""
	if raw, ok := fields["write_proof_token"]; ok {
		if err := json.Unmarshal(raw, &token); err != nil {
			return nil, "", false
		}
		delete(fields, "write_proof_token")
	}
	canonical, err := json.Marshal(fields)
	if err != nil {
		return nil, "", false
	}
	return &writeProofApprovalContinuation{
		perm:        perm,
		authTarget:  authTarget,
		method:      r.Method,
		path:        r.URL.Path,
		rawQuery:    r.URL.RawQuery,
		fingerprint: sha256.Sum256(canonical),
	}, strings.TrimSpace(token), true
}

// proofComesInHeader: the request's body is a group to import, and the token of its write-proof
// is in agentwire.WriteProofHeader.
func proofComesInHeader(r *http.Request) bool {
	return r != nil && r.Method == http.MethodPost && r.URL.Path == "/v1/groups/import"
}

// approvalsWait: the question with this token is convID's and has approvals of the operator's.
func approvalsWait(token, convID string) bool {
	dirWriteChallengeMu.Lock()
	defer dirWriteChallengeMu.Unlock()
	challenge, ok := dirWriteChallenges[strings.TrimSpace(token)]
	return ok && challenge.convID == convID && time.Now().Before(challenge.expires) && len(challenge.approvals.list) > 0
}

// uploadContinuation is writeProofContinuationForRequest for such a request. What comes after it
// reads the file whole as well, and refuses one that is too large.
func uploadContinuation(r *http.Request, perm, authTarget string) (*writeProofApprovalContinuation, string, bool) {
	if r.ContentLength < 0 || r.ContentLength > maxImportArchiveBytes {
		return nil, "", false
	}
	original := r.Body
	body, err := io.ReadAll(io.LimitReader(original, r.ContentLength))
	if err != nil {
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), original))
		return nil, "", false
	}
	_ = original.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	return &writeProofApprovalContinuation{perm: perm, authTarget: authTarget, method: r.Method, path: r.URL.Path,
		rawQuery: r.URL.RawQuery, fingerprint: sha256.Sum256(body)}, strings.TrimSpace(r.Header.Get(agentwire.WriteProofHeader)), true
}

// decodeKeepingBody reads the request's JSON and leaves the body for what comes
// after it: an approval is for exactly this request, see
// writeProofContinuationForRequest.
func decodeKeepingBody(w http.ResponseWriter, r *http.Request, most int64, into any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, most))
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return json.NewDecoder(bytes.NewReader(raw)).Decode(into)
}

// dirWriteProofWaits: convID has shown with this token that it can write in dir,
// and requireDirWriteProof hasn't used it up yet.
func dirWriteProofWaits(convID, token, dir string) bool {
	dirWriteChallengeMu.Lock()
	challenge, found := dirWriteChallenges[strings.TrimSpace(token)]
	dirWriteChallengeMu.Unlock()
	if !found || challenge.convID != convID || time.Now().After(challenge.expires) {
		return false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || !slices.Contains(challenge.dirs, real) {
		return false
	}
	if len(daemonPreparedWorktreeDirs(convID, []string{real})) > 0 {
		return true // the daemon vouches for this one, and puts the file there itself
	}
	info, err := os.Lstat(filepath.Join(real, dirWriteProofFilePrefix+challenge.token))
	return err == nil && info.Mode().IsRegular()
}

// takeDirWriteChallenge consumes a token: every lookup removes it, so a
// token is good for exactly one verification attempt, successful or not.
func takeDirWriteChallenge(token string) (dirWriteChallenge, bool) {
	dirWriteChallengeMu.Lock()
	defer dirWriteChallengeMu.Unlock()
	ch, ok := dirWriteChallenges[token]
	if ok {
		delete(dirWriteChallenges, token)
	}
	return ch, ok
}

// resolveDirWriteProofDirs canonicalises the launch dirs a request names:
// blank (= inherit the daemon's own cwd) becomes the daemon's cwd, symlinks
// are resolved so the dir the proof is verified in is the dir the child
// actually launches in (a symlink swapped between challenge and spawn must
// not retarget the grant), then deduped and sorted. Returns the canonical
// set plus a raw→resolved mapping the caller uses to pin the spawn onto the
// verified paths.
func resolveDirWriteProofDirs(rawDirs []string) ([]string, map[string]string, error) {
	mapping := make(map[string]string, len(rawDirs))
	var resolved []string
	for _, raw := range rawDirs {
		dir := raw
		if strings.TrimSpace(dir) == "" {
			wd, err := os.Getwd()
			if err != nil {
				return nil, nil, fmt.Errorf("resolve daemon working directory: %v", err)
			}
			dir = wd
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve launch directory %s: %v", dir, err)
		}
		mapping[raw] = real
		if !slices.Contains(resolved, real) {
			resolved = append(resolved, real)
		}
	}
	slices.Sort(resolved)
	return resolved, mapping, nil
}

// dirWriteProofCallerExempt reports whether callerConvID is exempt from the
// write-proof: humans (empty / the dashboard sentinel) always, and agents whose
// own launch is fully open — they can already write everywhere the child could,
// so there is nothing to prove.
func dirWriteProofCallerExempt(callerConvID string) (bool, error) {
	if callerConvID == "" || callerConvID == dashboardGranter {
		return true, nil
	}
	parent, err := spawnLineageParentSandbox(callerConvID)
	if err != nil {
		return false, err
	}
	// The exemption is keyed off the confinement the parent's launch actually
	// has, not off its recorded mode (TCL-991). A tclaude-layer parent records
	// its harness's no-confinement mode while tclaude's own wall confines it, so
	// reading the mode alone exempted callers that cannot in fact write
	// everywhere the child could — which is the entire premise of the exemption.
	// Those callers now have to prove the write like any other confined agent.
	authority := lineageConfinementMode(parent)
	if parent.Harness == harness.DefaultName && authority == harness.ClaudeSandboxOff {
		return true, nil
	}
	if parent.Harness == harness.CodexName && authority == harness.SandboxDangerFull {
		return true, nil
	}
	if parent.Harness == harness.OpenCodeName && authority == harness.OpenCodeSandboxOff {
		return true, nil
	}
	return false, nil
}

// childSandboxGrantsDirWrite reports whether a child launched with the given
// harness/sandbox gets write access rooted at its launch directory — the
// grant the write-proof protects. Only Codex read-only confers none; every
// other mode either writes its cwd subtree (Codex workspace-write / managed
// profile, Claude on/inherit) or is fully open (gated by the lineage guard
// to fully-open parents, which are proof-exempt anyway).
//
// The IMPLEMENTATION is an input for the same reason it is on
// spawnUsesPinnedGitCommonDir below, and the omission here was a live
// write-permission escape (TCL-991). The mode this receives is the
// HARNESS-NATIVE one, which tclaude-layer does not force — so a child requested
// as Codex `read-only` under tclaude's own wall arrived spelled `read-only` and
// took the no-cwd-write exemption. That child is not read-only: a tclaude-layer
// launch puts cwd in its write dirs unconditionally (see launchWriteDirs in
// pkg/claude/session/sandbox_bwrap.go), plus the pinned Git dirs the very same
// spawn block computes. The caller therefore got writes in a directory it never
// proved it could write, by spelling the request `read-only`.
//
// Under tclaude's wall the harness-native mode says nothing about cwd write, so
// it is not consulted at all: every such launch takes the grant.
// An implementation that does not parse takes the grant too. The spawn path
// validates the field long before this gate, so an unparseable value here is
// not a live request shape — but the whole point of this function is that a
// missing classification must never skip the proof.
func childSandboxGrantsDirWrite(
	harnessName, mode, rawImplementation string,
) bool {
	implementation, err := sandboxpolicy.NormalizeImplementation(rawImplementation)
	if err != nil || implementation.UsesTclaudeLayer() {
		return true
	}
	switch harnessOrDefault(harnessName) {
	case harness.OpenCodeName:
		switch strings.TrimSpace(mode) {
		case harness.OpenCodeSandboxAccessControl, harness.OpenCodeSandboxTclaudeLayer, harness.OpenCodeSandboxOff:
			return true
		default:
			// Unknown OpenCode modes are rejected by the sandbox-lineage
			// guard. Be conservative here too: a missing classification must
			// never skip the write proof while the rejection path evolves.
			return true
		}
	case harness.CodexName:
		return strings.TrimSpace(mode) != harness.SandboxReadOnly
	default:
		return true
	}
}

// requireDirWriteProof gates a dir-granting request behind the write-proof.
//
// Returns (mapping, true) when the request may proceed: mapping is
// raw-dir → symlink-resolved dir for a verified proof (the caller MUST
// substitute these so the spawn is pinned to the verified paths), or nil for
// an exempt caller (no substitution, no behaviour change).
//
// Returns (nil, false) after writing the HTTP response itself: a 403
// challenge (code "write_proof_required", with token / filename / dirs for
// the client to act on), a 403 refusal when the proof file is missing, or a
// 400/500 on resolution errors.
func requireDirWriteProof(w http.ResponseWriter, r *http.Request, callerConvID, token string, rawDirs []string) (map[string]string, bool) {
	mapping, _, ok := requireDirWriteProofToken(w, r, callerConvID, token, rawDirs)
	return mapping, ok
}

// requireDirWriteProofToken is requireDirWriteProof that also returns the
// verified token: the daemon-held value of the challenge the request matched,
// not the request's echo of it ("" for an exempt caller). Callers that build
// marker paths from the token after verification use this one, so those paths
// visibly carry only daemon-minted data.
func requireDirWriteProofToken(w http.ResponseWriter, r *http.Request, callerConvID, token string, rawDirs []string) (map[string]string, string, bool) {
	exempt, err := dirWriteProofCallerExempt(callerConvID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "dir write-proof: "+err.Error())
		return nil, "", false
	}
	if exempt {
		return nil, "", true
	}
	resolved, mapping, err := resolveDirWriteProofDirs(rawDirs)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cwd", err.Error())
		return nil, "", false
	}
	// A worktree this daemon created for this very caller (POST
	// /v1/worktrees/prepare) is proved by construction: the caller proved the
	// repository to get it, and the daemon made the directory itself. The
	// caller usually cannot write there — the worktree sits beside the repo,
	// outside the caller's own sandbox — so the daemon plants that marker.
	vouched := daemonPreparedWorktreeDirs(callerConvID, resolved)
	token = strings.TrimSpace(token)
	if token == "" {
		writeDirWriteProofChallenge(w, r, callerConvID, resolved, vouched)
		return nil, "", false
	}
	ch, ok := takeDirWriteChallenge(token)
	if !ok || ch.convID != callerConvID || time.Now().After(ch.expires) ||
		!slices.Equal(ch.dirs, resolved) {
		// Unknown, expired, foreign, or dir-set-mismatched token — issue a
		// fresh challenge rather than leaking WHY the old one was refused.
		writeDirWriteProofChallenge(w, r, callerConvID, resolved, vouched)
		return nil, "", false
	}

	filename := dirWriteProofFilePrefix + ch.token
	planted, plantErr := plantVouchedDirWriteProofMarkers(filename, vouched)
	if plantErr != nil {
		writeError(w, http.StatusInternalServerError, "io", "dir write-proof: "+plantErr.Error())
		return nil, "", false
	}
	var missing []string
	for _, dir := range ch.dirs {
		path := filepath.Join(dir, filename)
		fi, statErr := os.Lstat(path)
		if statErr != nil || !fi.Mode().IsRegular() {
			missing = append(missing, dir)
			continue
		}
	}
	if len(missing) > 0 {
		for _, p := range planted {
			_ = os.Remove(p)
		}
		slog.Warn("spawn dir write-proof refused: proof file missing",
			"caller", short8(callerConvID), "dirs", strings.Join(missing, ","))
		writeError(w, http.StatusForbidden, "write_proof_failed", fmt.Sprintf(
			"write-permission proof file %s not found in: %s. Agent %s must itself be able "+
				"to create files in every caller-selected launch or repository directory; "+
				"its sandbox evidently does not allow writing there, so it may not launch an "+
				"agent there either. Pick a directory you can write to, or have a human do the spawn.",
			filename, strings.Join(missing, ", "), short8(callerConvID)))
		return nil, "", false
	}
	slog.Info("spawn dir write-proof verified",
		"caller", short8(callerConvID), "dirs", strings.Join(ch.dirs, ","))
	return mapping, ch.token, true
}

// reassertDirWriteProof re-verifies that each proof-verified dir is still the
// exact canonical path it was verified as: it must resolve to itself under
// EvalSymlinks (no symlink swapped into any component) and still be a
// directory. Called immediately before the spawn fork to close the window
// between HTTP-boundary verification and the child inheriting the cwd — a
// path swap performed after verification is refused here rather than launched
// into. Empty input (an exempt / unverified spawn) is a no-op.
func reassertDirWriteProof(dirs []string) *spawnFailure {
	for _, dir := range dirs {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return &spawnFailure{Status: http.StatusForbidden, Kind: "write_proof_failed", Msg: fmt.Sprintf(
				"launch directory %s changed after its write-proof was verified: %v", dir, err)}
		}
		if real != dir {
			return &spawnFailure{Status: http.StatusForbidden, Kind: "write_proof_failed", Msg: fmt.Sprintf(
				"launch directory %s was replaced by a symlink to %s after its write-proof "+
					"was verified; refusing to launch there", dir, real)}
		}
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() {
			return &spawnFailure{Status: http.StatusForbidden, Kind: "write_proof_failed", Msg: fmt.Sprintf(
				"launch directory %s is no longer a directory after its write-proof was verified", dir)}
		}
	}
	return nil
}

func canonicalizeRepositoryWriteDirs(dirs, proofDirs []string, proofToken string) ([]string, *spawnFailure) {
	proved := map[string]bool{}
	for _, dir := range proofDirs {
		proved[dir] = true
	}
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, &spawnFailure{Status: http.StatusForbidden, Kind: "write_proof_failed",
				Msg: fmt.Sprintf("repository write directory %s changed before launch: %v", dir, err)}
		}
		if strings.TrimSpace(proofToken) != "" && !proved[real] {
			return nil, &spawnFailure{Status: http.StatusForbidden, Kind: "write_proof_failed",
				Msg: fmt.Sprintf("repository write directory %s resolved to unproved path %s", dir, real)}
		}
		out = appendUniqueDirs(out, real)
	}
	return out, nil
}

func cleanupDirWriteProofMarkers(token string, dirs []string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	filename := dirWriteProofFilePrefix + token
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		_ = os.Remove(filepath.Join(dir, filename))
	}
}

func appendUniqueDirs(dirs []string, candidates ...string) []string {
	seen := make(map[string]bool, len(dirs)+len(candidates))
	for _, dir := range dirs {
		seen[dir] = true
	}
	for _, dir := range candidates {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	return dirs
}

func spawnGitCommonDir(harnessName, harnessBuiltinMode, sandboxImplementation, cwd string) (string, error) {
	if !spawnUsesPinnedGitCommonDir(harnessName, harnessBuiltinMode, sandboxImplementation) {
		return "", nil
	}
	return harness.GitCommonDir(cwd)
}

// spawnUsesPinnedGitCommonDir reports whether the child launch receives extra
// repository write paths derived from its Git common dir. Codex's managed
// profile consumes them through its generated permission profile; Claude Code
// consumes them through a per-session sandbox.filesystem.allowWrite overlay.
//
// It must answer for the wall that will ACTUALLY be built, which is why the
// implementation is an input rather than a decoration. When tclaude's own layer
// wraps the pane, session new derives the repository grants from the Claude
// `on` shape regardless of the harness-native mode (see gitWorktreeWriteDirs in
// pkg/claude/session/new.go) — so every such launch receives Git common/admin
// write paths whatever its harness. Reading the harness-native mode alone gets
// all three wrapped harnesses wrong, because tclaude-layer FORCES that mode to
// the harness's own no-inner-wall spelling: Claude `off`, Codex
// danger-full-access, Copilot `off`. Each of those falls outside the
// mode-keyed arms below, so a tclaude-layer child would take the grants without
// the daemon pinning them — and an unpinned grant is one the agent caller never
// proved it could write, which is exactly the write-permission escape the
// pairing described on defaultSiblingWorktreeTrust leans on.
//
// OpenCode is excluded on the same terms it is excluded from the mode arms:
// tclaude's layer confines its authoritative server rather than wrapping the
// pane, so it does not take this grant set (TclaudeLayerUsesServerBoundary).
func spawnUsesPinnedGitCommonDir(harnessName, harnessBuiltinMode, sandboxImplementation string) bool {
	name := harnessOrDefault(harnessName)
	if implementation, err := sandboxpolicy.NormalizeImplementation(
		sandboxImplementation,
	); err == nil && implementation.UsesTclaudeLayer() &&
		!session.TclaudeLayerUsesServerBoundary(name) {
		return true
	}
	switch name {
	case harness.CodexName:
		return strings.TrimSpace(harnessBuiltinMode) == harness.SandboxManagedProfile
	case harness.DefaultName:
		return strings.TrimSpace(harnessBuiltinMode) != harness.ClaudeSandboxOff
	case harness.OpenCodeName:
		return false
	default:
		return false
	}
}

// defaultSiblingWorktreeTrust reports whether cwd sits at the location
// AddWorktreeIn picks by default — a sibling <repo>-<branch> of the main
// worktree — and may therefore be pre-trusted without an explicit operator
// opt-in. It does double duty on the spawn path: it forces trust on for such a
// dir, AND it is the sole exemption that lets an AGENT-initiated spawn request
// trust_dir at all (see the trust_dir_restricted refusals in
// lifecycle_spawn_handler.go and lifecycle_spawn_execute.go).
//
// Read what this actually guarantees. IsDefaultSiblingWorktree verifies LAYOUT
// (naming, sibling position, a gitCommonDir resolved FROM cwd), not provenance
// — nothing records that tclaude created the checkout, and a hand-written .git
// file can point at a neighbouring repo and satisfy the predicate. The guard
// that makes this safe for an agent caller is therefore not this function
// alone but its pairing with the dir write-proof: an agent must prove write
// access to every path the child receives, which for a pinned Git common dir
// includes GitDir(cwd). For a genuine linked worktree that is
// <repo>/.git/worktrees/<name> (which `git worktree add` already required); for
// a forged one it is the whole neighbouring <repo>/.git, so forging is strictly
// HARDER than doing it legitimately. Keep that pairing in mind before narrowing
// the proven-dir set for any harness — this exemption leans on it.
//
// Gated on SupportsDirTrust rather than a harness name: both Claude Code and
// Codex block an unattended pane on a trust dialog for a fresh worktree. A
// harness with no trust store returns false — there is nothing to pre-trust.
func defaultSiblingWorktreeTrust(harnessName, cwd, gitCommonDir string) (bool, error) {
	h, err := harness.Resolve(harnessOrDefault(harnessName))
	if err != nil || !h.SupportsDirTrust() {
		return false, nil
	}
	if strings.TrimSpace(gitCommonDir) == "" {
		var err error
		gitCommonDir, err = harness.GitCommonDir(cwd)
		if err != nil {
			return false, err
		}
	}
	return harness.IsDefaultSiblingWorktree(cwd, gitCommonDir), nil
}

// requireTemplateDirWriteProof gates the template spawn surfaces (instantiate
// / deploy / reinforce) behind the dir write-proof for an AGENT caller. The
// whole cast shares one launch cwd, so proving it once covers every child; a
// shared worktree path and the per-agent-worktree repo are proven too when
// present. The directory the per-agent worktrees are created in is not: the
// daemon creates them itself, beside a repository the caller proved (see
// preparePerAgentCwdWriteProof). On a verified proof it returns the symlink-resolved cwd /
// worktree the caller must pin the cast to, and the verified (daemon-held)
// proof token. Humans and casts with no dir
// authority pass through unchanged (nil resolution). ok=false means it already
// wrote the HTTP response (a challenge, a refusal, or an error).
//
// Unlike handleGroupSpawn this does not skip read-only-child harnesses: a
// template roster mixes harnesses, and proving the shared launch dirs once is
// simpler and strictly safe. A caller that can write the dirs (the common
// "deploy into my project" case) clears it transparently via the CLI.
func requireTemplateDirWriteProof(w http.ResponseWriter, r *http.Request, caller, token, cwd, worktreePath, repo, codexGitCommonDir string) (resolvedCwd, resolvedWorktree, resolvedRepo, resolvedCodexGitCommonDir string, proofDirs []string, proofToken string, ok bool) {
	if caller == "" {
		return cwd, worktreePath, repo, codexGitCommonDir, nil, "", true
	}
	// Order fixed so the raw→resolved mapping keys are unambiguous.
	dirs := []string{cwd}
	if worktreePath != "" {
		dirs = append(dirs, worktreePath)
	}
	if repo != "" && repo != cwd && repo != worktreePath {
		dirs = append(dirs, repo)
	}
	dirs = appendUniqueDirs(dirs, spawnRepositoryWriteDirs(cwd, codexGitCommonDir, worktreePath)...)
	// The per-agent repository's own Git grants too: when it is not the cwd's
	// repository, or keeps its metadata outside itself (--separate-git-dir, a
	// linked-worktree source), the members' worktrees are granted that
	// metadata at launch, so it must be proved before any worktree is cut.
	if repo != "" {
		if repoCommon, err := harness.GitCommonDir(repo); err == nil && repoCommon != "" {
			dirs = appendUniqueDirs(dirs, harness.GitWorktreeWriteDirs(repo, repoCommon)...)
		}
	}
	resolved, verifiedToken, proofOK := requireDirWriteProofToken(w, r, caller, token, dirs)
	if !proofOK {
		return "", "", "", "", nil, "", false
	}
	if resolved == nil { // exempt caller (fully-open sandbox)
		return cwd, worktreePath, repo, codexGitCommonDir, nil, "", true
	}
	proofToken = verifiedToken
	resolvedCwd = cwd
	if v := resolved[cwd]; v != "" {
		resolvedCwd = v
	}
	resolvedWorktree = worktreePath
	if worktreePath != "" {
		if v := resolved[worktreePath]; v != "" {
			resolvedWorktree = v
		}
	}
	resolvedRepo = repo
	if repo != "" {
		if v := resolved[repo]; v != "" {
			resolvedRepo = v
		}
	}
	resolvedCodexGitCommonDir = codexGitCommonDir
	if codexGitCommonDir != "" {
		if v := resolved[codexGitCommonDir]; v != "" {
			resolvedCodexGitCommonDir = v
		}
	}
	seen := map[string]bool{}
	for _, raw := range dirs {
		v := raw
		if resolved[raw] != "" {
			v = resolved[raw]
		}
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		proofDirs = append(proofDirs, v)
	}
	return resolvedCwd, resolvedWorktree, resolvedRepo, resolvedCodexGitCommonDir, proofDirs, proofToken, true
}

// writeDirWriteProofChallenge mints a challenge and writes the 403 response
// that carries it. The body is self-describing on purpose: a raw caller (an
// LLM agent driving the HTTP API without the CLI) can read the instructions
// and answer the challenge without any other documentation.
//
// vouched names the dirs the daemon will mark itself (see
// daemonPreparedWorktreeDirs). They stay in the challenge's recorded dir set,
// so the retry must still name the same launch, but they are left out of the
// list the caller is told to write into.
func writeDirWriteProofChallenge(w http.ResponseWriter, r *http.Request, convID string, dirs, vouched []string) {
	token := mintDirWriteChallenge(convID, dirs, approvalsOf(r))
	if token == "" {
		writeError(w, http.StatusInternalServerError, "io", "dir write-proof: mint challenge token")
		return
	}
	callerDirs := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if !slices.Contains(vouched, dir) {
			callerDirs = append(callerDirs, dir)
		}
	}
	dirs = callerDirs
	filename := dirWriteProofFilePrefix + token
	with := fmt.Sprintf("write_proof_token=%q", token)
	if proofComesInHeader(r) {
		with = fmt.Sprintf("the header %s: %s", agentwire.WriteProofHeader, token)
	}
	if len(dirs) == 0 {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"code": dirWriteProofCode,
			"error": fmt.Sprintf(
				"write-permission proof required: every directory this request launches into was "+
					"created by tclaude for you, so there is nothing to write; retry the same request "+
					"with %s. The token is single-use and expires in %s.",
				with, dirWriteProofTTL),
			"write_proof": map[string]any{
				"token":    token,
				"filename": filename,
				"dirs":     []string{},
			},
		})
		return
	}
	writeJSON(w, http.StatusForbidden, map[string]any{
		"code": dirWriteProofCode,
		"error": fmt.Sprintf(
			"write-permission proof required: this request launches an agent with write access "+
				"under [%s], and the caller has not proven it can write there itself. Create an "+
				"empty file named %q in each of those directories (you must create it yourself, "+
				"from inside your own sandbox), then retry the same request with "+
				"%s. The token is single-use and expires in %s.",
			strings.Join(dirs, ", "), filename, with, dirWriteProofTTL),
		"write_proof": map[string]any{
			"token":    token,
			"filename": filename,
			"dirs":     dirs,
		},
	})
}

// plantVouchedDirWriteProofMarkers creates the proof file in each daemon-vouched
// dir, so everything downstream of verification (the marker check below, the
// child session's cwd guard, and marker cleanup) treats them like dirs the
// caller marked itself. It returns the paths it created.
func plantVouchedDirWriteProofMarkers(filename string, dirs []string) ([]string, error) {
	var planted []string
	for _, dir := range dirs {
		path := filepath.Join(dir, filename)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			for _, p := range planted {
				_ = os.Remove(p)
			}
			return nil, fmt.Errorf("mark daemon-prepared worktree %s: %v", dir, err)
		}
		_ = f.Close()
		planted = append(planted, path)
	}
	return planted, nil
}

// spawnRepositoryWriteDirs is the repository write grant a launch receives: the
// Git grants for its cwd and, when the launch is attached to a separate
// worktree (a template's per-agent or shared worktree that is not its cwd),
// that worktree and its own Git grants. Without the latter, a member whose cwd
// is elsewhere could not write the worktree it was assigned. Every entry is a
// directory the write-proof covers (caller-proved or daemon-vouched).
func spawnRepositoryWriteDirs(cwd, gitCommonDir, worktreePath string) []string {
	dirs := harness.GitWorktreeWriteDirs(cwd, gitCommonDir)
	wt := strings.TrimSpace(worktreePath)
	if wt == "" || wt == cwd {
		return dirs
	}
	wtCommon, err := harness.GitCommonDir(wt)
	if err != nil || wtCommon == "" {
		return dirs
	}
	dirs = appendUniqueDirs(dirs, wt)
	return appendUniqueDirs(dirs, harness.GitWorktreeWriteDirs(wt, wtCommon)...)
}
