package agentd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// gitproxy_handlers.go holds the HTTP surface of `tclaude proxy git`. The
// hardening lives in gitproxy.go; this file is the request/response shape and
// the order of the gates.
//
// Every gate runs in the same order, and the order matters:
//
//  1. permission preflight — an unscoped grant is decided immediately; a
//     scoped grant is deferred until the normalized remote is known;
//  2. legacy operator-global policy, when configured;
//  3. the repo gate — daemon-recorded launch directory, no request parameter;
//  4. parameter validation — charset, length, no leading "-";
//  5. the remote gate — URL parse, allow-list, insteadOf fixed point;
//  6. the scoped permission decision against that exact normalized remote;
//  7. only then, a credentialed/network subprocess.
//
// Why the network reads are POST
//
// `ls-remote` and `fetch` are conceptually reads, but they SPEND THE
// OPERATOR'S CREDENTIAL against a remote host. The audit middleware records
// mutating methods only, and a credentialed outbound call is exactly the thing
// an operator should be able to review after the fact — so they are POSTs.
// `remotes` stays a GET: it is a purely local inspection that touches no
// network and uses no credential.

// maxGitProxyRequestBytes bounds a proxy request body before decoding. These
// bodies are a handful of short scalars; nothing legitimate approaches this.
const maxGitProxyRequestBytes = 16 * 1024

