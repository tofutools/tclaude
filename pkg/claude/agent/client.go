package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	tcommon "github.com/tofutools/tclaude/pkg/common"
)

// SocketPath is the well-known location for the tclaude agentd Unix socket.
// Mirrors agentd.SocketPath but lives here to avoid an import cycle —
// agentd already depends on agent for shared helpers, so agent can't depend
// on agentd in turn.
func SocketPath() string {
	return agentipc.ClientSocketPath()
}

var (
	clientOnce sync.Once
	cachedHTTP *http.Client
)

// httpClient returns a singleton http.Client that dials agentd over its Unix
// socket. The hostname in URLs is ignored; current clients prefer the
// canonical path and can fall back to the legacy path during migration.
func httpClient() *http.Client {
	clientOnce.Do(func() {
		cachedHTTP = newUnixSocketClient(10 * time.Second)
	})
	return cachedHTTP
}

// httpClientWithTimeout builds a fresh http.Client with the given
// timeout. Used by requests that need longer-than-default timeouts
// (e.g. AskHuman-bearing requests waiting for a popup decision).
func httpClientWithTimeout(timeout time.Duration) *http.Client {
	return newUnixSocketClient(timeout)
}

func newUnixSocketClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				var lastErr error
				for _, sock := range agentipc.ClientSocketPaths() {
					conn, err := d.DialContext(ctx, "unix", sock)
					if err == nil {
						return conn, nil
					}
					lastErr = err
				}
				return nil, lastErr
			},
		},
	}
}

// DaemonAvailableImpl is the indirection point for DaemonAvailable so
// CLI flow-tests can stand in a stub without binding a real Unix
// socket. Production code paths use realDaemonAvailable. Tests
// reassign with t.Cleanup to restore.
var DaemonAvailableImpl = realDaemonAvailable

// DaemonAvailable returns true if a tclaude agentd is reachable on the
// well-known socket. CLI commands route through the daemon; if it's not
// running, they exit with a clear error pointing the user at
// `tclaude agentd serve`. The direct-DB code paths still exist for
// tests, but production CLI invocations always go through the daemon.
func DaemonAvailable() bool { return DaemonAvailableImpl() }

