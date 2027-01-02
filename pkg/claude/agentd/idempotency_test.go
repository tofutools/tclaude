package agentd

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func idempotencyRequest(t *testing.T, key, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/test?mode=one", strings.NewReader(body))
	req.Header.Set(agentwire.IdempotencyKeyHeader, key)
	digest := sha256.Sum256([]byte(req.Method + "\x00" + req.URL.RequestURI() + "\x00" + body))
	req.Header.Set(agentwire.RequestDigestHeader, fmt.Sprintf("%x", digest))
	p := &peer{PID: 123, ConvID: "conv-idempotency", HasClaudeAncestor: true}
	return req.WithContext(context.WithValue(req.Context(), peerKey{}, p))
}

// TestIdempotencyBulkReadRoutesAreNotPersisted — the GitHub proxy's bulk reads
// are POSTs so the audit middleware records the credential spend, not because
// they mutate anything. Storing their responses would put up to half a
// megabyte of CI log per call into the operator's daemon database, which has
// no auto_vacuum and so never gives the space back, in exchange for a replay
// guarantee that a free, repeatable read does not need.
//
// The handler running twice is the POINT here, not a defect: two reads of the
// same log are two reads of the same log.
func TestIdempotencyBulkReadRoutesAreNotPersisted(t *testing.T) {
	setupTestDB(t)
	for path, exempt := range map[string]bool{
		"/v1/github/run/log-failed": true,
		"/v1/github/pr/comments":    true,
		// An image of the operator's screen must never reach the database.
		"/v1/dashboard/capture": true,
		// A neighbouring proxy verb that DOES mutate must keep its durable
		// boundary — opening the same pull request twice is the failure the
		// whole mechanism exists to prevent.
		"/v1/github/pr/create": false,
	} {
		t.Run(path, func(t *testing.T) {
			key := uuid.NewString()
			var calls atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				_, _ = w.Write([]byte(`{"stdout":"a very large log"}`))
			})

			for range 2 {
				req := idempotencyRequest(t, key, "payload")
				req.URL.Path = path
				rec := httptest.NewRecorder()
				idempotencyRequestsWithOwner(handler, "daemon-a").ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
			}

			record, err := db.GetAgentdRequest(key)
			if exempt {
				assert.Equal(t, int32(2), calls.Load(), "an exempt read simply runs again")
				assert.Empty(t, record.ResponseBody, "no response body may be persisted for %s", path)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, int32(1), calls.Load(), "a mutation must not run twice")
			assert.NotEmpty(t, record.ResponseBody, "a mutation keeps its durable receipt")
		})
	}
}

func TestIdempotencyCompletedResponseReplaysAcrossDaemonOwners(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("X-Result", "created")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42}`))
	})

	first := httptest.NewRecorder()
	idempotencyRequestsWithOwner(handler, "daemon-a").ServeHTTP(first, idempotencyRequest(t, key, "payload"))
	require.Equal(t, http.StatusCreated, first.Code)

	replay := httptest.NewRecorder()
	idempotencyRequestsWithOwner(handler, "daemon-b").ServeHTTP(replay, idempotencyRequest(t, key, "payload"))

	assert.Equal(t, int32(1), calls.Load())
	assert.Equal(t, http.StatusCreated, replay.Code)
	assert.Equal(t, first.Body.String(), replay.Body.String())
	assert.Equal(t, "created", replay.Header().Get("X-Result"))
	assert.Equal(t, "true", replay.Header().Get(idempotencyReplayHeader))
}

func TestIdempotencyPendingFromReplacedDaemonReportsUnknown(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	req := idempotencyRequest(t, key, "payload")
	now := time.Now()
	_, claimed, err := db.ClaimAgentdRequest(key, idempotencyFingerprint(req, req.Header.Get(agentwire.RequestDigestHeader)),
		"old-daemon", now, now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, claimed)

	var calls atomic.Int32
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	rec := httptest.NewRecorder()
	idempotencyRequestsWithOwner(handler, "new-daemon").ServeHTTP(rec, idempotencyRequest(t, key, "payload"))

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Zero(t, calls.Load())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "idempotency_unknown", body["code"])
	assert.Contains(t, body["error"], "outcome is unknown")
}

func TestIdempotencyClaimFailureReportsUnknownWithoutRunningHandler(t *testing.T) {
	setupTestDB(t)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`DROP TABLE agentd_idempotency`)
	require.NoError(t, err)

	var calls atomic.Int32
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	rec := httptest.NewRecorder()
	idempotencyRequestsWithOwner(handler, "daemon-a").ServeHTTP(rec,
		idempotencyRequest(t, uuid.NewString(), "payload"))

	assert.Zero(t, calls.Load(), "a request without a durable claim must never execute")
	assert.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "idempotency_unknown", body["code"])
	assert.Contains(t, body["error"], "outcome is unknown")
}

func TestIdempotencyCompletionFailureReportsUnknownAfterHandlerRuns(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		// Model replay bookkeeping becoming unavailable only after the
		// endpoint's side effect has committed.
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`DROP TABLE agentd_idempotency`)
		require.NoError(t, err)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42}`))
	})

	rec := httptest.NewRecorder()
	idempotencyRequestsWithOwner(handler, "daemon-a").ServeHTTP(rec, idempotencyRequest(t, key, "payload"))

	assert.Equal(t, int32(1), calls.Load(), "the mutation ran before replay persistence failed")
	assert.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "idempotency_unknown", body["code"])
	assert.Contains(t, body["error"], "outcome is unknown")
}

