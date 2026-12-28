package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

// InternalSpawnResult is handleGroupSpawn's recorded response.
type InternalSpawnResult struct {
	Status int
	Header http.Header
	Body   []byte
}

func RecordedSpawnResult(rec *httptest.ResponseRecorder) InternalSpawnResult {
	return InternalSpawnResult{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}
}

// OK reports a 2xx response.
func (r InternalSpawnResult) OK() bool { return r.Status >= 200 && r.Status <= 299 }

// Refusal decodes writeError's {error, code} body; a spawnFailure's Kind
// travels as code. A body of another shape yields empty strings.
func (r InternalSpawnResult) Refusal() (code, msg string) {
	var refusal struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(r.Body, &refusal)
	return refusal.Code, refusal.Error
}

// Response decodes a successful spawn's agentwire.SpawnResponse.
func (r InternalSpawnResult) Response() (agentwire.SpawnResponse, error) {
	var out agentwire.SpawnResponse
	err := json.Unmarshal(r.Body, &out)
	return out, err
}

// WriteTo relays the recorded response unchanged to the outer caller.
func (r InternalSpawnResult) WriteTo(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(r.Status)
	_, _ = w.Write(r.Body)
}
