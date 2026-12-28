package agentd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// trackerLookups serves the proxy read routes a ref lookup calls,
// behind the audit middleware, so each lookup records an audit row exactly as
// the same read made through `tclaude proxy` would.
var trackerLookups = sync.OnceValue(func() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/awb/issue/show", handleAWBProxyIssueShow)
	mux.HandleFunc("POST /v1/linear/issue/view", handleLinearProxyIssueView)
	mux.HandleFunc("POST /v1/github/issue/view", handleGHProxyIssueView)
	mux.HandleFunc("POST /v1/github/pr/view", handleGHProxyPRView)
	return auditRequests(countSudoUses(mux))
})

// importFromTracker reads an issue or a pull request for a task. It runs one
// proxy read as the caller of r and returns its status, body, and the error
// message of a refusal.
func importFromTracker(r *http.Request, path string, body any) (int, []byte, string) {
	raw, err := json.Marshal(body)
	if err != nil {
		return http.StatusInternalServerError, nil, err.Error()
	}
	// The caller's identity rides on the context (the socket peer) and, for a
	// dashboard caller, on its headers. The audit result of the import itself
	// must not be the one the lookup writes into: the lookup handler installs
	// its own.
	sub := r.Clone(r.Context())
	sub.Method = http.MethodPost
	sub.URL = &url.URL{Path: path}
	sub.RequestURI = ""
	sub.Body = httpNoopCloser{bytes.NewReader(raw)}
	sub.ContentLength = int64(len(raw))
	sub.Header.Set("Content-Type", "application/json")
	// One --ask-human popup per looked-up ref would be noise: the human was
	// asked about the import, and a refused lookup only costs the title.
	sub.Header.Del("X-Tclaude-Ask-Human")
	clearAuthorizedPermission(sub)
	rec := httptest.NewRecorder()
	trackerLookups().ServeHTTP(rec, sub)
	if rec.Code == http.StatusOK {
		return rec.Code, rec.Body.Bytes(), ""
	}
	var fail struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &fail)
	return rec.Code, nil, core.FirstNonEmpty(fail.Error, http.StatusText(rec.Code))
}

type httpNoopCloser struct{ *bytes.Reader }

func (httpNoopCloser) Close() error { return nil }
