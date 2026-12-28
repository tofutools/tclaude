package agentd

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The files testonly_*.go hold what the flow tests in packages of their own (testdata/flowtest) need of
// agentd and no other code may use. Every function in them begins with onlyInTests, and
// TestTestOnlyNames fails when one doesn't, or when code that isn't a test uses a name of theirs.
//
// This one holds the names that get around a check: who is asking, what the operator answered, what
// this machine can do. testonly_limits.go holds those that move a limit.

// onlyInTests ends a program that isn't a test program.
func onlyInTests() {
	if !testing.Testing() {
		panic("agentd: this is only for tests")
	}
}

// BuildHandlerForTest exposes the production /v1 mux to flow tests in
// `package agentd_test`. The mux is identical to what serve() installs
// — minus the socket plumbing.
func BuildHandlerForTest() http.Handler {
	onlyInTests()
	return buildMux()
}

// AsHumanPeer attaches a synthetic peer context that classify() resolves
// to the human operator (classHuman) — modelling a CLI caller holding a
// valid operator token. All permission gates pass.
func AsHumanPeer(r *http.Request) *http.Request {
	onlyInTests()
	p := &peer{PID: 99999, HumanTokenValid: true}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// AsLinkedMachine marks a request as forwarded from a linked machine: by its operator with
// unrestricted trust ("trusted"), or under grants by its operator ("operator") or an agent of it
// ("agent").
func AsLinkedMachine(r *http.Request, who string) *http.Request {
	onlyInTests()
	ctx := context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)
	const machine = "machine-elsewhere"
	switch who {
	case "operator":
		ctx = context.WithValue(ctx, peerGrantKey{}, &peerGrantAuthority{peer: machine, principal: peerPrincipal(nil, machine)})
	case "agent":
		ctx = context.WithValue(ctx, peerGrantKey{}, &peerGrantAuthority{peer: machine,
			principal: peerPrincipal(&peerView{agent: &proto.PeerViewAgent{ID: "agt_elsewhere"}}, machine)})
	}
	return r.WithContext(ctx)
}

// AsRemoteLogin marks a request as the operator's from a phone or another computer, logged in
// until expires.
func AsRemoteLogin(r *http.Request, expires time.Time) *http.Request {
	onlyInTests()
	return r.WithContext(context.WithValue(r.Context(), remoteAuthedCtxKey{}, remoteAuthSession{ExpiresAt: expires}))
}

// PeerAgentViewHandlerForTest answers an agent of a linked machine, for the groups that its
// machine checked.
func PeerAgentViewHandlerForTest(instanceID, agentID, name string, groups ...string) http.Handler {
	onlyInTests()
	return peerViewHandlerFor(instanceID, &proto.PeerViewAgent{ID: agentID, Name: name, Groups: groups})
}

// AsUnconfirmedPeer attaches a synthetic peer that classify() resolves
// to classUnconfirmed — a caller with no Claude Code ancestor and no
// operator token. Fail-closed: every human-vs-agent gate refuses it.
func AsUnconfirmedPeer(r *http.Request) *http.Request {
	onlyInTests()
	p := &peer{PID: 99999}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// AsAgentPeer attaches a synthetic peer context that requirePermission
// resolves to convID. Default-permission lookups (config + DB) still
// run, so grants must be in place for the endpoint to succeed.
func AsAgentPeer(r *http.Request, convID string) *http.Request {
	onlyInTests()
	p := &peer{PID: 99999, HasClaudeAncestor: true, ConvID: convID}
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
}

// InstallBrokerProcTableTestDefaults turns off the whole-table process
// snapshot for the test binary and makes liveness follow the per-pid parent
// reader. Every identity test installs a synthetic tree over the per-pid
// readers; a real `ps` snapshot would resolve those synthetic pids against
// whatever host processes happen to hold the numbers. Called from TestMain.
func InstallBrokerProcTableTestDefaults() {
	onlyInTests()
	brokerProcSnapshot = func() map[int]procTableEntry { return nil }
	// Synthetic pids have no real process to read a start identity from;
	// every one reads as the same, unchanging process.
	brokerProcessStartIdentity = func(int) (string, time.Time, error) { return "test-start", time.Time{}, nil }
	readProcEntry = func(pid int) procTableEntry {
		return procTableEntry{ppid: procParent(pid), name: procName(pid)}
	}
	procAlive = func(pid int) bool { return pid > 0 && procParent(pid) != 0 }
}

// SetPopupBaseURLForTest overrides the popup base URL so flow tests
// can reach the X-Tclaude-Ask-Human escalation branch without binding
// a real loopback HTTP server. Returns a restore function tests can
// schedule via t.Cleanup.
func SetPopupBaseURLForTest(url string) func() {
	onlyInTests()
	prev := popupBaseURL
	popupBaseURL = url
	return func() { popupBaseURL = prev }
}

// ServePeerDashboardForTest serves a dashboard request as a fully trusted
// linked machine's operator makes it.
func ServePeerDashboardForTest(w http.ResponseWriter, r *http.Request) {
	onlyInTests()
	peerDashboardMux().ServeHTTP(w, r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)))
}

