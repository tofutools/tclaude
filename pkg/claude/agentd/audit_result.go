package agentd

import "net/http"

// auditResult carries safe handler-produced attribution back to the audit
// middleware after a command succeeds. It deliberately cannot carry request
// request bodies.
type auditResult struct {
	TargetConv    string
	TargetLabel   string
	GroupName     string
	EventID       string
	Detail        string
	SpawnResolved any
	// RequestBody is the message at the head of a request with files, which is not read
	// before its handler.
	RequestBody       []byte
	ResponseBody      []byte
	ResponseTruncated bool
	// PermScope records the grant scope that authorized this command, when
	// the caller passed the gate on a SCOPED grant. Empty on every unscoped
	// decision, which is what makes its presence meaningful.
	PermScope string
	// Settled says that the middleware writes no row of its own: the handler
	// wrote one, or the request turned out to change nothing.
	Settled bool
	// Record writes the middleware's row at once (auditOpened).
	Record func(status int)
}

type auditResultContextKey struct{}

func setAuditTargetLabel(r *http.Request, label string) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.TargetLabel = auditClip(label, 120)
	}
}

// setAuditGroup names the group a command acted in, for a route whose path
// does not carry it (a task board task id names no group).
func setAuditGroup(r *http.Request, group string) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.GroupName = auditClip(group, 120)
	}
}

// setAuditDetail lets a handler attach a short, privacy-bounded diagnostic to
// its command row. It is intentionally a string-only, tightly capped channel:
// handlers must never place pane content, prompts, environment, argv, or
// subprocess output here.
func setAuditDetail(r *http.Request, detail string) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.Detail = auditClip(detail, 240)
	}
}