func realDaemonAvailable() bool {
	for _, sock := range agentipc.ClientSocketPaths() {
		if sock == "" {
			continue
		}
		if _, err := os.Stat(sock); err != nil {
			continue
		}
		conn, err := net.DialTimeout("unix", sock, 250*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

// daemonRequiredMsg is the user-facing error when the CLI is invoked but
// the daemon isn't reachable. Centralised so the wording is consistent.
const daemonRequiredMsg = "tclaude agentd is not running.\n" +
	"Start it from a non-sandboxed shell with: tclaude agentd serve"

// daemonUnreachableMsg explains an unreachable daemon, naming the socket
// override when one is in force.
//
// An override short-circuits every fallback — ClientSocketPaths returns it
// ALONE — so name the path actually dialled and where it came from, rather
// than "not running". It never suggests unsetting or changing the variable,
// nor names another live socket: the override is how a sandbox or launch
// mode pins an agent to its own daemon, and an agent that followed such a
// hint would reach a different daemon (the operator's real one, from a
// sandbox). The fix is the operator's: start a daemon on the pinned socket or
// fix the launch that set it.
func daemonUnreachableMsg() string {
	override := agentipc.ExplicitSocketPath()
	if override == "" {
		return daemonRequiredMsg
	}
	return fmt.Sprintf("tclaude agentd is not reachable on %s,\n"+
		"which the %s environment variable pins it to.\n\n"+
		"The variable is set on purpose (a sandbox or launch mode chose this socket):\n"+
		"do not unset or change it to reach another daemon. If you are an agent, stop\n"+
		"and tell the operator. The operator can start a daemon on it from a\n"+
		"non-sandboxed shell with: tclaude agentd serve --socket %s",
		override, agentipc.SocketEnv, shellQuote(override))
}

// shellQuote renders s so a POSIX shell reproduces it as a single argument.
// The recovery command above is meant to be pasted, and a socket path holding a
// space or a metacharacter would otherwise be re-split into several arguments —
// silently naming a different socket than the one that failed. Paths needing
// nothing are returned bare so the common case stays readable.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\v\r\"'\\$`&;|<>()*?[]{}!#~^") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// RequireDaemonOrExit writes a clear "daemon not running" message to
// stderr and returns rcIOFailure if the daemon isn't reachable. CLI
// entry points use this as a precondition so we never silently fall
// back to direct DB writes — that path is for tests only and lets
// sandboxed agents bypass the daemon's auth gating if the socket
// happens to be down.
func RequireDaemonOrExit(stderr io.Writer) int {
	if waitForDaemon(stderr, DaemonAvailable, defaultRetryPolicy()) {
		return rcOK
	}
	fmt.Fprintln(stderr, "Error: "+daemonUnreachableMsg())
	return rcIOFailure
}

var (
	connectionRetryBackoffs = []time.Duration{
		time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
	}
	serverRetryBackoffs = []time.Duration{
		time.Second,
		2 * time.Second,
	}
)

type daemonRetryPolicy struct {
	connectionBackoffs []time.Duration
	serverBackoffs     []time.Duration
	sleep              func(context.Context, time.Duration) error
	retryMutations     bool
}

func defaultRetryPolicy() daemonRetryPolicy {
	return daemonRetryPolicy{
		connectionBackoffs: connectionRetryBackoffs,
		serverBackoffs:     serverRetryBackoffs,
		sleep:              sleepContext,
		retryMutations:     true,
	}
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func waitForDaemon(stderr io.Writer, available func() bool, policy daemonRetryPolicy) bool {
	if available() {
		return true
	}
	for i, delay := range policy.connectionBackoffs {
		fmt.Fprintf(stderr, "agentd is unavailable; retrying in %s (%d/%d)\n",
			delay, i+1, len(policy.connectionBackoffs))
		if err := policy.sleep(context.Background(), delay); err != nil {
			return false
		}
		if available() {
			return true
		}
	}
	return false
}

// daemonAskHumanHint is the ask-human hint agentd puts in a permission
// denial, phrased for API callers (agentd/identity.go askHumanHint).
const daemonAskHumanHint = "X-Tclaude-Ask-Human: <duration>"

// DaemonError represents a non-2xx response from the daemon. Callers can
// inspect Code to map back to CLI exit codes.
type DaemonError struct {
	Status int
	Code   string
	Msg    string
	Raw    []byte // the full response body (always set on a >= 400 reply)
}

func (e *DaemonError) Error() string {
	if e.Msg != "" {
		// A denial names the API's ask-human header; on the command line the
		// same thing is the --ask-human flag.
		return strings.ReplaceAll(e.Msg, daemonAskHumanHint, "--ask-human <duration>")
	}
	return fmt.Sprintf("agentd returned %d", e.Status)
}

// IsDangling reports whether this error carries the dangling-agent-entry
// signal (HTTP 409 + {"dangling":true}) the retire endpoint emits when
// the target enrollment has no resolvable conversation. Callers turn it
// into actionable guidance toward `tclaude agent delete` instead of the
// generic resolve error.
func (e *DaemonError) IsDangling() bool {
	if e == nil || e.Status != http.StatusConflict || len(e.Raw) == 0 {
		return false
	}
	var body struct {
		Dangling bool `json:"dangling"`
	}
	if err := json.Unmarshal(e.Raw, &body); err != nil {
		return false
	}
	return body.Dangling
}

// parseAskHumanFlag is the prologue of a command that takes --ask-human: a
// malformed value is an Error line and rcInvalidArg, and a set one says the
// command will wait for the human. rc is rcOK otherwise.
func parseAskHumanFlag(v string, stdout, stderr io.Writer) (time.Duration, int) {
	ask, err := ParseAskHuman(v)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 0, rcInvalidArg
	}
	if ask > 0 {
		fmt.Fprintf(stdout, "Waiting up to %s for human approval...\n", ask)
	}
	return ask, rcOK
}

// ParseAskHuman normalises a --ask-human flag value into a duration.
// Accepts: "" (no popup), bare integers (seconds), or Go duration
// strings ("30s", "2m"). Caps at 300s to match the daemon. Returns
// (0, error) on malformed input.
func ParseAskHuman(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		if d > 300*time.Second {
			d = 300 * time.Second
		}
		return d, nil
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		if n > 300 {
			n = 300
		}
		return time.Duration(n) * time.Second, nil
	}
	return 0, fmt.Errorf("invalid --ask-human value %q (use seconds like 30 or duration like 30s)", v)
}

// DaemonOpts configures one daemon request. Default-zero is fine.
type DaemonOpts struct {
	// AskHuman, when > 0, sends the X-Tclaude-Ask-Human header and
	// extends the per-request timeout so the daemon has room to wait
	// for a human-approval popup decision. Capped daemon-side at 300s.
	AskHuman time.Duration
	// TargetConv, when non-empty, sends the X-Tclaude-Target-Conv
	// header so endpoints that support the operator view (today:
	// /v1/inbox and /v1/messages/{id}) act on that conv-id instead of
	// the caller's own. Resolved daemon-side via agent.ResolveSelector,
	// so titles / prefixes work too.
	TargetConv string
	// Timeout, when > 0, overrides the default 10s client timeout for
	// this one request. Needed by slow endpoints — template
	// instantiation spawns a whole agent team and can run well past
	// 10s. Combined with AskHuman rather than overridden by it: the
	// popup wait happens in the daemon BEFORE the endpoint runs, so a
	// request that needs both waits for both.
	Timeout time.Duration
	// RetryOutput receives retry notices. Nil writes to cliStderr. This is
	// primarily useful to callers that already expose an injectable stderr.
	RetryOutput io.Writer
	// NoRetry disables both connection and HTTP 5xx retries. Use it for
	// best-effort probes on latency-sensitive paths such as shell completion;
	// normal agent commands should retain the default restart-tolerant policy.
	NoRetry bool
}

// DaemonGet performs a GET against the daemon and decodes the JSON body
// into out. Pass nil for out to ignore the response body.
//
// Routed through DaemonRequestImpl like DaemonRequest, so a CLI flow test
// can drive a read-only command against the real daemon mux without a
// live socket. Production behaviour is unchanged — the default impl is
// daemonReq.
func DaemonGet(path string, out any) error {
	return DaemonRequestImpl(http.MethodGet, path, nil, out, DaemonOpts{})
}

// DaemonPost performs a POST with a JSON body.
func DaemonPost(path string, in, out any) error {
	return daemonReq(http.MethodPost, path, in, out, DaemonOpts{})
}

// DaemonDelete performs a DELETE.
func DaemonDelete(path string, out any) error {
	return daemonReq(http.MethodDelete, path, nil, out, DaemonOpts{})
}

// DaemonPatch performs a PATCH with a JSON body.
func DaemonPatch(path string, in, out any) error {
	return daemonReq(http.MethodPatch, path, in, out, DaemonOpts{})
}

// HumanTokenHeader / HumanTokenEnvVar mirror agentd's humanTokenHeader /
// humanTokenEnvVar — the `agent` package cannot import `agentd` (import
// cycle), so the strings are duplicated here. Keep them in sync.
const (
	HumanTokenHeader     = "X-Tclaude-Human-Token"
	HumanTokenEnvVar     = "TCLAUDE_HUMAN_TOKEN"
	IdempotencyKeyHeader = "Idempotency-Key"
	RequestDigestHeader  = "X-Tclaude-Request-Digest"
)

// attachCallerIdentity adds the caller's non-peer-credential identity inputs
// to a daemon request. An explicit TCLAUDE_HUMAN_TOKEN wins; otherwise a
// non-agent-hinted process best-effort reads the persistent file fallback from
// tclaude's private data directory.
//
// Sandboxed agents cannot read that directory, so the fallback is a silent
// no-op for them. An unsandboxed agent may be able to read it, but such a
// process can already read all same-uid tclaude state; more importantly,
// agentd classifies a harness ancestor as an agent before considering this
// token, so attaching it can never promote an agent to the human operator.
//
// TCLAUDE_AGENT_HINT is deliberately advisory. It avoids a pointless private
// file read and lets agentd tailor identity-failure help, but agentd never
// trusts it for authorization.
func attachCallerIdentity(req *http.Request) {
	if hasAgentHint() {
		req.Header.Set(agentipc.AgentHintHeader, "1")
	}
	if sessionID := strings.TrimSpace(os.Getenv(agentipc.SessionIDEnvVar)); sessionID != "" {
		req.Header.Set(agentipc.SessionClaimHeader, sessionID)
	}
	if tok := OperatorToken(); tok != "" {
		req.Header.Set(HumanTokenHeader, tok)
	}
}

// OperatorToken returns the operator credential used by human CLI clients.
// An explicit TCLAUDE_HUMAN_TOKEN wins; otherwise a non-agent caller
// best-effort reads the persisted token. Standalone operator surfaces such as
// the remote terminal dashboard use the same resolution path as ordinary
// `tclaude agent` commands rather than growing a second token lookup.
func OperatorToken() string {
	if tok := strings.TrimSpace(os.Getenv(HumanTokenEnvVar)); tok != "" {
		return tok
	}
	if hasAgentHint() {
		return ""
	}
	path := tcommon.TclaudeStatePath("operator_token")
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func hasAgentHint() bool {
	return agentipc.HasAgentHint()
}

// DaemonRequestImpl is the indirection point for DaemonRequest so CLI
// flow-tests can capture the body a `tclaude agent <verb>` invocation
// would have sent without standing up a real daemon. Production code
// paths use the default (the real Unix-socket transport in
// daemonReq). Tests reassign with t.Cleanup to restore.
var DaemonRequestImpl = daemonReq

// DaemonRequest is the variadic-opts form. Use this from CLI commands
// that need to attach AskHuman.
func DaemonRequest(method, path string, in, out any, opts DaemonOpts) error {
	return DaemonRequestImpl(method, path, in, out, opts)
}

// daemonClientTimeout is the per-request client budget, or 0 for the default.
//
// The two waits ADD UP rather than replacing one another. The daemon resolves
// an --ask-human popup inside requirePermission and only THEN runs the
// endpoint, so a request that needs both spends both. Taking only the approval
// budget — which is what this did while it was a switch — hangs up on a
// slow-but-succeeding endpoint the moment someone passes --ask-human to it:
// the caller reports "the daemon did not answer" while the daemon finishes the
// work and files a response nobody will ever read. That is worst on exactly
// the endpoints the flag is most useful for, since those are the slow ones.
func daemonClientTimeout(opts DaemonOpts) time.Duration {
	if opts.AskHuman > 0 {
		// The popup can run to its full timeout, plus headroom for the daemon
		// to notice and answer.
		return approvalClientTimeout(opts.AskHuman) + opts.Timeout
	}
	return opts.Timeout
}

// approvalClientMargin is the headroom a client waiting on a human approval
// keeps past the wait it declared to the daemon. The daemon never lets the
// approval deadline, "+extend" included, run past that declared wait, so the
// margin only has to cover the daemon answering once it fires.
const approvalClientMargin = 30 * time.Second

// approvalClientTimeout is the client budget for a request whose daemon side
// blocks on a human for up to wait.
func approvalClientTimeout(wait time.Duration) time.Duration {
	return wait + approvalClientMargin
}

func daemonReq(method, path string, in, out any, opts DaemonOpts) error {
	var body io.Reader
	if in != nil {
		buf, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(buf)
	}
	url := "http://_" + path
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return err
	}
	attachCallerIdentity(req)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := httpClient()
	if opts.AskHuman > 0 {
		req.Header.Set("X-Tclaude-Ask-Human", opts.AskHuman.String())
	}
	if budget := daemonClientTimeout(opts); budget > 0 {
		client = httpClientWithTimeout(budget)
	}
	if opts.TargetConv != "" {
		req.Header.Set("X-Tclaude-Target-Conv", opts.TargetConv)
	}
	policy, err := retryPolicyForRequest(client, req, retryOutput(opts.RetryOutput))
	if err != nil {
		return err
	}
	if opts.NoRetry {
		policy.connectionBackoffs = nil
		policy.serverBackoffs = nil
	}
	resp, err := doDaemonRequest(client, req, retryOutput(opts.RetryOutput), policy)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := daemonResponseBytes(resp)
	if readErr != nil {
		return fmt.Errorf("read response body: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(raw, &e)
		return &DaemonError{Status: resp.StatusCode, Code: e.Code, Msg: e.Error, Raw: raw}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// daemonRawTimeout is the per-request timeout for the raw binary
// transfers (group export download / import upload). Generous: building
// an export or applying an import touches many .jsonl files and runs a
// multi-table transaction, well beyond the default JSON-call budget.
const daemonRawTimeout = 10 * time.Minute

// DaemonGetRawImpl is the indirection point for DaemonGetRaw, the same
// seam DaemonRequestImpl provides for the JSON transport: CLI tests
// reassign it (with t.Cleanup restoration) to serve canned daemon bytes
// without a real Unix-socket daemon.
var DaemonGetRawImpl = daemonGetRaw

// DaemonGetRaw performs a GET against the daemon and returns the raw
// response body plus its headers — used for downloads where the body
// must pass through unparsed: a group-export .zip, or a template export
// whose JSON the daemon owns the shape of. A >= 400 status is returned
// as a *DaemonError, its message decoded from the JSON error envelope
// the daemon writes on failure.
func DaemonGetRaw(path string) ([]byte, http.Header, error) {
	return DaemonGetRawImpl(path)
}

func daemonGetRaw(path string) ([]byte, http.Header, error) {
	return daemonGetRawWithOptions(path, DaemonOpts{})
}

// DaemonGetRawWithOptionsImpl is the seam for DaemonGetRawWithOptions, as
// DaemonGetRawImpl is for DaemonGetRaw.
var DaemonGetRawWithOptionsImpl = daemonGetRawWithOptions

// DaemonGetRawWithOptions is DaemonGetRaw with opts: an AskHuman turns a
// permission refusal into the operator's approval popup, as on the JSON
// transport. Like DaemonPostRawWithOptions it honours AskHuman and
// RetryOutput only; TargetConv, Timeout and NoRetry are not applied.
func DaemonGetRawWithOptions(path string, opts DaemonOpts) ([]byte, http.Header, error) {
	return DaemonGetRawWithOptionsImpl(path, opts)
}

// rawGetRequest builds a raw GET and the client to send it with.
func rawGetRequest(path string, opts DaemonOpts) (*http.Request, *http.Client, error) {
	req, err := http.NewRequest(http.MethodGet, "http://_"+path, nil)
	if err != nil {
		return nil, nil, err
	}
	attachCallerIdentity(req)
	client := httpClientWithTimeout(daemonRawTimeout)
	if opts.AskHuman > 0 {
		req.Header.Set("X-Tclaude-Ask-Human", opts.AskHuman.String())
		// Defensive: ParseAskHuman caps the popup well inside the raw budget.
		client = httpClientWithTimeout(max(daemonRawTimeout, approvalClientTimeout(opts.AskHuman)))
	}
	return req, client, nil
}

func daemonGetRawWithOptions(path string, opts DaemonOpts) ([]byte, http.Header, error) {
	req, client, err := rawGetRequest(path, opts)
	if err != nil {
		return nil, nil, err
	}
	resp, err := doDaemonRequest(client, req, retryOutput(opts.RetryOutput), defaultRetryPolicy())
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := daemonResponseBytes(resp)
	if readErr != nil {
		return nil, nil, fmt.Errorf("read response body: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return nil, nil, decodeDaemonError(resp.StatusCode, raw)
	}
	return raw, resp.Header, nil
}

// DaemonPostRaw performs a POST with a raw (non-JSON) request body —
// used to upload a group-export .zip — and decodes the JSON response
// into out (pass nil to ignore the response body).
func DaemonPostRaw(path, contentType string, body []byte, out any) error {
	return DaemonPostRawWithOptions(path, contentType, body, nil, out, DaemonOpts{})
}

// DaemonPostRawWithOptions is the configurable raw upload transport. Headers
// carry small metadata for binary endpoints; opts preserves the same ad-hoc
// human approval behavior as JSON commands.
func DaemonPostRawWithOptions(path, contentType string, body []byte, headers http.Header, out any, opts DaemonOpts) error {
	return DaemonPostRawWithOptionsImpl(path, contentType, body, headers, out, opts)
}

// DaemonPostRawWithOptionsImpl is the seam for DaemonPostRawWithOptions, as
// DaemonRequestImpl is for the JSON transport: CLI flow tests reassign it
// (with t.Cleanup restoration) to serve the upload from a test mux.
var DaemonPostRawWithOptionsImpl = daemonPostRawWithOptions

func daemonPostRawWithOptions(path, contentType string, body []byte, headers http.Header, out any, opts DaemonOpts) error {
	raw, _, err := daemonPostRawBytes(path, contentType, body, headers, opts)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// DaemonPostRawBytes is a raw POST whose reply is passed through unparsed,
// with its headers: a request for a rendered image (drawing-board export).
// Like DaemonPostRawWithOptions it honours AskHuman and RetryOutput only.
func DaemonPostRawBytes(path, contentType string, body []byte, opts DaemonOpts) ([]byte, http.Header, error) {
	return DaemonPostRawBytesImpl(path, contentType, body, nil, opts)
}

// DaemonPostRawBytesImpl is the seam for DaemonPostRawBytes.
var DaemonPostRawBytesImpl = daemonPostRawBytes

func daemonPostRawBytes(path, contentType string, body []byte, headers http.Header, opts DaemonOpts) ([]byte, http.Header, error) {
	req, err := http.NewRequest(http.MethodPost, "http://_"+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	return sendRawPost(req, contentType, headers, opts)
}

func sendRawPost(req *http.Request, contentType string, headers http.Header, opts DaemonOpts) ([]byte, http.Header, error) {
	attachCallerIdentity(req)
	req.Header.Set("Content-Type", contentType)
	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	client := httpClientWithTimeout(daemonRawTimeout)
	if opts.AskHuman > 0 {
		req.Header.Set("X-Tclaude-Ask-Human", opts.AskHuman.String())
		client = httpClientWithTimeout(max(daemonRawTimeout, approvalClientTimeout(opts.AskHuman)))
	}
	policy, err := retryPolicyForRequest(client, req, retryOutput(opts.RetryOutput))
	if err != nil {
		return nil, nil, err
	}
	resp, err := doDaemonRequest(client, req, retryOutput(opts.RetryOutput), policy)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := daemonResponseBytes(resp)
	if readErr != nil {
		return nil, nil, fmt.Errorf("read response body: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return nil, nil, decodeDaemonError(resp.StatusCode, raw)
	}
	return raw, resp.Header, nil
}

func retryOutput(out io.Writer) io.Writer {
	if out != nil {
		return out
	}
	return cliStderr
}

// doDaemonRequest retries transient failures at the single shared agentd
// transport boundary. Connection failures get the full ~30 second backoff;
// HTTP 5xx replies get two retries. The budgets are independent so an agentd
// restart can move from 5xx shutdown responses to connection failures and
// still recover once the replacement daemon starts accepting requests.
func doDaemonRequest(client *http.Client, req *http.Request, stderr io.Writer, policy daemonRetryPolicy) (*http.Response, error) {
	if err := attachIdempotencyKey(req); err != nil {
		return nil, err
	}
	mutation := isMutatingRequest(req)
	canRetryConnection := !mutation || policy.retryMutations
	canRetry5xx := !mutation
	connectionRetries := 0
	serverRetries := 0
	for {
		attempt, err := replayableRequest(req)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(attempt)
		if err != nil {
			if !canRetryConnection || !isConnectionFailure(err) || connectionRetries >= len(policy.connectionBackoffs) {
				return nil, err
			}
			delay := policy.connectionBackoffs[connectionRetries]
			connectionRetries++
			fmt.Fprintf(stderr, "agentd connection failed: %v; retrying in %s (%d/%d)\n",
				err, delay, connectionRetries, len(policy.connectionBackoffs))
			if err := policy.sleep(req.Context(), delay); err != nil {
				return nil, err
			}
			continue
		}

		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			if !canRetryConnection || !isConnectionFailure(readErr) || connectionRetries >= len(policy.connectionBackoffs) {
				return nil, fmt.Errorf("read agentd response: %w", readErr)
			}
			delay := policy.connectionBackoffs[connectionRetries]
			connectionRetries++
			fmt.Fprintf(stderr, "agentd connection failed while reading response: %v; retrying in %s (%d/%d)\n",
				readErr, delay, connectionRetries, len(policy.connectionBackoffs))
			if err := policy.sleep(req.Context(), delay); err != nil {
				return nil, err
			}
			continue
		}
		resp.Body = newBufferedDaemonBody(raw)
		resp.ContentLength = int64(len(raw))

		if resp.StatusCode < http.StatusInternalServerError || !canRetry5xx || serverRetries >= len(policy.serverBackoffs) {
			return resp, nil
		}
		delay := policy.serverBackoffs[serverRetries]
		serverRetries++
		fmt.Fprintf(stderr, "agentd returned HTTP %d; retrying in %s (%d/%d)\n",
			resp.StatusCode, delay, serverRetries, len(policy.serverBackoffs))
		if err := policy.sleep(req.Context(), delay); err != nil {
			return nil, err
		}
	}
}

func retryPolicyForRequest(client *http.Client, req *http.Request, stderr io.Writer) (daemonRetryPolicy, error) {
	policy := defaultRetryPolicy()
	if !isMutatingRequest(req) {
		return policy, nil
	}
	supported, err := daemonSupportsIdempotency(client, stderr)
	if err != nil {
		return policy, err
	}
	policy.retryMutations = supported
	return policy, nil
}

func daemonSupportsIdempotency(client *http.Client, stderr io.Writer) (bool, error) {
	req, err := http.NewRequest(http.MethodGet, "http://_/v1/info", nil)
	if err != nil {
		return false, err
	}
	attachCallerIdentity(req)
	resp, err := doDaemonRequest(client, req, stderr, defaultRetryPolicy())
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := daemonResponseBytes(resp)
	if readErr != nil {
		return false, fmt.Errorf("read agentd capabilities: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return false, decodeDaemonError(resp.StatusCode, raw)
	}
	var info struct {
		Idempotency string `json:"idempotency"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return false, fmt.Errorf("decode agentd capabilities: %w", err)
	}
	return info.Idempotency == "v1", nil
}

type bufferedDaemonBody struct {
	*bytes.Reader
	data []byte
}

func newBufferedDaemonBody(data []byte) *bufferedDaemonBody {
	return &bufferedDaemonBody{Reader: bytes.NewReader(data), data: data}
}

func (b *bufferedDaemonBody) Close() error { return nil }

// daemonResponseBytes transfers the retry loop's already-buffered response to
// callers without copying large raw downloads a second time.
func daemonResponseBytes(resp *http.Response) ([]byte, error) {
	if body, ok := resp.Body.(*bufferedDaemonBody); ok {
		return body.data, nil
	}
	return io.ReadAll(resp.Body)
}

func isMutatingRequest(req *http.Request) bool {
	switch req.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func attachIdempotencyKey(req *http.Request) error {
	if isMutatingRequest(req) {
		if req.Header.Get(IdempotencyKeyHeader) == "" {
			req.Header.Set(IdempotencyKeyHeader, uuid.NewString())
		}
		if req.Header.Get(RequestDigestHeader) != "" {
			return nil
		}
		h := sha256.New()
		_, _ = io.WriteString(h, req.Method+"\x00"+req.URL.RequestURI()+"\x00")
		if req.Body != nil {
			if req.GetBody == nil {
				return fmt.Errorf("agentd request body cannot be fingerprinted")
			}
			body, err := req.GetBody()
			if err != nil {
				return fmt.Errorf("fingerprint agentd request body: %w", err)
			}
			_, copyErr := io.Copy(h, body)
			_ = body.Close()
			if copyErr != nil {
				return fmt.Errorf("fingerprint agentd request body: %w", copyErr)
			}
		}
		req.Header.Set(RequestDigestHeader, fmt.Sprintf("%x", h.Sum(nil)))
	}
	return nil
}

// PrepareIdempotentRequest attaches the daemon's stable mutation identity to
// req. Alternate transports that reach the same /v1 handlers (the remote
// terminal dashboard, for example) use this before retrying a logical request
// so a committed mutation with a lost response cannot execute twice.
//
// The request body must be replayable (http.NewRequest provides GetBody for
// bytes.Reader/Buffer and strings.Reader). Read-only requests are unchanged.
func PrepareIdempotentRequest(req *http.Request) error {
	return attachIdempotencyKey(req)
}

func replayableRequest(req *http.Request) (*http.Request, error) {
	attempt := req.Clone(req.Context())
	if req.Body == nil {
		return attempt, nil
	}
	if req.GetBody == nil {
		return nil, fmt.Errorf("agentd request body cannot be replayed")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, fmt.Errorf("replay agentd request body: %w", err)
	}
	attempt.Body = body
	return attempt, nil
}

func isConnectionFailure(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ENOENT) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		switch opErr.Op {
		case "dial", "read", "write":
			return true
		}
	}
	return false
}

// decodeDaemonError builds a *DaemonError from a failed response,
// pulling the message + code out of the daemon's JSON error envelope.
func decodeDaemonError(status int, raw []byte) error {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(raw, &e)
	return &DaemonError{Status: status, Code: e.Code, Msg: e.Error, Raw: raw}
}

// The exit codes sibling command packages that speak to the same daemon
// (pkg/claude/proxy) need. Aliases of the unexported names in lookup.go rather
// than repeated literals, so the two spellings cannot drift apart.
//
// Only the three that have a consumer are exported; MapDaemonErrorToRC returns
// the others too, and they can be added here when something outside this
// package actually needs to name one.
const (
	RCOK         = rcOK
	RCInvalidArg = rcInvalidArg
	RCIOFailure  = rcIOFailure
)

// MapDaemonErrorToRC converts a DaemonError's code into the CLI's rc*
// exit codes. Unknown codes fall back to rcIOFailure so the user always
// sees a non-zero exit on failure.
func MapDaemonErrorToRC(err error) int {
	de, ok := err.(*DaemonError)
	if !ok {
		return rcIOFailure
	}
	switch de.Code {
	case "not_found", "route_not_found", "route_lease_not_found":
		return rcNotFound
	case "ambiguous":
		return rcAmbiguous
	case "invalid_arg", "route_invalid_argument", "route_invalid_name", "route_invalid_target", "route_invalid_transport", "route_group":
		return rcInvalidArg
	case "auth", "permission":
		return rcAuth
	default:
		// Every 403 is a refusal, whatever its code: the daemon understood the
		// request and will not do it for this caller. It is not an I/O
		// failure, so a caller can tell "not allowed" from "agentd is down".
		if de.Status == http.StatusForbidden {
			return rcAuth
		}
		return rcIOFailure
	}
}

// FreshReadPath opts into an authorized local endpoint's rate-limited cache escape hatch.
func FreshReadPath(path string, fresh bool) string {
	if !fresh {
		return path
	}
	if strings.Contains(path, "?") {
		return path + "&fresh=1"
	}
	return path + "?fresh=1"
}
