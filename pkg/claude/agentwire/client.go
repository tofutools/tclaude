package agentwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	tcommon "github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/common/termtext"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SocketPath is the well-known location for the tclaude agentd Unix socket.
// Mirrors agentd.SocketPath, which this package can't use: agentd imports it.
func SocketPath() string {
	return agentipc.ClientSocketPath()
}

var (
	clientOnce sync.Once
	cachedHTTP *http.Client
)

// HttpClient returns a singleton http.Client that dials agentd over its Unix
// socket. The hostname in URLs is ignored; current clients prefer the
// canonical path and can fall back to the legacy path during migration.
func HttpClient() *http.Client {
	clientOnce.Do(func() {
		cachedHTTP = newUnixSocketClient(10 * time.Second)
	})
	return cachedHTTP
}

// HttpClientWithTimeout builds a fresh http.Client with the given
// timeout. Used by requests that need longer-than-default timeouts
// (e.g. AskHuman-bearing requests waiting for a popup decision).
func HttpClientWithTimeout(timeout time.Duration) *http.Client {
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

type DaemonRetryPolicy struct {
	ConnectionBackoffs []time.Duration
	ServerBackoffs     []time.Duration
	Sleep              func(context.Context, time.Duration) error
	RetryMutations     bool
}

func DefaultRetryPolicy() DaemonRetryPolicy {
	return DaemonRetryPolicy{
		ConnectionBackoffs: connectionRetryBackoffs,
		ServerBackoffs:     serverRetryBackoffs,
		Sleep:              sleepContext,
		RetryMutations:     true,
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

// DaemonOpts configures one daemon request. Default-zero is fine.
type DaemonOpts struct {
	// AskHuman, when > 0, sends the X-Tclaude-Ask-Human header and
	// extends the per-request timeout so the daemon has room to wait
	// for a human-approval popup decision. Capped daemon-side at 300s.
	AskHuman time.Duration
	// TargetConv, when non-empty, sends the X-Tclaude-Target-Conv
	// header so endpoints that support the operator view (today:
	// /v1/inbox and /v1/messages/{id}) act on that conv-id instead of
	// the caller's own. Resolved daemon-side via agentwire.ResolveSelector,
	// so titles / prefixes work too.
	TargetConv string
	// Timeout, when > 0, overrides the default 10s client timeout for
	// this one request. Needed by slow endpoints — template
	// instantiation spawns a whole agent team and can run well past
	// 10s. Combined with AskHuman rather than overridden by it: the
	// popup wait happens in the daemon BEFORE the endpoint runs, so a
	// request that needs both waits for both.
	Timeout time.Duration
	// RetryOutput receives retry notices. Nil writes to the terminal's stderr. This is
	// primarily useful to callers that already expose an injectable stderr.
	RetryOutput io.Writer
	// NoRetry disables both connection and HTTP 5xx retries. Use it for
	// best-effort probes on latency-sensitive paths such as shell completion;
	// normal agent commands should retain the default restart-tolerant policy.
	NoRetry bool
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

// AttachCallerIdentity adds the caller's non-peer-credential identity inputs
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
func AttachCallerIdentity(req *http.Request) {
	if HasAgentHint() {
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
	if HasAgentHint() {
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

func HasAgentHint() bool {
	return agentipc.HasAgentHint()
}

// DaemonRequestImpl is the indirection point for DaemonRequest so CLI
// flow-tests can capture the body a `tclaude agent <verb>` invocation
// would have sent without standing up a real daemon. Production code
// paths use the default (the real Unix-socket transport in
// DaemonReq). Tests reassign with t.Cleanup to restore.
var DaemonRequestImpl = DaemonReq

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
		return ApprovalClientTimeout(opts.AskHuman) + opts.Timeout
	}
	return opts.Timeout
}

// ApprovalClientMargin is the headroom a client waiting on a human approval
// keeps past the wait it declared to the daemon. The daemon never lets the
// approval deadline, "+extend" included, run past that declared wait, so the
// margin only has to cover the daemon answering once it fires.
const ApprovalClientMargin = 30 * time.Second

// ApprovalClientTimeout is the client budget for a request whose daemon side
// blocks on a human for up to wait.
func ApprovalClientTimeout(wait time.Duration) time.Duration {
	return wait + ApprovalClientMargin
}

// DaemonReq sends the request, and shows the daemon what it asks to be shown; see
// ReadProof.
func DaemonReq(method, path string, in, out any, opts DaemonOpts) error {
	err := daemonReq(method, path, in, out, opts, "")
	for range maxReadProofs {
		proof, cannot := answerReadProof(err)
		if cannot != nil {
			return cannot
		}
		if proof == "" {
			break
		}
		err = daemonReq(method, path, in, out, opts, proof)
	}
	return err
}

func daemonReq(method, path string, in, out any, opts DaemonOpts, readProof string) error {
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
	AttachCallerIdentity(req)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if readProof != "" {
		req.Header.Set(ReadProofHeader, readProof)
	}
	client := HttpClient()
	if opts.AskHuman > 0 {
		req.Header.Set("X-Tclaude-Ask-Human", opts.AskHuman.String())
	}
	if budget := daemonClientTimeout(opts); budget > 0 {
		client = HttpClientWithTimeout(budget)
	}
	if opts.TargetConv != "" {
		req.Header.Set("X-Tclaude-Target-Conv", opts.TargetConv)
	}
	policy, err := RetryPolicyForRequest(client, req, RetryOutput(opts.RetryOutput))
	if err != nil {
		return err
	}
	if opts.NoRetry {
		policy.ConnectionBackoffs = nil
		policy.ServerBackoffs = nil
	}
	resp, err := DoDaemonRequest(client, req, RetryOutput(opts.RetryOutput), policy)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := DaemonResponseBytes(resp)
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

func RetryOutput(out io.Writer) io.Writer {
	if out != nil {
		return out
	}
	return termtext.Stderr
}

// DoDaemonRequest retries transient failures at the single shared agentd
// transport boundary. Connection failures get the full ~30 second backoff;
// HTTP 5xx replies get two retries. The budgets are independent so an agentd
// restart can move from 5xx shutdown responses to connection failures and
// still recover once the replacement daemon starts accepting requests.
func DoDaemonRequest(client *http.Client, req *http.Request, stderr io.Writer, policy DaemonRetryPolicy) (*http.Response, error) {
	if err := attachIdempotencyKey(req); err != nil {
		return nil, err
	}
	mutation := isMutatingRequest(req)
	canRetryConnection := !mutation || policy.RetryMutations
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
			if !canRetryConnection || !isConnectionFailure(err) || connectionRetries >= len(policy.ConnectionBackoffs) {
				return nil, err
			}
			delay := policy.ConnectionBackoffs[connectionRetries]
			connectionRetries++
			fmt.Fprintf(stderr, "agentd connection failed: %v; retrying in %s (%d/%d)\n",
				err, delay, connectionRetries, len(policy.ConnectionBackoffs))
			if err := policy.Sleep(req.Context(), delay); err != nil {
				return nil, err
			}
			continue
		}

		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			if !canRetryConnection || !isConnectionFailure(readErr) || connectionRetries >= len(policy.ConnectionBackoffs) {
				return nil, fmt.Errorf("read agentd response: %w", readErr)
			}
			delay := policy.ConnectionBackoffs[connectionRetries]
			connectionRetries++
			fmt.Fprintf(stderr, "agentd connection failed while reading response: %v; retrying in %s (%d/%d)\n",
				readErr, delay, connectionRetries, len(policy.ConnectionBackoffs))
			if err := policy.Sleep(req.Context(), delay); err != nil {
				return nil, err
			}
			continue
		}
		resp.Body = newBufferedDaemonBody(raw)
		resp.ContentLength = int64(len(raw))

		if resp.StatusCode < http.StatusInternalServerError || !canRetry5xx || serverRetries >= len(policy.ServerBackoffs) {
			return resp, nil
		}
		delay := policy.ServerBackoffs[serverRetries]
		serverRetries++
		fmt.Fprintf(stderr, "agentd returned HTTP %d; retrying in %s (%d/%d)\n",
			resp.StatusCode, delay, serverRetries, len(policy.ServerBackoffs))
		if err := policy.Sleep(req.Context(), delay); err != nil {
			return nil, err
		}
	}
}

func RetryPolicyForRequest(client *http.Client, req *http.Request, stderr io.Writer) (DaemonRetryPolicy, error) {
	policy := DefaultRetryPolicy()
	if !isMutatingRequest(req) {
		return policy, nil
	}
	supported, err := DaemonSupportsIdempotency(client, stderr)
	if err != nil {
		return policy, err
	}
	policy.RetryMutations = supported
	return policy, nil
}

func DaemonSupportsIdempotency(client *http.Client, stderr io.Writer) (bool, error) {
	req, err := http.NewRequest(http.MethodGet, "http://_/v1/info", nil)
	if err != nil {
		return false, err
	}
	AttachCallerIdentity(req)
	resp, err := DoDaemonRequest(client, req, stderr, DefaultRetryPolicy())
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := DaemonResponseBytes(resp)
	if readErr != nil {
		return false, fmt.Errorf("read agentd capabilities: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return false, DecodeDaemonError(resp.StatusCode, raw)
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

// DaemonResponseBytes transfers the retry loop's already-buffered response to
// callers without copying large raw downloads a second time.
func DaemonResponseBytes(resp *http.Response) ([]byte, error) {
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

// DecodeDaemonError builds a *DaemonError from a failed response,
// pulling the message + code out of the daemon's JSON error envelope.
func DecodeDaemonError(status int, raw []byte) error {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(raw, &e)
	return &DaemonError{Status: status, Code: e.Code, Msg: e.Error, Raw: raw}
}