func BuildDashboardHandlerForTest() http.Handler {
	onlyInTests()
	initDashboardToken()
	mux := http.NewServeMux()
	registerDashboardRoutes(mux)
	// Wrap with auditRequests exactly as the production popup server does,
	// so flow tests exercise the dashboard audit-capture path too.
	return &dashTestHandler{inner: auditRequests(mux)}
}

// RegisterDashboardRoutesForTest exposes registerDashboardRoutes
// directly without the dashTestHandler cookie-injection wrapper. Lets
// flow tests prove that the dashboard's auth check actually refuses
// uncookied requests (rather than the test harness silently passing
// because it always injects a cookie).
func RegisterDashboardRoutesForTest(mux *http.ServeMux) {
	onlyInTests()
	initDashboardToken()
	registerDashboardRoutes(mux)
}

// SetTclaudeLayerHostAvailabilitiesForTest independently controls the
// interactive-pane and relay-free-server capability disclosures.
func SetTclaudeLayerHostAvailabilitiesForTest(
	interactive, server func() error,
) func() {
	onlyInTests()
	prev := tclaudeLayerHostAvailability
	prevServer := tclaudeLayerServerHostAvailability
	prevPresence := tclaudeLayerHostPresence
	prevServerPresence := tclaudeLayerServerHostPresence
	tclaudeLayerHostAvailability = interactive
	tclaudeLayerServerHostAvailability = server
	// The disclosure reads presence, the launch reads availability. A test
	// describing a host without the tooling must move both, or it would assert
	// a dashboard that contradicts the refusal on the same machine.
	tclaudeLayerHostPresence = interactive
	tclaudeLayerServerHostPresence = server
	resetSandboxImplHostProbeCache()
	return func() {
		tclaudeLayerHostAvailability = prev
		tclaudeLayerServerHostAvailability = prevServer
		tclaudeLayerHostPresence = prevPresence
		tclaudeLayerServerHostPresence = prevServerPresence
		resetSandboxImplHostProbeCache()
	}
}

// ResetApprovalsForTest clears the in-memory approval registry so a flow test
// that leaves a pending approval doesn't leak it into another test's snapshot
// (the registry is a package global). Handled history lives in each test's temp
// DB and is isolated there. Called from newFlow.
func ResetApprovalsForTest() {
	onlyInTests()
	approvals.mu.Lock()
	approvals.pending = map[string]*approvalRequest{}
	approvals.mu.Unlock()
}

// RegisterDaemonStagedAttachmentForTest makes path a file that the dashboard uploaded.
func RegisterDaemonStagedAttachmentForTest(path string) {
	onlyInTests()
	registerDaemonStagedAttachment(path)
}

type dashTestHandler struct{ inner http.Handler }

func (h *dashTestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	onlyInTests()
	if r.Header.Get("Cookie") == "" {
		r.AddCookie(&http.Cookie{
			Name:  dashboardCookieName,
			Value: dashboardSessionToken,
		})
	}
	if popupBaseURL != "" && r.Header.Get("Origin") == "" {
		r.Header.Set("Origin", popupBaseURL)
	}
	h.inner.ServeHTTP(w, r)
}

// CapturedApproval is what a stubbed popup showed the human.
type CapturedApproval struct{ Label, Body string }

// StubCapturingApprovalForTest answers popups with decision and records what
// each one showed. Returns the records and a restore function.
func StubCapturingApprovalForTest(decision bool) (*[]CapturedApproval, func()) {
	onlyInTests()
	prev := RequestHumanApprovalImpl
	captured := &[]CapturedApproval{}
	RequestHumanApprovalImpl = func(req *approvalRequest, _ string) bool {
		*captured = append(*captured, CapturedApproval{Label: req.bodyLabel, Body: req.bodyPreview})
		return decision
	}
	return captured, func() { RequestHumanApprovalImpl = prev }
}

// StubWaitingApprovalForTest makes each ask-human request wait until the
// returned answer func is called, as a real popup waits for the human. raised
// receives one value per request that reached the popup.
func StubWaitingApprovalForTest() (raised <-chan struct{}, answer func(), restore func()) {
	onlyInTests()
	prev := RequestHumanApprovalImpl
	reached := make(chan struct{}, maxPendingApprovals*2)
	answered := make(chan struct{})
	RequestHumanApprovalImpl = func(*approvalRequest, string) bool {
		reached <- struct{}{}
		<-answered
		return true
	}
	return reached, func() { close(answered) }, func() { RequestHumanApprovalImpl = prev }
}