func TestIdempotencyWaitFailureReportsUnknownWhileOriginalIsPending(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	req := idempotencyRequest(t, key, "payload")
	now := time.Now()
	_, claimed, err := db.ClaimAgentdRequest(key, idempotencyFingerprint(req, req.Header.Get(agentwire.RequestDigestHeader)),
		"daemon-a", now, now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, claimed)

	var calls atomic.Int32
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	middleware := idempotencyRequestsWithOwnerAndWaitHook(handler, "daemon-a", func() {
		d, openErr := db.Open()
		require.NoError(t, openErr)
		_, dropErr := d.Exec(`DROP TABLE agentd_idempotency`)
		require.NoError(t, dropErr)
	})
	rec := httptest.NewRecorder()
	middleware.ServeHTTP(rec, idempotencyRequest(t, key, "payload"))

	assert.Zero(t, calls.Load(), "the retry must not execute beside an unresolved original")
	assert.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "idempotency_unknown", body["code"])
	assert.Contains(t, body["error"], "outcome is unknown")
}

func TestIdempotencyReplayDecodeFailureReportsUnknown(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	req := idempotencyRequest(t, key, "payload")
	now := time.Now()
	_, claimed, err := db.ClaimAgentdRequest(key, idempotencyFingerprint(req, req.Header.Get(agentwire.RequestDigestHeader)),
		"daemon-a", now, now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, db.CompleteAgentdRequest(key, "daemon-a", http.StatusCreated, `{`, []byte(`{"id":42}`), time.Now().Add(idempotencyTTL)))

	var calls atomic.Int32
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	rec := httptest.NewRecorder()
	idempotencyRequestsWithOwner(handler, "daemon-b").ServeHTTP(rec, idempotencyRequest(t, key, "payload"))

	assert.Zero(t, calls.Load(), "a corrupt replay must never rerun the completed mutation")
	assert.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "idempotency_unknown", body["code"])
	assert.Contains(t, body["error"], "outcome is unknown")
}

func TestIdempotency5xxIsReplayedWithoutRerunningMutation(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "failed after mutation", http.StatusServiceUnavailable)
	})
	middleware := idempotencyRequestsWithOwner(handler, "daemon-a")

	first := httptest.NewRecorder()
	middleware.ServeHTTP(first, idempotencyRequest(t, key, "payload"))
	assert.Equal(t, http.StatusServiceUnavailable, first.Code)

	second := httptest.NewRecorder()
	middleware.ServeHTTP(second, idempotencyRequest(t, key, "payload"))
	assert.Equal(t, http.StatusServiceUnavailable, second.Code)
	assert.Equal(t, int32(1), calls.Load())
	assert.Equal(t, first.Body.String(), second.Body.String())
	assert.Equal(t, "true", second.Header().Get(idempotencyReplayHeader))
}