// gitProxyOutcome is the common tail of every proxied git response.
//
// The daemon returns HTTP 200 whenever it SUCCESSFULLY RAN the command, even
// when git itself failed: a non-fast-forward push is a real answer that the
// agent must read and act on, not a daemon error. ExitCode plus Stderr carry
// git's verdict verbatim, and the CLI exits non-zero on a non-zero ExitCode.
// A non-2xx from these routes therefore means the daemon refused or could not
// run the command at all.
type gitProxyOutcome struct {
	Repo      string `json:"repo"`
	Remote    string `json:"remote,omitempty"`
	RemoteRef string `json:"remote_ref,omitempty"`
	Branch    string `json:"branch,omitempty"`
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout,omitempty"`
	Stderr    string `json:"stderr,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	TimedOut  bool   `json:"timed_out,omitempty"`
	Note      string `json:"note,omitempty"` // from the proxy, not from git
}

type gitProxyRemoteView struct {
	Name       string `json:"name"`
	FetchURL   string `json:"fetch_url,omitempty"`
	PushURL    string `json:"push_url,omitempty"`
	RemoteRef  string `json:"remote_ref,omitempty"`
	Allowed    bool   `json:"allowed"`
	RefusedFor string `json:"refused_for,omitempty"`
}

type gitProxyRemotesResponse struct {
	// RepoPath is the FULL work-tree path, deliberately unlike gitProxyOutcome's
	// `repo` (a basename) and ghProxyOutcome's `repo` (an owner/repo slug).
	// Discovery is the one place the agent needs to see exactly which checkout
	// the daemon resolved, so it gets a distinct name rather than a third
	// meaning for the same one.
	RepoPath       string               `json:"repo_path"`
	Branch         string               `json:"branch,omitempty"`
	Remotes        []gitProxyRemoteView `json:"remotes"`
	AllowedRemotes []string             `json:"allowed_remotes"`
	ProtectedRefs  []string             `json:"protected_refs"`
	AllowForcePush bool                 `json:"allow_force_push"`
}

type gitProxyFetchRequest struct {
	Remote string `json:"remote,omitempty"`
	Branch string `json:"branch,omitempty"`
	Prune  bool   `json:"prune,omitempty"`
	Tags   bool   `json:"tags,omitempty"`
}

type gitProxyPushRequest struct {
	Remote         string `json:"remote,omitempty"`
	Branch         string `json:"branch,omitempty"`
	SetUpstream    bool   `json:"set_upstream,omitempty"`
	ForceWithLease bool   `json:"force_with_lease,omitempty"`
}

type gitProxyLsRemoteRequest struct {
	Remote  string `json:"remote,omitempty"`
	Heads   bool   `json:"heads,omitempty"`
	Tags    bool   `json:"tags,omitempty"`
	Pattern string `json:"pattern,omitempty"`
}

// defaultProxyRemote is used when a request names none. "origin" is the
// near-universal convention and keeping the default fixed (rather than
// inferring it from repo-local branch configuration) keeps the resolution
// predictable and auditable.
const defaultProxyRemote = "origin"

func remoteOrDefault(name string) string {
	if n := strings.TrimSpace(name); n != "" {
		return n
	}
	return defaultProxyRemote
}

// decodeGitProxyBody reads a bounded JSON body. An absent body is fine — every
// field of every proxy request has a usable default.
func decodeGitProxyBody(w http.ResponseWriter, r *http.Request, out any) bool {
	if err := decodeKeepingBody(w, r, maxGitProxyRequestBytes, out); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return false
	}
	return true
}

// preflightProxyPermission preserves the cheap refusal for ungranted callers
// while allowing a SCOPED grant to wait for the resolution step that gives it
// meaning — the local remote for the git and GitHub proxies, the effective team
// set for the Linear one. Without it, a scoped grant would be undecidable against
// the empty ActionContext available here and every call would fall through to an
// ask-human popup.
//
// deferred=true means the caller MUST finish the decision before any network
// touch or side effect: with requirePermission and a filled-in ActionContext
// (finishProxyPermission), or by resolving the scope into the gate the verb
// actually enforces (newLinearProxySession). Returning without doing either
// would be an unauthorized call.
func preflightProxyPermission(w http.ResponseWriter, r *http.Request, perm string) (convID string, deferred, ok bool) {
	p := peerFromContext(r.Context())
	if classify(p) == classAgent {
		v := resolvePermissionVerdictForRequest(r, p.ConvID, perm)
		if v.Resolution == permAllow && !evalPermissionScope(v, p.ConvID, ActionContext{}).Unscoped {
			state, err := db.AgentState(p.ConvID)
			if err != nil {
				writeError(w, http.StatusForbidden, "auth", "could not verify caller agent state")
				return "", false, false
			}
			if state == db.AgentStateRetired {
				writeError(w, http.StatusForbidden, "auth", "caller is a retired agent")
				return "", false, false
			}
			return p.ConvID, true, true
		}
	}
	convID, ok = requirePermission(w, r, perm)
	return convID, false, ok
}

func finishProxyPermission(w http.ResponseWriter, r *http.Request, convID, perm, remote string, deferred bool) bool {
	if !deferred {
		return true
	}
	authorizedConvID, ok := requirePermission(w, r, perm, ActionContext{Remote: remote})
	return ok && authorizedConvID == convID
}

// openRemoteProxy is the request prologue the git, GitHub and GitLab proxies
// share: POST only, the permission preflight, the bounded body decode, then
// open (every git-side gate, and the remote the request is about, read from
// the decoded body), then the final remote-scoped permission decision on that
// remote's key. All of it comes before a credential is spent.
func openRemoteProxy[S any](w http.ResponseWriter, r *http.Request, perm string, body any,
	open func(ctx context.Context, convID string, deferred bool) (S, string, *proxyFault),
) (S, bool) {
	var none S
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return none, false
	}
	convID, deferred, ok := preflightProxyPermission(w, r, perm)
	if !ok {
		return none, false
	}
	if body != nil && !decodeGitProxyBody(w, r, body) {
		return none, false
	}
	s, remoteKey, fault := open(r.Context(), convID, deferred)
	if fault != nil {
		writeProxyFault(w, fault)
		return none, false
	}
	if !finishProxyPermission(w, r, convID, perm, remoteKey, deferred) {
		return none, false
	}
	return s, true
}

// gitRemoteSession is a git proxy session with the remote it acts on.
type gitRemoteSession struct {
	s        *gitProxySession
	resolved resolvedRemote
}

// openGitRemoteProxy is openRemoteProxy for a git verb: the permission is
// judged on the remote's fetch URL, or its push URL for a push.
func openGitRemoteProxy(w http.ResponseWriter, r *http.Request, perm string, body any, remoteOf func() string, push bool) (
	*gitProxySession, resolvedRemote, bool,
) {
	open, ok := openRemoteProxy(w, r, perm, body, func(ctx context.Context, convID string, deferred bool) (gitRemoteSession, string, *proxyFault) {
		s, resolved, fault := openProxyRemote(ctx, convID, remoteOf(), deferred)
		if fault != nil {
			return gitRemoteSession{}, "", fault
		}
		key := resolved.FetchRef.Key()
		if push {
			key = resolved.PushRef.Key()
		}
		return gitRemoteSession{s, resolved}, key, nil
	})
	return open.s, open.resolved, ok
}

// handleGitProxyRemotes serves GET /v1/git/remotes — the "what can I reach
// from here" question an agent should ask before anything else.
//
// It is the one proxy route that touches no network, so it is deliberately
// informative about REFUSALS too: a remote that fails the allow-list is listed
// with the reason, so the agent can tell its human exactly what to add rather
// than guessing from a 403 on a later push.
func handleGitProxyRemotes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	convID, deferred, ok := preflightProxyPermission(w, r, PermGitRead)
	if !ok {
		return
	}
	ctx := r.Context()
	s, fault := newGitProxySession(ctx, convID, deferred)
	if fault != nil {
		writeProxyFault(w, fault)
		return
	}
	resp := gitProxyRemotesResponse{
		RepoPath:       s.repoRoot,
		Branch:         s.currentBranch(ctx),
		Remotes:        []gitProxyRemoteView{},
		AllowedRemotes: s.policy.AllowedRemotes,
		AllowForcePush: s.policy.AllowForcePush,
		ProtectedRefs:  []string{},
	}
	if s.policy.ProtectedRefs != nil {
		resp.ProtectedRefs = *s.policy.ProtectedRefs
	}
	var scopedVerdict *permVerdict
	if deferred {
		v := resolvePermissionVerdictForRequest(r, convID, PermGitRead)
		scopedVerdict = &v
	}
	for i, name := range splitNonEmptyLines(s.gitProbe(ctx, "remote")) {
		if i >= maxGitProxyRemotes {
			break
		}
		resp.Remotes = append(resp.Remotes, describeProxyRemote(ctx, s, name, convID, scopedVerdict))
	}
	writeJSON(w, http.StatusOK, resp)
}

// describeProxyRemote answers "could I use this remote?" for the listing.
//
// It deliberately runs the CHEAP half of the gate — the URLs and the allow-list
// — rather than the full resolveProxyRemote. This route is an unauthenticated-
// to-the-network local read that an agent may call freely, and running every
// gate for every remote would turn one GET into hundreds of subprocesses. The
// expensive checks (the config-family probes, the insteadOf fixed point) still
// run on the operation itself, which is the only place their answer matters.
//
// The consequence is honest and worth stating: a remote shown as allowed here
// can still be refused by an actual fetch or push, and the refusal will say
// why. The listing answers "is this remote on the allow-list", not "is this
// repository in a state the proxy will act on".
func describeProxyRemote(ctx context.Context, s *gitProxySession, name, convID string, scoped *permVerdict) gitProxyRemoteView {
	view := gitProxyRemoteView{Name: name}
	if validateRemoteName(name) != nil {
		// A remote whose own name we would refuse is reported rather than
		// hidden: the agent needs to know why it cannot use it.
		view.RefusedFor = "the remote name is outside the accepted charset"
		return view
	}
	fetchURLs, fault := s.remoteURLs(ctx, name, false)
	if fault != nil {
		view.RefusedFor = fault.Msg
		return view
	}
	if len(fetchURLs) == 0 {
		view.RefusedFor = "no URL is configured for this remote"
		return view
	}
	pushURLs, _ := s.remoteURLs(ctx, name, true)
	if len(pushURLs) == 0 {
		pushURLs = fetchURLs
	}
	// Only what is an address is shown, and without a login: git gives anything
	// that stands in its place.
	refs := map[string]remoteRef{}
	shown := func(addresses []string) (string, error) {
		out := make([]string, len(addresses))
		for i, address := range addresses {
			ref, err := parseRemoteURLFor(address, s.policy)
			if err != nil {
				return "", err
			}
			refs[address], out[i] = ref, withoutLogin(address)
		}
		return strings.Join(out, ", "), nil
	}
	fetch, err := shown(fetchURLs)
	push, pushErr := shown(pushURLs)
	if err = cmp.Or(err, pushErr); err != nil {
		view.RefusedFor = "not an address that the proxy can use: " + err.Error()
		return view
	}
	view.FetchURL, view.PushURL = fetch, push

	// Every configured URL must pass, not just the first — that asymmetry is
	// exactly what a second, unlisted url line would exploit.
	for _, raw := range append(append([]string{}, fetchURLs...), pushURLs...) {
		ref := refs[raw]
		if len(s.policy.AllowedRemotes) > 0 && !remoteAllowed(ref, s.policy.AllowedRemotes) {
			view.RefusedFor = fmt.Sprintf(
				"%s is not on the operator's allow-list (allowed: %s)",
				ref.Key(), strings.Join(s.policy.AllowedRemotes, ", "))
			return view
		}
		if view.RemoteRef == "" {
			view.RemoteRef = ref.Key()
		}
	}
	if scoped != nil {
		if !evalPermissionScope(*scoped, convID, ActionContext{Remote: view.RemoteRef}).Satisfied {
			view.RefusedFor = fmt.Sprintf("%s is outside this caller's proxy.git.read remote scope", view.RemoteRef)
			return view
		}
	}
	view.Allowed = true
	return view
}

// handleGitProxyLsRemote serves POST /v1/git/ls-remote — the cheapest
// credentialed round trip, and the one an agent should use to check whether a
// branch already exists on the remote.
func handleGitProxyLsRemote(w http.ResponseWriter, r *http.Request) {
	var body gitProxyLsRemoteRequest
	s, resolved, ok := openGitRemoteProxy(w, r, PermGitRead, &body, func() string { return body.Remote }, false)
	if !ok {
		return
	}
	ctx := r.Context()
	args := []string{"ls-remote", gitProxyUploadPack}
	if body.Heads {
		args = append(args, "--heads")
	}
	if body.Tags {
		args = append(args, "--tags")
	}
	// The validated URL, not the remote name — same reason as push: resolving a
	// name means reading the agent's config with the credential in hand.
	args = append(args, "--", resolved.FetchURL)
	if pattern := strings.TrimSpace(body.Pattern); pattern != "" {
		if fault := validateRefPattern(pattern); fault != nil {
			writeProxyFault(w, fault)
			return
		}
		args = append(args, pattern)
	}
	s.runIsolatedAndRespond(ctx, w, r, xferNoObjects, resolved, "", args, false)
}

// handleGitProxyFetch serves POST /v1/git/fetch. Fetch never updates the
// working tree, which is what keeps .gitattributes filter programs out of the
// daemon's blast radius — see the gitproxy.go header.
//
// Like push and ls-remote, the credentialed half runs from a daemon-owned
// transfer directory against the validated URL. Fetch needs more than they do
// to get there — its objects and refs have to end up in the agent's repository
// — and gitproxy_refs.go is that half.
func handleGitProxyFetch(w http.ResponseWriter, r *http.Request) {
	var body gitProxyFetchRequest
	s, resolved, ok := openGitRemoteProxy(w, r, PermGitRead, &body, func() string { return body.Remote }, false)
	if !ok {
		return
	}
	ctx := r.Context()
	branch := strings.TrimSpace(body.Branch)
	if branch != "" {
		if fault := validateBranchName(branch); fault != nil {
			writeProxyFault(w, fault)
			return
		}
	}
	if !s.requireObjects(w, r) {
		return
	}
	args := []string{"fetch", gitProxyUploadPack, "--no-recurse-submodules"}
	if body.Prune {
		args = append(args, "--prune")
	}
	// The validated URL and daemon-built refspecs, not the remote NAME: a name
	// means the fetching command has to read remote.<name>.url and
	// remote.<name>.fetch from the one file this design exists to stop
	// consulting.
	args = append(args, "--", resolved.FetchURL)
	args = append(args, fetchRefspecs(resolved.Name, branch, body.Tags)...)

	s.runFetchAndRespond(ctx, w, r, resolved, branch, args, body.Prune)
}

// handleGitProxyPush serves POST /v1/git/push — the only route that writes to
// a remote, and the only one behind the separate proxy.git.push slug.
func handleGitProxyPush(w http.ResponseWriter, r *http.Request) {
	var body gitProxyPushRequest
	s, resolved, ok := openGitRemoteProxy(w, r, PermGitPush, &body, func() string { return body.Remote }, true)
	if !ok {
		return
	}
	ctx := r.Context()

	branch := strings.TrimSpace(body.Branch)
	if branch == "" {
		branch = s.currentBranch(ctx)
		if branch == "" {
			writeError(w, http.StatusConflict, "detached_head",
				"this work tree is not on a branch (detached HEAD); check out a branch or name one explicitly")
			return
		}
	}
	if fault := validateBranchName(branch); fault != nil {
		writeProxyFault(w, fault)
		return
	}

	protected := []string{}
	if s.policy.ProtectedRefs != nil {
		protected = *s.policy.ProtectedRefs
	}
	if refProtected(branch, protected) {
		writeError(w, http.StatusForbidden, "protected_ref", fmt.Sprintf(
			"%q is an operator-protected branch; the proxy will not push to it. "+
				"Push a feature branch and open a pull request instead. "+
				"(Protected: %s — agent.git_proxy.protected_refs.)",
			branch, strings.Join(protected, ", ")))
		return
	}

	// The credentialed push runs from a DAEMON-OWNED git directory, not the
	// agent's repository — see gitProxyXfer. Everything below therefore has to
	// be resolved from the agent's repo FIRST, and then named explicitly, since
	// the pushing command can no longer look anything up for itself.
	sha, exit, ran := s.gitProbeStrict(ctx, "rev-parse", "--verify", "refs/heads/"+branch)
	if !ran || exit != 0 || sha == "" {
		writeError(w, http.StatusConflict, "unknown_branch",
			fmt.Sprintf("branch %q does not exist in this repository", branch))
		return
	}

	if !s.requireObjects(w, r) {
		return
	}
	args := []string{"push", gitProxyReceivePack, "--no-recurse-submodules"}
	if body.ForceWithLease {
		if !s.policy.AllowForcePush {
			writeError(w, http.StatusForbidden, "force_push_disabled",
				"force-pushing is disabled; the operator can enable it with "+
					"agent.git_proxy.allow_force_push")
			return
		}
		// A bare --force-with-lease compares against the remote-tracking ref of
		// the repository it runs in, and the transfer directory has none — it
		// would degrade to no protection at all. So the expected value is read
		// from the agent's own remote-tracking ref and stated explicitly, which
		// is both safe here and more precise than the bare form.
		lease, exit, ran := s.gitProbeStrict(ctx, "rev-parse", "--verify",
			"refs/remotes/"+resolved.Name+"/"+branch)
		if !ran || exit != 0 || lease == "" {
			writeError(w, http.StatusConflict, "no_lease_base",
				fmt.Sprintf("cannot force-with-lease: this repository has no "+
					"refs/remotes/%s/%s to lease against. Fetch first, so there is a known "+
					"remote state to refuse to overwrite.", resolved.Name, branch))
			return
		}
		args = append(args, "--force-with-lease=refs/heads/"+branch+":"+lease)
	}

	// The validated URL, spelled out. Not the remote NAME: a name means the
	// pushing command has to read remote.<name>.url from somewhere, and the
	// only place holding it is the file this design exists to stop consulting.
	args = append(args, "--", resolved.PushURL,
		fmt.Sprintf("%s:refs/heads/%s", sha, branch))

	note, fault := s.lfsFilesBeforePush(ctx, resolved, sha)
	if len(s.lfsSent) > 0 {
		// Now already: whatever follows, this went out.
		s.auditPush(r, fmt.Sprintf("remote=%s ref=%s not pushed", resolved.PushRef.Key(), branch))
	}
	if fault != nil {
		writeProxyFault(w, fault)
		return
	}
	s.note = note
	s.runIsolatedAndRespond(ctx, w, r, xferBorrowObjects, resolved, branch, args, body.SetUpstream)
}

// openProxyRemote runs gates 2, 3 and 5 for the routes that name a remote.
func openProxyRemote(ctx context.Context, convID, requestedRemote string, remoteScoped bool) (
	*gitProxySession, resolvedRemote, *proxyFault,
) {
	name := remoteOrDefault(requestedRemote)
	s, fault := newGitProxySession(ctx, convID, remoteScoped)
	if fault != nil {
		return nil, resolvedRemote{}, fault
	}
	resolved, fault := resolveProxyRemote(ctx, s, name)
	if fault != nil {
		return nil, resolvedRemote{}, fault
	}
	return s, resolved, nil
}

// currentBranch reports the branch the work tree is on, or "" when detached.
func (s *gitProxySession) currentBranch(ctx context.Context) string {
	branch := s.gitProbe(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if branch == "HEAD" {
		return ""
	}
	return branch
}

// runIsolatedAndRespond executes a CREDENTIALED command from a daemon-owned
// transfer directory, so the agent's repository configuration is out of scope
// for the one command that carries the operator's credential. See gitProxyXfer.
func (s *gitProxySession) runIsolatedAndRespond(
	ctx context.Context, w http.ResponseWriter, r *http.Request, mode xferObjectMode,
	remote resolvedRemote, branch string, args []string, setUpstream bool,
) {
	xfer, fault := newGitProxyXfer(ctx, s, mode)
	if fault != nil {
		writeProxyFault(w, fault)
		return
	}
	defer xfer.cleanup()

	runCtx, cancel := context.WithTimeout(ctx, gitProxyNetworkTimeout)
	defer cancel()
	res, err := xfer.git(runCtx, s, args...)
	if err != nil {
		writeError(w, http.StatusBadGateway, "git_failed", err.Error())
		return
	}
	// --set-upstream cannot come from the pushing command any more: it writes
	// branch.<name>.* into the repository it ran in, and that is deliberately
	// not the agent's. Do it afterwards, locally, on success — it needs no
	// credential, so it is not part of what the isolation protects.
	if res.ExitCode == 0 && setUpstream {
		xfer.setUpstream(ctx, s, remote.Name, branch)
	}
	s.respondWithOutcome(w, r, remote, remote.contacted(true).Key(), branch, res)
}

// runFetchAndRespond is the fetch equivalent of runIsolatedAndRespond, with the
// two extra steps a fetch needs to leave its results in the agent's repository:
// the transfer directory is seeded with the agent's refs before the credentialed
// command runs, and the refs it produced are imported afterwards. Objects need
// no step of their own — they were written straight into the agent's store. See
// gitproxy_refs.go.
func (s *gitProxySession) runFetchAndRespond(
	ctx context.Context, w http.ResponseWriter, r *http.Request,
	remote resolvedRemote, branch string, args []string, prune bool,
) {
	xfer, fault := newGitProxyXfer(ctx, s, xferShareObjects)
	if fault != nil {
		writeProxyFault(w, fault)
		return
	}
	defer xfer.cleanup()

	if fault := xfer.seedRefs(ctx, s, remote.Name); fault != nil {
		writeProxyFault(w, fault)
		return
	}

	runCtx, cancel := context.WithTimeout(ctx, gitProxyNetworkTimeout)
	defer cancel()
	res, err := xfer.git(runCtx, s, args...)
	if err != nil {
		writeError(w, http.StatusBadGateway, "git_failed", err.Error())
		return
	}
	contacted := remote.contacted(false).Key()

	// A KILLED fetch is the one case that is not imported. Its transfer
	// directory is in whatever state the signal left it, and a partial import
	// would have the agent's remote-tracking refs claim a state nothing
	// reached. Re-running is the answer, and git's own verdict says so.
	if res.TimedOut {
		s.respondWithOutcome(w, r, remote, contacted, branch, res)
		return
	}

	// A NON-ZERO EXIT is imported like any other. git fetch exits 1 when it
	// rejects SOME ref updates while the rest landed — `--tags` against a tag
	// the repository already holds is exactly that — and those other refs
	// really did move. Skipping the import there would strand every one of
	// them while handing the agent a summary that says they moved, and the
	// stranding would repeat on every subsequent fetch. A fetch that failed
	// outright needs no special case: it changed nothing in the transfer
	// directory, so the mirror finds nothing to do.
	imported, fault := xfer.importRefs(ctx, s, remote.Name, prune)
	if fault != nil {
		writeProxyFault(w, fault)
		return
	}
	// git's own verdict wins when it had one. An import that RAN and failed is
	// carried through the same way a rejected push is: the objects are in
	// place, so re-running the fetch is the cheap and correct response.
	if res.ExitCode == 0 {
		res.ExitCode = imported.ExitCode
	}
	res.Stderr = appendProxyLine(res.Stderr, imported.Stderr)
	if imported.ExitCode == 0 {
		res.Stderr = appendProxyLine(res.Stderr, imported.note())
	}
	s.respondWithOutcome(w, r, remote, contacted, branch, res)
}

// appendProxyLine joins two output fragments. Both sides are already bounded by
// the subprocess tail they came from, so the result is bounded too.
func appendProxyLine(existing, added string) string {
	if strings.TrimSpace(added) == "" {
		return existing
	}
	if strings.TrimSpace(existing) == "" {
		return added
	}
	return strings.TrimRight(existing, "\n") + "\n" + added
}

// respondWithOutcome records the safe audit detail and writes the response.
//
// contacted is passed in rather than derived, because it is not always the
// fetch URL: a remote with its own remote.<name>.pushurl reaches a different
// host on push, and both the audit row and the agent's outcome must name the
// one this command actually dialled.
func (s *gitProxySession) respondWithOutcome(
	w http.ResponseWriter, r *http.Request,
	remote resolvedRemote, contacted, branch string, res ProxyResult,
) {
	// Audit detail is a short, privacy-bounded diagnostic (audit.go): the
	// remote, the ref and the outcome — never output, never a credential.
	detail := fmt.Sprintf("remote=%s ref=%s", contacted, branch)
	if branch == "" {
		detail = "remote=" + contacted
	}
	s.auditPush(r, fmt.Sprintf("%s exit=%d", detail, res.ExitCode))
	writeJSON(w, http.StatusOK, gitProxyOutcome{
		Repo:      filepath.Base(s.repoRoot),
		Remote:    remote.Name,
		RemoteRef: contacted,
		Branch:    branch,
		ExitCode:  res.ExitCode,
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		Truncated: res.Truncated,
		TimedOut:  res.TimedOut,
		Note:      s.note,
	})
}

// setUpstream reproduces `git push -u` in the agent's own repository. Failure
// is not fatal: the push has already landed, and an unset upstream is a
// convenience the agent can fix itself.
func (x *gitProxyXfer) setUpstream(ctx context.Context, s *gitProxySession, remote, branch string) {
	probeCtx, cancel := contextWithProbeTimeout(ctx)
	defer cancel()
	own, fault := x.ownFolder(probeCtx, s)
	if fault != nil {
		slog.Warn("git proxy: could not set the upstream", "repo", s.repoRoot, "error", fault.Msg, "module", "agentd")
		return
	}
	defer func() { _ = own.Close() }()
	for _, kv := range [][2]string{
		{"branch." + branch + ".remote", remote},
		{"branch." + branch + ".merge", "refs/heads/" + branch},
	} {
		if err := own.SetConfig(probeCtx, kv[0], kv[1]); err != nil {
			slog.Warn("git proxy: could not set the upstream", "repo", s.repoRoot, "error", err, "module", "agentd")
			return
		}
	}
}

// validateRefPattern bounds the optional ls-remote ref pattern. It reaches
// argv as a positional, so the leading-"-" refusal is the load-bearing rule;
// the charset keeps it a ref glob rather than anything else.
func validateRefPattern(pattern string) *proxyFault {
	if len(pattern) > maxGitProxyRefLen {
		return faultf(400, "invalid_arg", "ref pattern is longer than %d characters", maxGitProxyRefLen)
	}
	if strings.HasPrefix(pattern, "-") {
		return faultf(400, "invalid_arg", "a ref pattern may not begin with '-'")
	}
	for _, r := range pattern {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.', r == '/', r == '*':
		default:
			return faultf(400, "invalid_arg",
				"ref pattern %q contains characters outside [A-Za-z0-9._/*-]", pattern)
		}
	}
	return nil
}
