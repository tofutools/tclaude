package processes

import "net/http"

func registerProcessRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/process/templates", handleProcessTemplates)
	mux.HandleFunc("GET /v1/process/template-heads", handleProcessTemplateHeads)
	mux.HandleFunc("POST /v1/process/templates", handleProcessTemplateCreate)
	mux.HandleFunc("GET /v1/process/templates/{id}", handleProcessTemplate)
	mux.HandleFunc("POST /v1/process/templates/{id}", handleProcessTemplate)
	mux.HandleFunc("DELETE /v1/process/templates/{id}", handleProcessTemplate)
	mux.HandleFunc("POST /v1/process/templates/{id}/listing", handleProcessTemplateListing)
	mux.HandleFunc("POST /v1/process/groups/{group}/processes", handleProcessGroupPin)
	// Built-in ways of working: read from the binary, copied into a group on use.
	mux.HandleFunc("GET /v1/process/builtins", handleProcessBuiltins)
	mux.HandleFunc("GET /v1/process/builtins/{id}", handleProcessBuiltin)
	mux.HandleFunc("POST /v1/process/builtins/{id}/use", handleProcessBuiltinUse)
	mux.HandleFunc("DELETE /v1/process/groups/{group}/processes/{templateId}", handleProcessGroupUnpin)
	mux.HandleFunc("POST /v1/process/validate", handleProcessValidate)
	mux.HandleFunc("POST /v1/process/resolve-preview", handleProcessResolvePreview)
	// Workflow sharing (.pwf): export a template with its references; preview
	// or apply an import. Neither starts a run.
	mux.HandleFunc("GET /v1/process/templates/{id}/export", handleProcessTemplateExport)
	mux.HandleFunc("POST /v1/process/import", handleProcessImport)
	// Runtime mutations stay behind the same hot-reloaded feature flag, but are
	// daemon-owned and SQLite-backed rather than part of filesystem authoring.
	mux.HandleFunc("GET /v1/process/runs", handleProcessRuns)
	mux.HandleFunc("POST /v1/process/runs", handleProcessRuns)
	mux.HandleFunc("GET /v1/process/runs/{id}", handleProcessRun)
	mux.HandleFunc("GET /v1/process/runs/{id}/events", handleProcessRunEvents)
	mux.HandleFunc("POST /v1/process/runs/{id}/resume", handleProcessRunResume)
	mux.HandleFunc("POST /v1/process/runs/{id}/pause", handleProcessRunPause)
	mux.HandleFunc("POST /v1/process/runs/{id}/reissue", handleProcessRunReissue)
	mux.HandleFunc("POST /v1/process/runs/{id}/record-outcome", handleProcessRunRecordOutcome)
	mux.HandleFunc("POST /v1/process/runs/{id}/decide", handleProcessRunDecide)
	mux.HandleFunc("POST /v1/process/runs/{id}/resolve-blocked", handleProcessRunResolveBlocked)
	mux.HandleFunc("POST /v1/process/runs/{id}/skip-wait", handleProcessRunSkipWait)
	mux.HandleFunc("POST /v1/process/runs/{id}/check-now", handleProcessRunCheckNow)
	mux.HandleFunc("POST /v1/process/runs/{id}/cancel", handleProcessRunCancel)
	mux.HandleFunc("POST /v1/process/runs/{id}/block", handleProcessRunMarkBlocked)
	mux.HandleFunc("POST /v1/process/runs/{id}/send-back", handleProcessRunSendBack)
	mux.HandleFunc("POST /v1/process/runs/{id}/amendments", handleProcessRunAmend)
	mux.HandleFunc("GET /v1/process/runs/{id}/amendments", handleProcessRunAmendments)
	mux.HandleFunc("GET /v1/process/runs/{id}/template", handleProcessRunTemplate)
	mux.HandleFunc("POST /v1/process/runs/{id}/amendments/{amendment}/save-back", handleProcessRunAmendmentSaveBack)
	mux.HandleFunc("GET /v1/process/runs/{id}/amendments/{amendment}", handleProcessRunAmendmentTemplate)
	mux.HandleFunc("POST /v1/process/runs/{id}/concerns", handleProcessRunConcernRaise)
	mux.HandleFunc("POST /v1/process/runs/{id}/concerns/{concern}/answer", handleProcessRunConcernAnswer)
	mux.HandleFunc("POST /v1/process/runs/{id}/overseer", handleProcessRunOverseer)
	mux.HandleFunc("POST /v1/process/runs/{id}/nodes/{node}/assign", handleProcessRunAssign)
	mux.HandleFunc("POST /v1/process/report", handleProcessReport)
	mux.HandleFunc("POST /v1/process/runs/{id}/rescope", handleProcessRunRescope)
	mux.HandleFunc("GET /v1/process/context", handleProcessContext)
}

func registerDashboardProcessRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc) {
	// The Processes tab consumes the same versioned REST surface as other
	// clients. Dashboard auth wraps it before the dynamic feature gate.
	mux.HandleFunc("GET /v1/process/templates", wrap(handleProcessTemplates))
	mux.HandleFunc("POST /v1/process/templates", wrap(handleProcessTemplateCreate))
	mux.HandleFunc("GET /v1/process/template-heads", wrap(handleProcessTemplateHeads))
	mux.HandleFunc("GET /v1/process/templates/{id}", wrap(handleProcessTemplate))
	mux.HandleFunc("POST /v1/process/templates/{id}", wrap(handleProcessTemplate))
	mux.HandleFunc("DELETE /v1/process/templates/{id}", wrap(handleProcessTemplate))
	mux.HandleFunc("POST /v1/process/templates/{id}/listing", wrap(handleProcessTemplateListing))
	mux.HandleFunc("POST /v1/process/groups/{group}/processes", wrap(handleProcessGroupPin))
	mux.HandleFunc("GET /v1/process/builtins", wrap(handleProcessBuiltins))
	mux.HandleFunc("GET /v1/process/builtins/{id}", wrap(handleProcessBuiltin))
	mux.HandleFunc("POST /v1/process/builtins/{id}/use", wrap(handleProcessBuiltinUse))
	mux.HandleFunc("DELETE /v1/process/groups/{group}/processes/{templateId}", wrap(handleProcessGroupUnpin))
	mux.HandleFunc("POST /v1/process/validate", wrap(handleProcessValidate))
	mux.HandleFunc("POST /v1/process/resolve-preview", wrap(handleProcessResolvePreview))
	// Share a process as a .pwf file, and review then import one (docs/pwf.md).
	mux.HandleFunc("GET /v1/process/templates/{id}/export", wrap(handleProcessTemplateExport))
	mux.HandleFunc("POST /v1/process/import", wrap(handleProcessImport))
	mux.HandleFunc("GET /v1/process/context", wrap(handleProcessContext))
	// Groups › Processes "+ start process" (G3) starts a group-scoped run.
	mux.HandleFunc("POST /v1/process/runs", wrap(handleProcessRuns))
	// The single-run focus (G5) reads one run's durable view and evidence and
	// records a human gate's verdict.
	mux.HandleFunc("GET /v1/process/runs", wrap(handleProcessRuns))
	mux.HandleFunc("GET /v1/process/runs/{id}", wrap(handleProcessRun))
	mux.HandleFunc("GET /v1/process/runs/{id}/events", wrap(handleProcessRunEvents))
	mux.HandleFunc("POST /v1/process/runs/{id}/decide", wrap(handleProcessRunDecide))
	// The Terminals overlay promotes an agent-scoped run to a group (T3) and
	// hands a node's attempt to another performer (T2/G5 reassign).
	mux.HandleFunc("POST /v1/process/runs/{id}/rescope", wrap(handleProcessRunRescope))
	mux.HandleFunc("POST /v1/process/runs/{id}/nodes/{node}/assign", wrap(handleProcessRunAssign))
	// The Pause / Resume control (T2/T3/G5) holds and releases a run.
	mux.HandleFunc("POST /v1/process/runs/{id}/pause", wrap(handleProcessRunPause))
	mux.HandleFunc("POST /v1/process/runs/{id}/resume", wrap(handleProcessRunResume))
	// The Blocked chip's retry / skip / cancel resolves a parked branch.
	mux.HandleFunc("POST /v1/process/runs/{id}/resolve-blocked", wrap(handleProcessRunResolveBlocked))
	mux.HandleFunc("POST /v1/process/runs/{id}/skip-wait", wrap(handleProcessRunSkipWait))
	mux.HandleFunc("POST /v1/process/runs/{id}/check-now", wrap(handleProcessRunCheckNow))
	mux.HandleFunc("POST /v1/process/runs/{id}/cancel", wrap(handleProcessRunCancel))
	mux.HandleFunc("POST /v1/process/runs/{id}/block", wrap(handleProcessRunMarkBlocked))
	mux.HandleFunc("POST /v1/process/runs/{id}/send-back", wrap(handleProcessRunSendBack))
	mux.HandleFunc("POST /v1/process/runs/{id}/amendments", wrap(handleProcessRunAmend))
	mux.HandleFunc("GET /v1/process/runs/{id}/amendments", wrap(handleProcessRunAmendments))
	mux.HandleFunc("GET /v1/process/runs/{id}/template", wrap(handleProcessRunTemplate))
	mux.HandleFunc("POST /v1/process/runs/{id}/amendments/{amendment}/save-back", wrap(handleProcessRunAmendmentSaveBack))
	mux.HandleFunc("GET /v1/process/runs/{id}/amendments/{amendment}", wrap(handleProcessRunAmendmentTemplate))
	mux.HandleFunc("POST /v1/process/runs/{id}/concerns", wrap(handleProcessRunConcernRaise))
	mux.HandleFunc("POST /v1/process/runs/{id}/concerns/{concern}/answer", wrap(handleProcessRunConcernAnswer))
	mux.HandleFunc("POST /v1/process/runs/{id}/overseer", wrap(handleProcessRunOverseer))
}
