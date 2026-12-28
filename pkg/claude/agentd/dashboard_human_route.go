package agentd

import (
	"net/http"
)

// dashboardHumanRoute adapts a shared /v1 handler into a cookie-authed /api
// handler: it runs the dashboard cookie/Origin auth, then hands the handler a
// synthetic human peer so the inner requirePermission treats the cookie-authed
// dashboard caller as the human. Path wildcards survive asDashboardHumanPeer (it
// only swaps the request context), so r.PathValue still resolves.
func dashboardHumanRoute(fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !checkDashboardAuth(w, r) {
			return
		}
		fn(w, asDashboardHumanPeer(r))
	}
}