func TestIdempotencyConcurrentRetryWaitsForOriginal(t *testing.T) {
	setupTestDB(t)
	_, err := db.Open()
	require.NoError(t, err)
	key := uuid.NewString()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		close(started)
		<-release
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	})
	retryWaiting := make(chan struct{})
	middleware := idempotencyRequestsWithOwnerAndWaitHook(handler, "daemon-a", func() {
		close(retryWaiting)
	})

	first := httptest.NewRecorder()
	firstDone := make(chan struct{})
	go func() {
		middleware.ServeHTTP(first, idempotencyRequest(t, key, "payload"))
		close(firstDone)
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("original handler did not start")
	}

	second := httptest.NewRecorder()
	secondDone := make(chan struct{})
	go func() {
		middleware.ServeHTTP(second, idempotencyRequest(t, key, "payload"))
		close(secondDone)
	}()
	select {
	case <-retryWaiting:
	case <-time.After(10 * time.Second):
		t.Fatal("retry did not reach the pending-request wait path")
	}
	assert.Equal(t, int32(1), calls.Load(), "retry must not execute the handler")
	close(release)

	for name, done := range map[string]<-chan struct{}{"first": firstDone, "second": secondDone} {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s request did not finish", name)
		}
	}
	assert.Equal(t, http.StatusCreated, first.Code)
	assert.Equal(t, http.StatusCreated, second.Code)
	assert.Equal(t, first.Body.String(), second.Body.String())
	assert.Equal(t, "true", second.Header().Get(idempotencyReplayHeader))
}

