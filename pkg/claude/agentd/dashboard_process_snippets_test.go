package agentd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const validProcessSnippetEnvelope = `{"kind":"tclaude/process-selection","version":1,"nodes":[{"id":"done","node":{"type":"end","result":"success"},"position":{"x":10,"y":20}}],"edges":[]}`

func enableProcessSnippetTests(t *testing.T) {
	t.Helper()
	setupTestDB(t)
	withDashboardAuth(t)
}

func serveProcessSnippetRequest(r *http.Request) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	theProcesses.Routes.RegisterSnippets(mux)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, r)
	return recorder
}

func decodeProcessSnippetResponse(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body), "body=%s", recorder.Body.String())
	return body
}

func createProcessSnippetRequest(t *testing.T, name string) map[string]any {
	t.Helper()
	body := `{"name":` + strconv.Quote(name) + `,"envelope":` + validProcessSnippetEnvelope + `}`
	recorder := serveProcessSnippetRequest(dashboardRequest(http.MethodPost, "/api/process/snippets", body))
	require.Equal(t, http.StatusCreated, recorder.Code, "body=%s", recorder.Body.String())
	return decodeProcessSnippetResponse(t, recorder)
}

func TestProcessSnippetAPIAuthCRUDCASAndNamePolicy(t *testing.T) {
	enableProcessSnippetTests(t)

	unauthorized := httptest.NewRequest(http.MethodGet, "/api/process/snippets", nil)
	recorder := serveProcessSnippetRequest(unauthorized)
	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.NotContains(t, recorder.Body.String(), "snippets")
	foreignOrigin := dashboardRequest(http.MethodPost, "/api/process/snippets",
		`{"name":"CSRF probe","envelope":`+validProcessSnippetEnvelope+`}`)
	foreignOrigin.Header.Set("Origin", "http://evil.example")
	recorder = serveProcessSnippetRequest(foreignOrigin)
	assert.Equal(t, http.StatusForbidden, recorder.Code, "cross-origin mutation must fail before storage")

	unexpectedRevision := serveProcessSnippetRequest(dashboardRequest(http.MethodPost, "/api/process/snippets",
		`{"name":"Unexpected revision","revision":1,"envelope":`+validProcessSnippetEnvelope+`}`))
	assert.Equal(t, http.StatusBadRequest, unexpectedRevision.Code)

	created := createProcessSnippetRequest(t, "  Review gate  ")
	snippet := created["snippet"].(map[string]any)
	assert.Equal(t, "Review gate", snippet["name"])
	assert.Equal(t, true, snippet["available"])
	assert.NotEmpty(t, snippet["envelope"])
	id := snippet["id"].(string)

	duplicate := serveProcessSnippetRequest(dashboardRequest(http.MethodPost, "/api/process/snippets",
		`{"name":"review GATE","envelope":`+validProcessSnippetEnvelope+`}`))
	assert.Equal(t, http.StatusConflict, duplicate.Code)

	rename := serveProcessSnippetRequest(dashboardRequest(http.MethodPatch, "/api/process/snippets/"+id,
		`{"name":"Approval gate","revision":1}`))
	require.Equal(t, http.StatusOK, rename.Code, "body=%s", rename.Body.String())
	renamed := decodeProcessSnippetResponse(t, rename)["snippet"].(map[string]any)
	assert.Equal(t, float64(2), renamed["revision"])

	stale := serveProcessSnippetRequest(dashboardRequest(http.MethodPatch, "/api/process/snippets/"+id,
		`{"name":"Stale","revision":1}`))
	assert.Equal(t, http.StatusConflict, stale.Code)
	missing := serveProcessSnippetRequest(dashboardRequest(http.MethodDelete,
		"/api/process/snippets/psn_00000000000000000000000000000000", `{"revision":1}`))
	assert.Equal(t, http.StatusNotFound, missing.Code)

	deleted := serveProcessSnippetRequest(dashboardRequest(http.MethodDelete, "/api/process/snippets/"+id, `{"revision":2}`))
	assert.Equal(t, http.StatusOK, deleted.Code)
	list := serveProcessSnippetRequest(dashboardRequest(http.MethodGet, "/api/process/snippets", ""))
	require.Equal(t, http.StatusOK, list.Code)
	assert.Empty(t, decodeProcessSnippetResponse(t, list)["snippets"].([]any))
}