// SetExternalDaemonPIDForTest changes which pid counts as the daemon in the
// external steward's managed check, returning the restore function.
func SetExternalDaemonPIDForTest(pid int) func() {
	onlyInTests()
	prev := externalDaemonPID
	externalDaemonPID = func() int { return pid }
	return func() { externalDaemonPID = prev }
}

// SetPushTransportForTest makes the push sender post with client and take
// subscriptions on hosts (a fake push service's) besides the real push
// services.
func SetPushTransportForTest(client *http.Client, hosts ...string) func() {
	onlyInTests()
	prevClient, prevHosts := pushHTTPClient, pushServiceHosts
	copied := *client
	pushHTTPClient = noRedirects(&copied)
	pushServiceHosts = append(slices.Clone(pushServiceHosts), hosts...)
	return func() { pushHTTPClient, pushServiceHosts = prevClient, prevHosts }
}

// ChatLinkToMachineForTest reports whether a link lets an agent here, or the operator with conv
// "", use the open channels of a group on another machine.
func ChatLinkToMachineForTest(t *testing.T, conv, slug, peer, remoteGroupID string) bool {
	onlyInTests()
	t.Helper()
	link, err := chatLinkToMachine(&http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/"}}, conv, slug, peer, remoteGroupID)
	if err != nil {
		t.Fatal(err)
	}
	return link != nil
}

// PeerViewPrincipalForTest is the agent that a view of another machine is asked for.
func PeerViewPrincipalForTest(ctx context.Context) *proto.PeerViewAgent {
	onlyInTests()
	return peerViewPrincipalFrom(ctx)
}

// RaiseApprovalForTest raises an agent's ask-human request as a gate site
// does and waits on it in the background, as the gate site's request does;
// the channel gets whether it was approved.
func RaiseApprovalForTest(id, perm, agentID, convID, title, targetGroup string, timeout time.Duration) <-chan bool {
	onlyInTests()
	req := &approvalRequest{id: id, perm: perm, agentID: agentID, convID: convID, convTitle: title, targetGroup: targetGroup,
		method: http.MethodPost, path: "/v1/test", createdAt: time.Now(), timeout: timeout,
		decision: make(chan approvalOutcome, 1), extend: make(chan time.Duration, 1)}
	done := make(chan bool, 1)
	go func() { done <- realRequestHumanApproval(req, "") }()
	return done
}

// StubCountingApprovalForTest swaps the human-approval popup with an immediate
// decision and returns a counter accessor plus restore function. It lets flow
// tests distinguish one logical approval from duplicate popup invocations
// without exporting approvalRequest.
func StubCountingApprovalForTest(decision bool) (func() int32, func()) {
	onlyInTests()
	prev := RequestHumanApprovalImpl
	var calls atomic.Int32
	RequestHumanApprovalImpl = func(*approvalRequest, string) bool {
		calls.Add(1)
		return decision
	}
	return calls.Load, func() { RequestHumanApprovalImpl = prev }
}

// SeedPRCachesForTest writes what the agent rows' forge reads would have
// cached for a pull request: its state and title, a CI summary of passed of
// total checks, and its review decision.
func SeedPRCachesForTest(rawURL, state, title string, passed, total int, decision string) {
	onlyInTests()
	now := time.Now()
	savePresentedPRCache(presentedPRCacheKey(rawURL), rawURL, presentedPRInfo{URL: rawURL, State: state, Title: title,
		FetchedAt: now, TitleCheckedAt: now}, now)
	checks := make([]prCheckRun, 0, total)
	for i := range total {
		bucket := "pass"
		if i >= passed {
			bucket = "fail"
		}
		checks = append(checks, prCheckRun{Name: "check-" + strconv.Itoa(i), Bucket: bucket})
	}
	savePRChecks(rawURL, prChecksInfo{PRState: state, Checks: checks, FetchedAt: now, Summary: summarizePRChecks(checks, now)})
	savePRReviewObservation(rawURL, prReviewObservation{Decision: decision}, now)
}

// SeedPRReviewerForTest stores that login approved the PR, on top of SeedPRCachesForTest.
func SeedPRReviewerForTest(rawURL, login string) {
	onlyInTests()
	savePRReviewObservation(rawURL, prReviewObservation{Decision: "approved", ReviewersFetched: true, Reviewers: []core.PrReviewer{{Login: login, State: "approved"}}}, time.Now())
}
