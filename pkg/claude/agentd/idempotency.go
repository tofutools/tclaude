package agentd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const (
	// idempotencyTTL counts from the answer. A request that still runs is kept for as long as it takes.
	idempotencyTTL          = 30 * time.Minute
	idempotencyPollInterval = 25 * time.Millisecond
	idempotencyReplayHeader = "X-Tclaude-Idempotent-Replay"
)

var idempotencyOwnerID = uuid.NewString()

// bulkReadRoutes are POST routes that change nothing and whose RESPONSE is a
// bulk payload rather than a receipt.
//
// They are POSTs only so the audit middleware records them — spending the
// operator's GitHub credential is exactly what they want to review later (see
// the header comment in githubproxy_handlers.go). That makes them look like
// mutations to this middleware, which then buffers each response and persists
// it to ~/.tclaude/data/db.sqlite for the full idempotency TTL.
//
// For an ordinary verb that costs a few hundred bytes and buys real safety:
// replaying "the PR was created" beats creating it twice. For these two it
// buys nothing — re-running a read is free and correct — while costing up to
// half a megabyte of CI log per call in a database that has no auto_vacuum and
// so never gives the space back. An agent polling a failing matrix build would
// inflate the operator's daemon DB by hundreds of megabytes.
//
// Deliberately just these, not every proxy read: the criterion is that the
// response is BULK, and the JSON reads are bounded at 16 KiB, where the
// durable copy is cheap enough not to be worth reasoning about.
//
// A dashboard capture's response is an image of the operator's screen, which
// must not sit in the database at all. A retry simply takes a fresh one; with
// --save that can keep a second copy, which retention bounds like any other.
var bulkReadRoutes = map[string]bool{
	"/v1/github/pr/comments":    true,
	"/v1/github/run/log-failed": true,
	"/v1/dashboard/capture":     true,
	"/v1/gitlab/mr/comments":    true,
	"/v1/gitlab/job/log-failed": true,
}

func isBulkReadRoute(path string) bool { return bulkReadRoutes[path] }

// Enrollment credentials must stay in memory, including the one-time creation
// response. Its endpoint-specific bindings handle retries; generic durable
// response replay must never capture the bearer. Enrollment CLI calls disable
// automatic mutation retries and require operators to retry explicitly.
func isEnrollmentCredentialRoute(path string) bool {
	return path == "/v1/federation/enroll-tokens" || path == "/v1/federation/enroll/preview" || path == "/v1/federation/enroll" || path == "/v1/federation/become-node"
}

// An external steward's credential is shown once and stored only hashed, so the
// responses that issue one stay out of the durable replay table too.
func isExternalStewardCredentialRoute(path string) bool {
	for _, root := range []string{"/v1/external-stewards", "/api/external-stewards"} {
		if path == root {
			return true
		}
		if rest, ok := strings.CutPrefix(path, root+"/"); ok && strings.HasSuffix(rest, "/renew") {
			return true
		}
	}
	return false
}

func idempotencyRequests(h http.Handler) http.Handler {
	return idempotencyRequestsWithOwner(h, idempotencyOwnerID)
}

// idempotencyRequestsWithOwner gives every mutating CLI request a durable
// execution boundary. Completed responses are replayed across connection cuts
// and daemon restarts. A pending row owned by another daemon is deliberately
// reported as ambiguous: generic middleware cannot know whether the old
// process committed an endpoint-specific side effect before it died.
func idempotencyRequestsWithOwner(h http.Handler, ownerID string) http.Handler {
	return idempotencyRequestsWithOwnerAndWaitHook(h, ownerID, nil)
}

func idempotencyRequestsWithOwnerAndWaitHook(h http.Handler, ownerID string, waitHook func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get(agentwire.IdempotencyKeyHeader))
		if key == "" || !isMutatingMethod(r.Method) || isBulkReadRoute(r.URL.Path) || isEnrollmentCredentialRoute(r.URL.Path) || isExternalStewardCredentialRoute(r.URL.Path) || strings.HasPrefix(r.URL.Path, "/v1/http/proxy/") || strings.HasPrefix(r.URL.Path, "/v1/models/") {
			h.ServeHTTP(w, r)
			return
		}
		if parsed, err := uuid.Parse(key); err != nil || parsed.String() != strings.ToLower(key) {
			writeError(w, http.StatusBadRequest, "invalid_arg", "invalid "+agentwire.IdempotencyKeyHeader)
			return
		}

		digest := strings.TrimSpace(r.Header.Get(agentwire.RequestDigestHeader))
		if decoded, err := hex.DecodeString(digest); err != nil || len(decoded) != sha256.Size {
			writeError(w, http.StatusBadRequest, "invalid_arg", "invalid "+agentwire.RequestDigestHeader)
			return
		}
		fingerprint := idempotencyFingerprint(r, digest)

		now := time.Now()
		record, claimed, err := db.ClaimAgentdRequest(key, fingerprint, ownerID, now, now.Add(idempotencyTTL))
		if err != nil {
			writeIdempotencyUnknown(w,
				"the request record could not be inspected; the operation's outcome is unknown and the mutation was not retried: "+err.Error())
			return
		}
		if claimed {
			executeIdempotentRequest(w, r, h, key, ownerID)
			return
		}
		if record.Fingerprint != fingerprint {
			writeError(w, http.StatusConflict, "idempotency_conflict",
				"request ID was already used for a different operation")
			return
		}
		if record.State == db.IdempotencyCompleted {
			replayIdempotentResponse(w, record)
			return
		}
		if record.OwnerID != ownerID {
			writeIdempotencyUnknown(w,
				"this operation was cut off, by a restart of agentd or a fault in it; its outcome is unknown and the mutation was not retried")
			return
		}

		if waitHook != nil {
			waitHook()
		}
		record, err = waitForIdempotentResponse(r.Context(), key, ownerID)
		switch {
		case err == nil:
			replayIdempotentResponse(w, record)
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			return
		default:
			writeIdempotencyUnknown(w,
				"the pending request could not be observed to completion; its outcome is unknown and the mutation was not retried: "+err.Error())
		}
	})
}