func TestProcessSnippetAPIRejectsMalformedAndOversizedWithoutMutation(t *testing.T) {
	enableProcessSnippetTests(t)

	cases := []string{
		`{"name":"","envelope":` + validProcessSnippetEnvelope + `}`,
		`{"name":"bad\nname","envelope":` + validProcessSnippetEnvelope + `}`,
		`{"name":"unknown","extra":true,"envelope":` + validProcessSnippetEnvelope + `}`,
		`{"name":"missing-position","envelope":{"kind":"tclaude/process-selection","version":1,"nodes":[{"id":"done","node":{"type":"end"},"position":{"x":1}}],"edges":[]}}`,
		`{"name":"nested-topology","envelope":{"kind":"tclaude/process-selection","version":1,"nodes":[{"id":"done","node":{"type":"end","next":{"pass":"done"}},"position":{"x":1,"y":2}}],"edges":[]}}`,
	}
	for _, body := range cases {
		recorder := serveProcessSnippetRequest(dashboardRequest(http.MethodPost, "/api/process/snippets", body))
		assert.Contains(t, []int{http.StatusBadRequest, http.StatusUnprocessableEntity}, recorder.Code, "body=%s", recorder.Body.String())
	}
	oversized := `{"name":"large","envelope":"` + strings.Repeat("x", db.MaxProcessSnippetEnvelopeBytes+1<<20) + `"}`
	recorder := serveProcessSnippetRequest(dashboardRequest(http.MethodPost, "/api/process/snippets", oversized))
	assert.Equal(t, http.StatusBadRequest, recorder.Code)

	list := serveProcessSnippetRequest(dashboardRequest(http.MethodGet, "/api/process/snippets", ""))
	require.Equal(t, http.StatusOK, list.Code)
	assert.Empty(t, decodeProcessSnippetResponse(t, list)["snippets"].([]any))
}

func TestProcessSnippetAPICorruptRowIsolation(t *testing.T) {
	enableProcessSnippetTests(t)
	createProcessSnippetRequest(t, "Healthy")
	database, err := db.Open()
	require.NoError(t, err)
	stamp := time.Date(2026, 7, 18, 0, 0, 0, 0, time.UTC).UnixNano()
	_, err = database.Exec(`INSERT INTO process_snippets
		(id, name, name_key, envelope_json, revision, created_at, updated_at)
		VALUES (?, 'Broken', 'broken', '{not-json', 1, ?, ?)`,
		"psn_11111111111111111111111111111111", stamp, stamp)
	require.NoError(t, err)

	recorder := serveProcessSnippetRequest(dashboardRequest(http.MethodGet, "/api/process/snippets", ""))
	require.Equal(t, http.StatusOK, recorder.Code, "body=%s", recorder.Body.String())
	rows := decodeProcessSnippetResponse(t, recorder)["snippets"].([]any)
	require.Len(t, rows, 2)
	var healthy, broken map[string]any
	for _, raw := range rows {
		row := raw.(map[string]any)
		if row["name"] == "Healthy" {
			healthy = row
		} else {
			broken = row
		}
	}
	assert.Equal(t, true, healthy["available"])
	assert.NotEmpty(t, healthy["envelope"])
	assert.Equal(t, false, broken["available"])
	assert.NotEmpty(t, broken["unavailableReason"])
	assert.NotContains(t, recorder.Body.String(), "{not-json")

	oversizedID := "psn_22222222222222222222222222222222"
	oversized := strings.Repeat("sensitive-corrupt-payload", db.MaxProcessSnippetEnvelopeBytes/20)
	_, err = database.Exec(`INSERT INTO process_snippets
		(id, name, name_key, envelope_json, revision, created_at, updated_at)
		VALUES (?, 'Oversized', 'oversized', ?, 1, ?, ?)`,
		oversizedID, oversized, stamp, stamp)
	require.NoError(t, err)
	rename := serveProcessSnippetRequest(dashboardRequest(http.MethodPatch, "/api/process/snippets/"+oversizedID,
		`{"name":"Still manageable","revision":1}`))
	require.Equal(t, http.StatusOK, rename.Code, "body=%s", rename.Body.String())
	renamed := decodeProcessSnippetResponse(t, rename)["snippet"].(map[string]any)
	assert.Equal(t, false, renamed["available"])
	assert.NotEmpty(t, renamed["unavailableReason"])
	assert.NotContains(t, rename.Body.String(), "sensitive-corrupt-payload")
}
