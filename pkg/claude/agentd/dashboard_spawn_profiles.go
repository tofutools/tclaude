package agentd

import "net/http"

// Cookie-auth /api/spawn-profiles endpoints — the loopback twins of the
// daemon's /v1/spawn-profiles surface (SO_PEERCRED-authed on the Unix socket,
// which the browser can't speak). Each route delegates to the SHARED,
// permission-checked /v1 handler after stamping a synthetic human peer with
// asDashboardHumanPeer, so the profiles.manage slug check stays structurally
// enforced on every path. Same wiring as the /api/templates routes.

// registerDashboardSpawnProfileRoutes wires the cookie-authed
// /api/spawn-profiles endpoints onto the loopback mux:
//
//	GET    /api/spawn-profiles              → list profiles
//	POST   /api/spawn-profiles              → create a profile
//	POST   /api/spawn-profiles/from-agent   → capture a live agent's config into an unsaved seed
//	GET    /api/spawn-profiles/export       → export selected/all profiles as a portable bundle
//	POST   /api/spawn-profiles/import/inspect → preview a portable profile bundle
//	POST   /api/spawn-profiles/import       → import a portable profile bundle
//	GET    /api/spawn-profiles/{name}       → fetch one profile
//	PATCH  /api/spawn-profiles/{name}       → replace a profile
//	DELETE /api/spawn-profiles/{name}       → delete a profile
//	GET/PUT/DELETE /api/spawn-profile-default → manage the global default
//	GET /api/spawn-launch-defaults → what a spawn would resolve for blank fields
func registerDashboardSpawnProfileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/spawn-profiles", dashboardHumanRoute(handleSpawnProfiles))
	mux.HandleFunc("/api/spawn-profile-default", dashboardHumanRoute(handleGlobalDefaultSpawnProfile))
	mux.HandleFunc("GET /api/spawn-launch-defaults", dashboardHumanRoute(handleSpawnLaunchDefaults))
	mux.HandleFunc("GET /api/spawn-launch-catalog", handleDashboardSpawnLaunchCatalog)
	// Literal segments are more specific than {name}, so the mux picks them
	// unambiguously (mirrors /api/templates/from-group/import/export).
	mux.HandleFunc("POST /api/spawn-profiles/from-agent", dashboardHumanRoute(handleSpawnProfileFromAgent))
	mux.HandleFunc("GET /api/spawn-profiles/export", dashboardHumanRoute(handleSpawnProfilesExport))
	mux.HandleFunc("POST /api/spawn-profiles/import/inspect", dashboardHumanRoute(handleSpawnProfilesImportInspect))
	mux.HandleFunc("POST /api/spawn-profiles/import", dashboardHumanRoute(handleSpawnProfilesImport))
	mux.HandleFunc("/api/spawn-profiles/{name}", dashboardHumanRoute(handleSpawnProfileByName))
	mux.HandleFunc("GET /api/spawn-profiles/{name}/running-agents", dashboardHumanRoute(handleSpawnProfileRunningAgents))
	mux.HandleFunc("POST /api/spawn-profiles/{name}/reapply", dashboardHumanRoute(handleSpawnProfileReapply))
}
