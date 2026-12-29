package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
)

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
	if waitForDaemon(stderr, DaemonAvailable, agentwire.DefaultRetryPolicy()) {
		return rcOK
	}
	fmt.Fprintln(stderr, "Error: "+daemonUnreachableMsg())
	return rcIOFailure
}

func waitForDaemon(stderr io.Writer, available func() bool, policy agentwire.DaemonRetryPolicy) bool {
	if available() {
		return true
	}
	for i, delay := range policy.ConnectionBackoffs {
		fmt.Fprintf(stderr, "agentd is unavailable; retrying in %s (%d/%d)\n",
			delay, i+1, len(policy.ConnectionBackoffs))
		if err := policy.Sleep(context.Background(), delay); err != nil {
			return false
		}
		if available() {
			return true
		}
	}
	return false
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

// DaemonGet performs a GET against the daemon and decodes the JSON body
// into out. Pass nil for out to ignore the response body.
//
// Routed through agentwire.DaemonRequestImpl like agentwire.DaemonRequest, so a CLI flow test
// can drive a read-only command against the real daemon mux without a
// live socket. Production behaviour is unchanged — the default impl is
// agentwire.DaemonReq.
func DaemonGet(path string, out any) error {
	return agentwire.DaemonRequestImpl(http.MethodGet, path, nil, out, agentwire.DaemonOpts{})
}

// DaemonPost performs a POST with a JSON body.
func DaemonPost(path string, in, out any) error {
	return agentwire.DaemonReq(http.MethodPost, path, in, out, agentwire.DaemonOpts{})
}

// DaemonDelete performs a DELETE.
func DaemonDelete(path string, out any) error {
	return agentwire.DaemonReq(http.MethodDelete, path, nil, out, agentwire.DaemonOpts{})
}

// daemonRawTimeout is the per-request timeout for the raw binary
// transfers (group export download / import upload). Generous: building
// an export or applying an import touches many .jsonl files and runs a
// multi-table transaction, well beyond the default JSON-call budget.
const daemonRawTimeout = 10 * time.Minute

// DaemonGetRawImpl is the indirection point for DaemonGetRaw, the same
// seam agentwire.DaemonRequestImpl provides for the JSON transport: CLI tests
// reassign it (with t.Cleanup restoration) to serve canned daemon bytes
// without a real Unix-socket daemon.
var DaemonGetRawImpl = daemonGetRaw

// DaemonGetRaw performs a GET against the daemon and returns the raw
// response body plus its headers — used for downloads where the body
// must pass through unparsed: a group-export .zip, or a template export
// whose JSON the daemon owns the shape of. A >= 400 status is returned
// as an *agentwire.DaemonError, its message decoded from the JSON error envelope
// the daemon writes on failure.
func DaemonGetRaw(path string) ([]byte, http.Header, error) {
	return DaemonGetRawImpl(path)
}

func daemonGetRaw(path string) ([]byte, http.Header, error) {
	return daemonGetRawWithOptions(path, agentwire.DaemonOpts{})
}

// DaemonGetRawWithOptionsImpl is the seam for DaemonGetRawWithOptions, as
// DaemonGetRawImpl is for DaemonGetRaw.
var DaemonGetRawWithOptionsImpl = daemonGetRawWithOptions

// DaemonGetRawWithOptions is DaemonGetRaw with opts: an AskHuman turns a
// permission refusal into the operator's approval popup, as on the JSON
// transport. Like DaemonPostRawWithOptions it honours AskHuman and
// RetryOutput only; TargetConv, Timeout and NoRetry are not applied.
func DaemonGetRawWithOptions(path string, opts agentwire.DaemonOpts) ([]byte, http.Header, error) {
	return DaemonGetRawWithOptionsImpl(path, opts)
}

// rawGetRequest builds a raw GET and the client to send it with.
func rawGetRequest(path string, opts agentwire.DaemonOpts) (*http.Request, *http.Client, error) {
	req, err := http.NewRequest(http.MethodGet, "http://_"+path, nil)
	if err != nil {
		return nil, nil, err
	}
	agentwire.AttachCallerIdentity(req)
	client := agentwire.HttpClientWithTimeout(daemonRawTimeout)
	if opts.AskHuman > 0 {
		req.Header.Set("X-Tclaude-Ask-Human", opts.AskHuman.String())
		// Defensive: ParseAskHuman caps the popup well inside the raw budget.
		client = agentwire.HttpClientWithTimeout(max(daemonRawTimeout, agentwire.ApprovalClientTimeout(opts.AskHuman)))
	}
	return req, client, nil
}

func daemonGetRawWithOptions(path string, opts agentwire.DaemonOpts) ([]byte, http.Header, error) {
	req, client, err := rawGetRequest(path, opts)
	if err != nil {
		return nil, nil, err
	}
	resp, err := agentwire.DoDaemonRequest(client, req, agentwire.RetryOutput(opts.RetryOutput), agentwire.DefaultRetryPolicy())
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := agentwire.DaemonResponseBytes(resp)
	if readErr != nil {
		return nil, nil, fmt.Errorf("read response body: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return nil, nil, agentwire.DecodeDaemonError(resp.StatusCode, raw)
	}
	return raw, resp.Header, nil
}

// DaemonPostRaw performs a POST with a raw (non-JSON) request body —
// used to upload a group-export .zip — and decodes the JSON response
// into out (pass nil to ignore the response body).
func DaemonPostRaw(path, contentType string, body []byte, out any) error {
	return DaemonPostRawWithOptions(path, contentType, body, nil, out, agentwire.DaemonOpts{})
}

// DaemonPostRawWithOptions is the configurable raw upload transport. Headers
// carry small metadata for binary endpoints; opts preserves the same ad-hoc
// human approval behavior as JSON commands.
func DaemonPostRawWithOptions(path, contentType string, body []byte, headers http.Header, out any, opts agentwire.DaemonOpts) error {
	return DaemonPostRawWithOptionsImpl(path, contentType, body, headers, out, opts)
}

// DaemonPostRawWithOptionsImpl is the seam for DaemonPostRawWithOptions, as
// agentwire.DaemonRequestImpl is for the JSON transport: CLI flow tests reassign it
// (with t.Cleanup restoration) to serve the upload from a test mux.
var DaemonPostRawWithOptionsImpl = daemonPostRawWithOptions

func daemonPostRawWithOptions(path, contentType string, body []byte, headers http.Header, out any, opts agentwire.DaemonOpts) error {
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
func DaemonPostRawBytes(path, contentType string, body []byte, opts agentwire.DaemonOpts) ([]byte, http.Header, error) {
	return DaemonPostRawBytesImpl(path, contentType, body, nil, opts)
}

// DaemonPostRawBytesImpl is the seam for DaemonPostRawBytes.
var DaemonPostRawBytesImpl = daemonPostRawBytes

func daemonPostRawBytes(path, contentType string, body []byte, headers http.Header, opts agentwire.DaemonOpts) ([]byte, http.Header, error) {
	req, err := http.NewRequest(http.MethodPost, "http://_"+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	return sendRawPost(req, contentType, headers, opts)
}

func sendRawPost(req *http.Request, contentType string, headers http.Header, opts agentwire.DaemonOpts) ([]byte, http.Header, error) {
	agentwire.AttachCallerIdentity(req)
	req.Header.Set("Content-Type", contentType)
	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	client := agentwire.HttpClientWithTimeout(daemonRawTimeout)
	if opts.AskHuman > 0 {
		req.Header.Set("X-Tclaude-Ask-Human", opts.AskHuman.String())
		client = agentwire.HttpClientWithTimeout(max(daemonRawTimeout, agentwire.ApprovalClientTimeout(opts.AskHuman)))
	}
	policy, err := agentwire.RetryPolicyForRequest(client, req, agentwire.RetryOutput(opts.RetryOutput))
	if err != nil {
		return nil, nil, err
	}
	resp, err := agentwire.DoDaemonRequest(client, req, agentwire.RetryOutput(opts.RetryOutput), policy)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := agentwire.DaemonResponseBytes(resp)
	if readErr != nil {
		return nil, nil, fmt.Errorf("read response body: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return nil, nil, agentwire.DecodeDaemonError(resp.StatusCode, raw)
	}
	return raw, resp.Header, nil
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

// MapDaemonErrorToRC converts an agentwire.DaemonError's code into the CLI's rc*
// exit codes. Unknown codes fall back to rcIOFailure so the user always
// sees a non-zero exit on failure.
func MapDaemonErrorToRC(err error) int {
	de, ok := err.(*agentwire.DaemonError)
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
	case "unsaved_changes":
		return rcUnsaved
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
