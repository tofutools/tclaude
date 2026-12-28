package agentd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A phone signed in to this dashboard is the operator. A request with a linked machine's authority
// isn't, also when a route lets it through.
func TestDashboardGitProgramRoute_WhoIsTheOperator(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	for name, c := range map[string]struct {
		key, value any
		reached    bool
	}{
		"signed-in phone":              {remoteAuthedCtxKey{}, remoteAuthSession{}, true},
		"fully trusted linked machine": {remoteAuthedCtxKey{}, true, false},
		"peer action":                  {peerActionKey{}, &peerActionAuthority{}, false},
		"peer grant":                   {peerGrantKey{}, &peerGrantAuthority{}, false},
	} {
		reached := false
		route := dashboardGitProgramRoute("test", func(http.ResponseWriter, *http.Request) { reached = true })
		r := dashboardRequest(http.MethodGet, "/api/git-programs", "")
		if c.reached {
			r = httptest.NewRequest(http.MethodGet, "/api/git-programs", nil) // it has no cookie of this machine
		}
		w := httptest.NewRecorder()
		route(w, r.WithContext(context.WithValue(r.Context(), c.key, c.value)))
		assert.Equal(t, c.reached, reached, "%s: %d %s", name, w.Code, w.Body.String())
	}
	reached := false
	w := httptest.NewRecorder()
	dashboardGitProgramRoute("test", func(http.ResponseWriter, *http.Request) { reached = true })(w, httptest.NewRequest(http.MethodGet, "/api/git-programs", nil))
	assert.False(t, reached, "nobody signed in")
}