// The answer couldn't be recorded, and the record is still there: a retry doesn't wait for it.
func TestIdempotencyRetryAfterFailedRecordingDoesNotWait(t *testing.T) {
	setupTestDB(t)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`CREATE TRIGGER no_answers BEFORE UPDATE OF state ON agentd_idempotency
		WHEN NEW.state = 'completed' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	require.NoError(t, err)
	key := uuid.NewString()
	runs := 0
	h := idempotencyRequestsWithOwnerAndWaitHook(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runs++
		w.WriteHeader(http.StatusCreated)
	}), "daemon-a", func() { panic("the retry waits") })

	first := httptest.NewRecorder()
	h.ServeHTTP(first, idempotencyRequest(t, key, `{"n":1}`))
	assert.Equal(t, http.StatusConflict, first.Code)
	_, err = d.Exec(`DROP TRIGGER no_answers`)
	require.NoError(t, err)

	retry := httptest.NewRecorder()
	h.ServeHTTP(retry, idempotencyRequest(t, key, `{"n":1}`))
	assert.Equal(t, http.StatusConflict, retry.Code)
	assert.Contains(t, retry.Body.String(), "idempotency_unknown")
	assert.Equal(t, 1, runs)
}

// A spawn --non-interactive can run for an hour, while other requests come and go.
func TestIdempotencyAnswerOfALongRequestIsKept(t *testing.T) {
	setupTestDB(t)
	d, err := db.Open()
	require.NoError(t, err)
	long, other := uuid.NewString(), uuid.NewString()
	runs := 0
	var h http.Handler
	h = idempotencyRequestsWithOwner(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(agentwire.IdempotencyKeyHeader) == long {
			runs++
			// Its time is up while it runs, and somebody else's request comes in.
			_, err := d.Exec(`UPDATE agentd_idempotency SET expires_at = 1 WHERE request_key = ?`, long)
			assert.NoError(t, err)
			h.ServeHTTP(httptest.NewRecorder(), idempotencyRequest(t, other, `{"other":true}`))
		}
		writeJSON(w, http.StatusOK, map[string]any{"output": "done"})
	}), "daemon-a")

	first := httptest.NewRecorder()
	h.ServeHTTP(first, idempotencyRequest(t, long, `{"n":1}`))
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())

	// The connection broke before the answer arrived: the same request again, after yet another one.
	h.ServeHTTP(httptest.NewRecorder(), idempotencyRequest(t, uuid.NewString(), `{"other":true}`))
	retry := httptest.NewRecorder()
	h.ServeHTTP(retry, idempotencyRequest(t, long, `{"n":1}`))
	assert.Equal(t, http.StatusOK, retry.Code, retry.Body.String())
	assert.Equal(t, first.Body.String(), retry.Body.String())
	assert.Equal(t, 1, runs, "the operation ran once")
}

// A cut off operation may have done its work: for a while a retry is told so, and doesn't run it.
func TestIdempotencyCutOffRequestIsNotRunAgain(t *testing.T) {
	for _, tc := range []struct{ name, retryOwner string }{{"same daemon", "daemon-a"}, {"after a restart", "daemon-b"}} {
		t.Run(tc.name, func(t *testing.T) {
			setupTestDB(t)
			d, err := db.Open()
			require.NoError(t, err)
			key := uuid.NewString()
			runs := 0
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(agentwire.IdempotencyKeyHeader) != key {
					return
				}
				runs++
				panic("cut off")
			})
			assert.Panics(t, func() {
				idempotencyRequestsWithOwner(handler, "daemon-a").ServeHTTP(httptest.NewRecorder(), idempotencyRequest(t, key, `{"n":1}`))
			})
			if tc.retryOwner != "daemon-a" { // killed instead, long after the request began
				_, err := d.Exec(`UPDATE agentd_idempotency SET owner_id = 'daemon-a', expires_at = 1 WHERE request_key = ?`, key)
				require.NoError(t, err)
			}
			h := idempotencyRequestsWithOwner(handler, tc.retryOwner)
			for range 2 { // the second after another request has pruned
				h.ServeHTTP(httptest.NewRecorder(), idempotencyRequest(t, uuid.NewString(), `{"other":true}`))
				retry := httptest.NewRecorder()
				h.ServeHTTP(retry, idempotencyRequest(t, key, `{"n":1}`))
				assert.Equal(t, http.StatusConflict, retry.Code)
				assert.Contains(t, retry.Body.String(), "idempotency_unknown")
			}
			assert.Equal(t, 1, runs)

			// The record doesn't stay for good.
			_, err = d.Exec(`UPDATE agentd_idempotency SET expires_at = 1 WHERE request_key = ?`, key)
			require.NoError(t, err)
			h.ServeHTTP(httptest.NewRecorder(), idempotencyRequest(t, uuid.NewString(), `{"other":true}`))
			_, err = db.GetAgentdRequest(key)
			assert.ErrorIs(t, err, sql.ErrNoRows)
		})
	}
}

func TestIdempotencyRejectsRequestIDReuseWithDifferentPayload(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	middleware := idempotencyRequestsWithOwner(handler, "daemon-a")

	middleware.ServeHTTP(httptest.NewRecorder(), idempotencyRequest(t, key, "first"))
	conflict := httptest.NewRecorder()
	middleware.ServeHTTP(conflict, idempotencyRequest(t, key, "different"))

	assert.Equal(t, http.StatusConflict, conflict.Code)
	assert.Equal(t, int32(1), calls.Load())
}

func TestIdempotencyHTTPGatewayKeysBelongToUpstream(t *testing.T) {
	setupTestDB(t)
	key := uuid.NewString()
	calls := 0
	handler := idempotencyRequestsWithOwner(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		assert.Equal(t, key, r.Header.Get(agentwire.IdempotencyKeyHeader))
		w.WriteHeader(http.StatusCreated)
	}), "daemon-test")
	for range 2 {
		req := idempotencyRequest(t, key, "binary payload")
		req.URL.Path = "/v1/http/proxy/inventory/items"
		req.Header.Del(agentwire.RequestDigestHeader)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code)
	}
	assert.Equal(t, 2, calls)
	_, err := db.GetAgentdRequest(key)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestIdempotencyEnrollmentBearerResponsesAreNeverPersisted(t *testing.T) {
	setupTestDB(t)
	for _, path := range []string{"/v1/federation/enroll-tokens", "/v1/federation/enroll/preview", "/v1/federation/enroll"} {
		t.Run(path, func(t *testing.T) {
			key := uuid.NewString()
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"token":"private-bearer"}`)) })
			req := idempotencyRequest(t, key, `{"token":"private-bearer"}`)
			req.URL.Path = path
			rec := httptest.NewRecorder()
			idempotencyRequestsWithOwner(handler, "daemon-a").ServeHTTP(rec, req)
			require.Equal(t, 200, rec.Code)
			record, _ := db.GetAgentdRequest(key)
			require.Empty(t, record.ResponseBody)
		})
	}
}
