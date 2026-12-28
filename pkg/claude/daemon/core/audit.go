package core

import (
	"net/http"
	"strings"
)

// AuditResult carries safe handler-produced attribution back to the audit
// middleware after a command succeeds. It deliberately cannot carry request
// request bodies.
type AuditResult struct {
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

type AuditResultContextKey struct{}

func SetAuditTargetLabel(r *http.Request, label string) {
	if result, ok := r.Context().Value(AuditResultContextKey{}).(*AuditResult); ok {
		result.TargetLabel = AuditClip(label, 120)
	}
}

// SetAuditGroup names the group a command acted in, for a route whose path
// does not carry it (a task board task id names no group).
func SetAuditGroup(r *http.Request, group string) {
	if result, ok := r.Context().Value(AuditResultContextKey{}).(*AuditResult); ok {
		result.GroupName = AuditClip(group, 120)
	}
}

// SetAuditDetail lets a handler attach a short, privacy-bounded diagnostic to
// its command row. It is intentionally a string-only, tightly capped channel:
// handlers must never place pane content, prompts, environment, argv, or
// subprocess output here.
func SetAuditDetail(r *http.Request, detail string) {
	if result, ok := r.Context().Value(AuditResultContextKey{}).(*AuditResult); ok {
		result.Detail = AuditClip(detail, 240)
	}
}

// AuditClip trims and length-caps a free-text value for the Detail
// column / a label, collapsing whitespace so a multi-line message body
// reads as one symbolic line.
func AuditClip(s string, max int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}
