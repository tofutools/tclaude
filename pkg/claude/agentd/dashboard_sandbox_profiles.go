package agentd

import "net/http"

// registerDashboardSandboxProfileRoutes exposes the shared sandbox-profile
// handlers to the cookie-authenticated dashboard. The browser cannot use the
// Unix-socket /v1 routes directly, so each loopback route authenticates the
// dashboard request and stamps the same synthetic human peer used by the
// spawn-profile manager. Keeping the shared handler in the path preserves the
// sandbox-profiles.manage permission check on every payload read and mutation.
func registerDashboardSandboxProfileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/sandbox-profiles", dashboardHumanRoute(handleSandboxProfiles))
	mux.HandleFunc("/api/sandbox-profile-read-exclusions", dashboardHumanRoute(handleSandboxCommonRuleCatalog))
	mux.HandleFunc("POST /api/sandbox-profile-enforcement", dashboardHumanRoute(handleSandboxProfileDraftEnforcement))
	mux.HandleFunc("/api/sandbox-profile-default", dashboardHumanRoute(handleGlobalSandboxProfile))
	mux.HandleFunc("/api/sandbox-impl-default", dashboardHumanRoute(handleSandboxDefaultImplementation))
	mux.HandleFunc("GET /api/doctor", handleDashboardDoctor)
	mux.HandleFunc("/api/harness-config-repairs", dashboardHumanRoute(handleHarnessConfigRepairs))
	mux.HandleFunc("GET /api/sandbox-profiles/export", dashboardHumanRoute(handleSandboxProfilesExport))
	mux.HandleFunc("POST /api/sandbox-profiles/import/inspect", dashboardHumanRoute(handleSandboxProfilesImportInspect))
	mux.HandleFunc("POST /api/sandbox-profiles/import", dashboardHumanRoute(handleSandboxProfilesImport))
	mux.HandleFunc("POST /api/sandbox-profile-directories/{action}", dashboardHumanRoute(handleSandboxProfileDirectories))
	mux.HandleFunc("/api/sandbox-profiles/{name}", dashboardHumanRoute(handleSandboxProfileByName))
	mux.HandleFunc("/api/sandbox-profile-drafts/{token}", handleDashboardSandboxProfileDraft)
	mux.HandleFunc("/api/groups/{group}/sandbox-profile", dashboardHumanRoute(handleGroupSandboxProfile))
}