func writeIdempotencyUnknown(w http.ResponseWriter, message string) {
	writeError(w, http.StatusConflict, "idempotency_unknown", message)
}

func idempotencyFingerprint(r *http.Request, requestDigest string) string {
	p := peerFromContext(r.Context())
	scope := fmt.Sprintf("class=%d;conv=%s;pid=%d", classify(p), p.ConvID, p.PID)
	h := sha256.New()
	_, _ = io.WriteString(h, scope)
	_, _ = io.WriteString(h, "\x00"+requestDigest)
	return hex.EncodeToString(h.Sum(nil))
}

func executeIdempotentRequest(w http.ResponseWriter, r *http.Request, h http.Handler, key, ownerID string) {
	rec := newBufferedResponse(w)
	recorded := false
	defer func() {
		if recorded {
			return
		}
		// The handler panicked, or its answer could not be recorded. A retry must
		// not wait for it, nor run the operation again.
		if err := db.AbandonAgentdRequest(key, ownerID, time.Now().Add(idempotencyTTL)); err != nil {
			slog.Warn("record of a request without an answer not closed", "error", err, "module", "agentd")
		}
	}()
	h.ServeHTTP(rec, r)
	headersJSON, err := json.Marshal(rec.header)
	if err != nil {
		writeIdempotencyUnknown(w,
			"the operation ran, but its response could not be encoded; its outcome is unknown and the mutation was not retried: "+err.Error())
		return
	}
	if err := db.CompleteAgentdRequest(key, ownerID, rec.status, string(headersJSON), rec.body.Bytes(), time.Now().Add(idempotencyTTL)); err != nil {
		// The endpoint has already run. If its response cannot be made durable,
		// callers must not treat this as an ordinary failed request and retry the
		// mutation under a fresh key: the side effect may have committed.
		writeIdempotencyUnknown(w,
			"the operation ran, but its response could not be recorded; its outcome is unknown and the mutation was not retried: "+err.Error())
		return
	}
	recorded = true
	writeBufferedResponse(w, rec)
}

func waitForIdempotentResponse(ctx context.Context, key, ownerID string) (db.AgentdIdempotencyRecord, error) {
	ticker := time.NewTicker(idempotencyPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return db.AgentdIdempotencyRecord{}, ctx.Err()
		case <-ticker.C:
			record, err := db.GetAgentdRequest(key)
			if err != nil {
				return db.AgentdIdempotencyRecord{}, err
			}
			if record.State == db.IdempotencyCompleted {
				return record, nil
			}
			if record.OwnerID != ownerID {
				return db.AgentdIdempotencyRecord{}, fmt.Errorf("idempotency owner changed while waiting")
			}
		}
	}
}

func replayIdempotentResponse(w http.ResponseWriter, record db.AgentdIdempotencyRecord) {
	var headers http.Header
	if err := json.Unmarshal([]byte(record.HeadersJSON), &headers); err != nil {
		writeIdempotencyUnknown(w,
			"the completed response could not be reconstructed; the operation's outcome is unknown and the mutation was not retried: "+err.Error())
		return
	}
	for key, values := range headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.Header().Set(idempotencyReplayHeader, "true")
	writePassedOn(w, headers.Get("Content-Type"), record.Status, record.ResponseBody)
}

type bufferedResponse struct {
	// conn is the response that this one is written to in the end.
	conn        http.ResponseWriter
	header      http.Header
	status      int
	wroteHeader bool
	body        bytes.Buffer
}

func newBufferedResponse(conn http.ResponseWriter) *bufferedResponse {
	return &bufferedResponse{conn: conn, header: make(http.Header), status: http.StatusOK}
}

// SetReadDeadline lets a handler end a request that is still being sent. There
// is no Unwrap, as a flush must not reach the connection before the answer.
func (r *bufferedResponse) SetReadDeadline(at time.Time) error {
	return http.NewResponseController(r.conn).SetReadDeadline(at)
}

func (r *bufferedResponse) Header() http.Header { return r.header }

func (r *bufferedResponse) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}
	r.status = status
	r.wroteHeader = true
}

func (r *bufferedResponse) Write(body []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.body.Write(body)
}

func writeBufferedResponse(w http.ResponseWriter, rec *bufferedResponse) {
	for key, values := range rec.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	writePassedOn(w, rec.header.Get("Content-Type"), rec.status, rec.body.Bytes())
}
