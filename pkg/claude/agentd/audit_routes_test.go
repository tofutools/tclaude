package agentd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Every route that can change something is recorded in the audit trail, or is
// one of the exceptions below with its reason. The routes are read from the
// daemon's own muxes, so a new one fails this test until it is one or the other.

// auditException are the changing requests that write no row, by reason. The
// prefix (/v1, /api) is left out, as in auditRoutes.
var auditExceptions = map[string][]string{
	"asks or shows something and changes nothing": {
		"POST paf/redact",
		"POST pages/{name}/dom",
		"POST pages/{name}/snapshot/watch/{session}/capture",
		"POST agent-bundle/summary",
		"POST browse-directories",
		"POST cron/explain",
		"POST dashboard/capture",
		"POST drawing-boards/{id}/export",
		"POST federation/boards/{board}/items/{item}/versions/{version}/preview",
		"POST federation/boards/{board}/snapshots/{item}/{version}/preview",
		"POST groups/import/inspect",
		"POST groups/{name}/spawn-preview",
		"POST groups/{name}/taskboard/ref-lookup",
		"POST permissions/sources",
		"POST pick-directory",
		"POST process/resolve-preview",
		"POST process/validate",
		"POST resilience/held/{peer}/{offer}/preview",
		"POST resilience/recalls/{id}/preview",
		"POST sandbox-profile-enforcement",
		"POST sandbox-profile-plan",
		"POST sandbox-profiles/import/inspect",
		"POST spawn-profiles/import/inspect",
		"POST wheels/{id}/preview",
		"POST whoami/seance",
	},
	"a program sends it by itself, again and again": {
		"POST routes/channel",
		"POST companion/capture/{id}",
		"POST companion/presence",
		"POST companion/view",
		"POST drawing-boards/{id}/events",
		"POST drawing-boards/{id}/view",
		"POST peer-uploads/chunk",
		"POST relaunch-sandbox/prepare",
		"POST relaunch-sandbox/settle",
		"POST routes/leases/{lease}/endpoint",
		"POST spawn-timing",
		"POST whoami/auto-name",
		"POST whoami/hook",
		"POST whoami/pi-drive",
		"POST whoami/statusline",
		"PUT drawing-boards/{id}/snapshot",
	},
	"a launched agent fetches or gives back its access to a model; the grant and the launch are recorded, and the gateway counts its use": {
		"DELETE models/bind",
		"POST models/bind",
		"POST models/claude-subscription",
		"POST models/request/{path...}",
	},
	"what the dashboard shows, and its windows": {
		"POST cost-factor",
		"POST costs/ignore",
		"POST push/test",
		"POST usage-history/point",
		"POST usage-history/reset",
		"POST agent-windows",
		"POST chat/read",
		"POST dashboard/prefs",
		"POST hide/{conv}",
		"POST human-messages/read",
		"POST jump/{conv}",
		"POST mailbox/mark-read",
		"POST open-window/{conv}",
		"POST pending/focus/{id}",
		"POST perf/reset",
		"POST slop/channel",
		"POST slop/volumes",
	},
	"the chat keeps it itself": {
		"PATCH chat/questions",
		"POST chat/direct",
		"POST chat/mutes/seen",
		"POST chat/waiting/drop",
		"POST chat/wakes",
	},
	"puts a file ready for an action that is recorded itself": {
		"POST federation/peer-upload/{node}",
		"POST federation/terminal-attachments",
		"POST peer-downloads",
		"POST peer-upload/{node}",
		"POST peer-uploads",
		"POST peer-uploads/finish",
		"POST queued-spawns/{id}/stage-attachments",
		"POST spawn-attachments",
		"POST terminal-attachments",
	},
	"a drawing board keeps its own history, and its sessions are who is there": {
		"DELETE drawing-boards/{id}/session",
		"PATCH drawing-boards/{id}",
		"POST drawing-boards/{id}/session",
		"POST drawing-boards/{id}/undo",
	},
	"points at something on the operator's screen, or fills in a form there that the operator sends": {
		"DELETE dashboard/marks",
		"DELETE dashboard/marks/{id}",
		"POST companion/marks/dismiss",
		"POST companion/marks/{id}/acknowledge",
		"POST companion/marks/{id}/dismiss",
		"POST dashboard/cue",
		"POST dashboard/fill",
		"POST dashboard/marks",
	},
	"recorded by what it asks the other machine for, see forwardedAuditRoute": {
		"DELETE federation/peer/{node}/{tail...}",
		"DELETE peer/{node}/{tail...}",
		"PATCH federation/peer/{node}/{tail...}",
		"PATCH peer/{node}/{tail...}",
		"POST federation/peer/{node}/{tail...}",
		"POST peer/{node}/{tail...}",
		"PUT federation/peer/{node}/{tail...}",
		"PUT peer/{node}/{tail...}",
	},
	"the mark keeps the reply": {
		"POST companion/marks/{id}/reply",
	},
	"the sandbox's proxy opens and closes a lease for each connection": {
		"DELETE routes/leases/{lease}",
	},
	"signs a browser in": {
		"POST login",
	},
	"the second half of a message to the operator, which is recorded": {
		"POST notify-human/file-proofs",
	},
}

// auditPathOnlyNames are the captures a row does not keep: its path has the
// name in braces instead of the value.
var auditPathOnlyNames = []string{"token", "token_hash", "token_id"}

// methodlessRoutes are the routes registered without a method, by the changing
// methods their handler takes; "" is for those that only read. A new route
// names its method and does not join this list.
var methodlessRoutes = map[string][]string{
	"": {
		"/",
		"/api/audit",
		"/api/auth/session",
		"/api/background-terminals",
		"/api/browser-notifications",
		"/api/conversations",
		"/api/costs",
		"/api/group-term-ws/",
		"/api/human-messages/",
		"/api/instance",
		"/api/jobs",
		"/api/logs",
		"/api/logs/export",
		"/api/mailbox",
		"/api/mailboxes",
		"/api/open-window-ws/",
		"/api/perf",
		"/api/pr-checks",
		"/api/pr-details",
		"/api/profiles/{id}/ui/{kind}/",
		"/api/remote-access/ca.crt",
		"/api/remote-access/client",
		"/api/remote-access/info",
		"/api/replaced",
		"/api/retired",
		"/api/sandbox-profile-drafts/{token}",
		"/api/sandbox-profile-read-exclusions",
		"/api/slop/nowplaying",
		"/api/snapshot",
		"/api/spawn-focus-ws/",
		"/api/spawn/effective-sandbox",
		"/api/standing-order-hooks",
		"/api/term-ws/",
		"/api/terminal-diag",
		"/api/terminal-file",
		"/api/tui/",
		"/api/tui/attach-ws/",
		"/api/usage-history",
		"/api/worktrees/progress",
		"/static/",
		"/terminals",
		"/terminals/",
		"/v1/can-message",
		"/v1/dashboard/open",
		"/v1/federation/identity/rotations",
		"/v1/inbox",
		"/v1/inbox/status",
		"/v1/info",
		"/v1/links",
		"/v1/lookup",
		"/v1/peers",
		"/v1/permissions",
		"/v1/permissions/slugs",
		"/v1/sandbox-profile-read-exclusions",
		"/v1/spawn-launch-defaults",
		"/v1/triggers",
		"/v1/triggers/",
		"/v1/whoami",
		"/v1/whoami/codex-app-server",
		"/v1/whoami/context",
		"/v1/whoami/debug-export",
		"/v1/whoami/full",
	},
	"DELETE": {
		"/v1/groups/{name}/links/{id}",
		"/v1/message-files",
	},
	"PATCH DELETE": {
		"/api/roles/{name}",
		"/api/sandbox-profiles/{name}",
		"/api/saved-prompts/{name}",
		"/api/spawn-profiles/{name}",
		"/api/templates/{name}",
		"/v1/roles/{name}",
		"/v1/sandbox-profiles/{name}",
		"/v1/saved-prompts/{name}",
		"/v1/spawn-profiles/{name}",
		"/v1/templates/{name}",
	},
	"POST": {
		"/api/harness-config-repairs",
		"/v1/harness-config-repairs",
		"/api/agent-windows",
		"/api/background-terminals/kill",
		"/api/browse-directories",
		"/api/cost-factor",
		"/api/costs/ignore",
		"/api/create-directory",
		"/api/cron",
		"/api/dashboard/prefs",
		"/api/delete-directory",
		"/api/git-repositories",
		"/api/git-repositories/batch",
		"/api/groups/{name}/attachment",
		"/api/human-messages/action",
		"/api/human-messages/clear",
		"/api/human-messages/delete",
		"/api/human-messages/dismiss",
		"/api/human-messages/read",
		"/api/human-messages/reply",
		"/api/notifications",
		"/api/open-prs/tracked-authors",
		"/api/peer-downloads",
		"/api/peer-uploads/finish",
		"/api/perf/reset",
		"/api/permissions",
		"/api/pick-directory",
		"/api/power-on",
		"/api/queued-spawns",
		"/api/queued-spawns/{id}/stage-attachments",
		"/api/remote-access/add-client",
		"/api/remote-access/add-hosts",
		"/api/remote-access/setup",
		"/api/rename-directory",
		"/api/roles",
		"/api/sandbox-profiles",
		"/api/saved-prompts",
		"/api/scribe",
		"/api/shells/kill",
		"/api/shutdown",
		"/api/slop/channel",
		"/api/slop/volumes",
		"/api/spawn-attachments",
		"/api/spawn-profiles",
		"/api/spawn-timing",
		"/api/standing-orders",
		"/api/templates",
		"/api/terminal-attachments",
		"/api/triggers",
		"/api/usage-history/point",
		"/api/usage-history/reset",
		"/api/worktrees",
		"/api/worktrees/cleanup",
		"/dashboard/login",
		"/v1/agent/aliases",
		"/v1/clipboard",
		"/v1/cron",
		"/v1/federation/config",
		"/v1/federation/identity/recover",
		"/v1/federation/identity/recover-local",
		"/v1/federation/identity/revoke",
		"/v1/federation/identity/rotate",
		"/v1/federation/notify",
		"/v1/federation/peers/trust",
		"/v1/federation/peers/untrust",
		"/v1/federation/send",
		"/v1/groups",
		"/v1/groups/{name}/attachment",
		"/v1/groups/{name}/links",
		"/v1/inbox/prune",
		"/v1/messages",
		"/v1/models/request/{path...}",
		"/v1/notify-human",
		"/v1/notify-human/attachment",
		"/v1/notify-human/dismiss",
		"/v1/notify-human/file-proofs",
		"/v1/orphaned-dependents",
		"/v1/permissions/deny",
		"/v1/permissions/grant",
		"/v1/permissions/peer-reach",
		"/v1/permissions/revoke",
		"/v1/relaunch-sandbox/prepare",
		"/v1/relaunch-sandbox/settle",
		"/v1/roles",
		"/v1/routes",
		"/v1/sandbox-profiles",
		"/v1/saved-prompts",
		"/v1/spawn-profiles",
		"/v1/templates",
		"/v1/whoami/auto-name",
		"/v1/whoami/clone",
		"/v1/whoami/compact",
		"/v1/whoami/dir",
		"/v1/whoami/dir/repair",
		"/v1/whoami/hook",
		"/v1/whoami/interrupt",
		"/v1/whoami/morph",
		"/v1/whoami/morph/handoff",
		"/v1/whoami/pi-drive",
		"/v1/whoami/prs",
		"/v1/whoami/reincarnate",
		"/v1/whoami/remote-control",
		"/v1/whoami/rename",
		"/v1/whoami/seance",
		"/v1/whoami/seance/run",
		"/v1/whoami/statusline",
		"/v1/whoami/task",
	},
	"POST DELETE": {
		"/api/sudo",
		"/v1/routes/{route}",
		"/v1/sudo",
	},
	"POST PATCH": {
		"/api/config",
	},
	"POST PATCH DELETE": {
		"/v1/federation/grants",
	},
	"POST PUT": {
		"/v1/whoami/tags",
	},
	"POST PUT PATCH DELETE": {
		"/v1/http/proxy/{name}/{path...}",
	},
	"PUT": {
		"/api/claude-settings/default-model",
		"/api/groups/{name}/spawn-harness-policy",
		"/api/relaunch-policy",
		"/api/spawn-harness-policy",
		"/v1/claude-settings/default-model",
		"/v1/relaunch-policy",
	},
	"PUT DELETE": {
		"/api/groups/{group}/sandbox-profile",
		"/api/queued-spawns/{id}",
		"/api/sandbox-impl-default",
		"/api/sandbox-profile-default",
		"/api/spawn-profile-default",
		"/v1/groups/{group}/sandbox-profile",
		"/v1/sandbox-impl-default",
		"/v1/sandbox-profile-default",
		"/v1/spawn-profile-default",
	},
}

// dispatchedRoutes are the changing requests behind the routes that end in a
// slash and look at the rest of the path themselves.
var dispatchedRoutes = map[string][]string{
	"/api/agent-generations/": {
		"DELETE /api/agent-generations/{conv}",
	},
	"/api/agents/": {
		"DELETE /api/agents/{agent}",
	},
	"/api/cleanup/": {
		"POST /api/cleanup/group",
		"POST /api/cleanup/agents",
	},
	"/api/cron/": {
		"POST /api/cron/explain",
		"PATCH /api/cron/{id}",
		"DELETE /api/cron/{id}",
		"POST /api/cron/{id}/enable",
		"POST /api/cron/{id}/disable",
		"POST /api/cron/{id}/run-now",
	},
	"/api/export-jobs/": {
		"DELETE /api/export-jobs/{id}",
	},
	"/api/hide/": {
		"POST /api/hide/{conv}",
	},
	"/api/jump/": {
		"POST /api/jump/{conv}",
	},
	"/api/open-window/": {
		"POST /api/open-window/{conv}",
	},
	"/api/pending/delete/": {
		"POST /api/pending/delete/{id}",
	},
	"/api/pending/focus/": {
		"POST /api/pending/focus/{id}",
	},
	"/api/standing-orders/": {
		"POST /api/standing-orders/{id}/enable",
		"POST /api/standing-orders/{id}/disable",
		"PATCH /api/standing-orders/{id}",
		"DELETE /api/standing-orders/{id}",
	},
	"/api/sudo/": {
		"DELETE /api/sudo/{id}",
		"POST /api/sudo/{id}/extend",
	},
	"/api/term/": {
		"POST /api/term/{conv}",
	},
	"/api/triggers/": {
		"POST /api/triggers/{id}/enable",
		"POST /api/triggers/{id}/disable",
		"PATCH /api/triggers/{id}",
		"DELETE /api/triggers/{id}",
	},
	"/v1/agent/": {
		"PUT /v1/agent/{agent}/tags",
		"DELETE /v1/agent/{agent}",
	},
	"/v1/agent/aliases/": {
		"DELETE /v1/agent/aliases/{alias}",
	},
	"/v1/cron/": {
		"PATCH /v1/cron/{id}",
		"DELETE /v1/cron/{id}",
		"POST /v1/cron/{id}/enable",
		"POST /v1/cron/{id}/disable",
		"POST /v1/cron/{id}/run-now",
	},
	"/v1/messages/": {
		"POST /v1/messages/{id}/reply",
		"POST /v1/messages/{id}/take-back",
		"DELETE /v1/messages/{id}",
	},
	"/v1/sudo/": {
		"DELETE /v1/sudo/{id}",
	},
}

// muxPatterns lists every pattern registered on mux, as it was written. ServeMux
// has no way to ask for them, so they are read out of its index; a Go release
// that changes the index fails the test here rather than hiding routes.
func muxPatterns(t *testing.T, mux *http.ServeMux) []string {
	t.Helper()
	index := reflect.ValueOf(mux).Elem().FieldByName("index")
	require.True(t, index.IsValid(), "http.ServeMux has no index any more")
	seen := map[string]bool{}
	add := func(list reflect.Value) {
		for i := range list.Len() {
			seen[list.Index(i).Elem().FieldByName("str").String()] = true
		}
	}
	add(index.FieldByName("multis"))
	for it := index.FieldByName("segments").MapRange(); it.Next(); {
		add(it.Value())
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// auditVerbFor is the verb a request is recorded under, "" for none.
func auditVerbFor(method, path string) string {
	route, vars, _, ok := matchAuditRoute(method, path)
	if !ok {
		return ""
	}
	fields := auditFields{Verb: route.verb}
	if fields.Verb == "" {
		fields.Verb = vars["verb"]
		if route.describe != nil {
			route.describe(&auditCtx{vars: vars, fields: &fields})
		}
	}
	return fields.Verb
}

// dispatchedAgentVerbs reads the verbs behind /v1/agent/{agent}/ and
// /api/agents/{agent}/ from the code that serves them.
func dispatchedAgentVerbs(t *testing.T) []string {
	t.Helper()
	readOnly := map[string]bool{"context": true, "debug-export": true, "codex-app-server": true}
	src, err := os.ReadFile("agent_dispatch.go")
	require.NoError(t, err)
	_, body, ok := strings.Cut(string(src), "\nfunc handleAgentByConv(")
	require.True(t, ok)
	body, _, _ = strings.Cut(body, "\n}\n")
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^\tcase "([a-z-]+)":$`).FindAllStringSubmatch(body, -1) {
		if !readOnly[m[1]] {
			out = append(out, "POST /v1/agent/{agent}/"+m[1])
		}
	}
	require.Greater(t, len(out), 15, "the verbs of handleAgentByConv")
	ownMethod := map[string][]string{
		"morph": postOnly, "promote": postOnly, "retire": postOnly, "reinstate": postOnly,
		"claude-subscription": {http.MethodDelete},
	}
	for verb, v := range dashboardAgentVerbs {
		methods := v.methods
		if len(methods) == 0 {
			methods = ownMethod[verb]
			assert.NotEmpty(t, methods, "%s checks its method itself: name it in ownMethod", verb)
		}
		for _, m := range methods {
			if isMutatingMethod(m) {
				out = append(out, m+" /api/agents/{agent}/"+verb)
			}
		}
	}
	return out
}

// changingRequests is every request the daemon serves that can change
// something, as "METHOD path".
func changingRequests(t *testing.T) []string {
	t.Helper()
	resetTestDB(t)
	dash := http.NewServeMux()
	registerDashboardRoutes(dash)
	patterns := slices.Concat(muxPatterns(t, newV1Mux()), muxPatterns(t, dash), muxPatterns(t, newTUIMux()))
	require.Greater(t, len(patterns), 1000, "routes found")
	methodless := map[string][]string{}
	for methods, paths := range methodlessRoutes {
		for _, p := range paths {
			methodless[p] = []string{}
			for _, m := range strings.Fields(methods) {
				methodless[p] = append(methodless[p], m+" "+p)
			}
		}
	}
	out := dispatchedAgentVerbs(t)
	for _, p := range patterns {
		method, _, ok := strings.Cut(p, " ")
		if ok {
			if isMutatingMethod(method) {
				out = append(out, p)
			}
			continue
		}
		changes, known := dispatchedRoutes[p]
		if !known {
			changes, known = methodless[p]
		}
		assert.True(t, known, "%s is registered without a method; name it: mux.HandleFunc(\"POST %s\", …)", p, p)
		out = append(out, changes...)
	}
	for p := range dispatchedRoutes {
		assert.Contains(t, patterns, p, "dispatchedRoutes has a route that is gone")
	}
	for p := range methodless {
		assert.Contains(t, patterns, p, "methodlessRoutes has a route that is gone")
	}
	return out
}

func auditRouteKey(request string) string {
	method, path, _ := strings.Cut(request, " ")
	return method + " " + strings.Join(canonicalizeAuditSegs(splitPathSegments(path)[1:]), "/")
}

func TestAudit_EveryChangingRouteIsRecordedOrExcepted(t *testing.T) {
	excepted := map[string]string{}
	for reason, keys := range auditExceptions {
		for _, key := range keys {
			assert.Empty(t, excepted[key], "%s is excepted twice", key)
			excepted[key] = reason
		}
	}
	served := map[string]bool{}
	var missing []string
	for _, request := range changingRequests(t) {
		key := auditRouteKey(request)
		served[key] = true
		method, path, _ := strings.Cut(request, " ")
		verb := auditVerbFor(method, path)
		switch {
		case verb != "" && excepted[key] != "":
			t.Errorf("%s is recorded as %s; take it off the exceptions here", key, verb)
		case verb == "" && excepted[key] == "" && !slices.Contains(missing, key):
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	assert.Empty(t, missing, "these requests can change something and leave no audit row. "+
		"Add each to auditRoutes, or to auditExceptions here with the reason:\n%s", strings.Join(missing, "\n"))
	for _, route := range auditRoutes {
		reached := false
		for key := range served {
			method, path, _ := strings.Cut(key, " ")
			if _, ok := matchSegs(route.segs, strings.Split(path, "/")); ok && (route.method == "" || route.method == method) {
				reached = true
				break
			}
		}
		assert.True(t, reached, "auditRoutes has a route that is gone: %s %v", route.method, route.segs)
	}
	if runtime.GOOS != "linux" {
		served["POST routes/channel"] = true // registered on Linux only (route_adapter_linux.go)
	}
	for key := range excepted {
		assert.True(t, served[key], "excepted, but no route: %s", key)
	}
}

// TestAudit_PathKeepsOnlyKnownNames: what a row keeps of a path is decided here
// for each name in braces.
func TestAudit_PathKeepsOnlyKnownNames(t *testing.T) {
	for _, route := range slices.Concat(auditRoutes, auditSocketRoutes) {
		for _, tok := range route.segs {
			if !strings.HasPrefix(tok, "{") {
				continue
			}
			name := strings.Trim(tok, "{}")
			assert.True(t, auditPathKept[name] != slices.Contains(auditPathOnlyNames, name),
				"%v: say in auditPathKept or in auditPathOnlyNames whether a row keeps {%s}", route.segs, name)
		}
	}
	route, _, _, ok := matchAuditRoute(http.MethodDelete, "/api/federation/hub/invites/abc123")
	require.True(t, ok)
	assert.Equal(t, "/api/federation/hub/invites/{token_hash}", auditRowPath(route, "/api/federation/hub/invites/abc123"))
	route, _, _, ok = matchAuditRoute(http.MethodDelete, "/v1/plugins/my%20plugin")
	require.True(t, ok)
	assert.Equal(t, "/v1/plugins/my%20plugin", auditRowPath(route, "/v1/plugins/my%20plugin"))
}

// TestAudit_ForwardedRequests: what is sent on to a linked machine is recorded
// here exactly when this machine would record the same request made to itself.
func TestAudit_ForwardedRequests(t *testing.T) {
	setupTestDB(t)
	for _, prefix := range []string{"/api/peer/bob/", "/v1/federation/peer/bob/"} {
		route, _, _, ok := matchAuditRoute(http.MethodPost, prefix+"v1/process/runs/run_1/pause")
		require.True(t, ok)
		assert.Equal(t, "federation.peer.request", route.verb)
		assert.Equal(t, "/peer/bob/v1/process/runs/run_1/pause", auditRowPath(route, prefix+"v1/process/runs/run_1/pause"))
		fields := auditFields{}
		route.describe(&auditCtx{fields: &fields})
		assert.Equal(t, "process.run.pause", fields.Detail)
		assert.Equal(t, "machine bob", fields.TargetLabel)

		route, _, _, ok = matchAuditRoute(http.MethodDelete, prefix+"federation/hub/invites/abc123")
		require.True(t, ok)
		assert.NotContains(t, auditRowPath(route, prefix+"federation/hub/invites/abc123"), "abc123")

		for _, read := range []string{"v1/process/validate", "dashboard/prefs", "no/such/route", "peer/carol/v1/process/runs/run_1/pause", strings.Repeat("peer/carol/", 50000) + "x"} {
			_, _, _, ok = matchAuditRoute(http.MethodPost, prefix+read)
			assert.False(t, ok, read)
		}
		_, _, _, ok = matchAuditRoute(http.MethodGet, prefix+"v1/process/runs/run_1")
		assert.False(t, ok, "a read is not recorded")
	}
}

// TestAudit_SocketsThatTakeInput: the GETs that open a terminal are few and
// listed by hand, since a GET does not say that it opens one.
func TestAudit_SocketsThatTakeInput(t *testing.T) {
	resetTestDB(t)
	dash := http.NewServeMux()
	registerDashboardRoutes(dash)
	patterns := muxPatterns(t, dash)
	for path, verb := range map[string]string{
		"/api/term-ws/":        "terminal.open",
		"/api/group-term-ws/":  "terminal.open",
		"/api/open-window-ws/": "terminal.attach",
		"/api/spawn-focus-ws/": "terminal.attach",
		"/api/tui/attach-ws/":  "terminal.attach",
	} {
		assert.Contains(t, patterns, path)
		assert.Equal(t, verb, auditVerbFor(http.MethodGet, path+"x"))
	}
	for _, path := range []string{"/api/federation/terminal", "/v1/federation/attach"} {
		assert.Equal(t, "sessions.attach.open", auditVerbFor(http.MethodGet, path))
	}
}

// A terminal's row is there while it is open, once; a refused one gets the
// middleware's.
func TestAudit_OpenedTerminalIsRecordedAtItsStart(t *testing.T) {
	resetTestDB(t)
	rows := func() []db.AuditLogEntry {
		list, err := db.ListAuditLog(db.AuditLogFilter{Verb: "terminal.open"})
		require.NoError(t, err)
		return list
	}
	serve := func(h http.HandlerFunc) {
		auditRequests(h).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/group-term-ws/dev?token=secret", nil))
	}
	serve(func(_ http.ResponseWriter, r *http.Request) {
		auditOpened(r)
		require.Len(t, rows(), 1)
	})
	require.Len(t, rows(), 1)
	assert.Equal(t, "dev", rows()[0].GroupName)
	assert.Equal(t, "/api/group-term-ws/dev", rows()[0].Path)
	serve(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no such group", http.StatusNotFound) })
	require.Len(t, rows(), 2)
	assert.Equal(t, http.StatusNotFound, rows()[0].Status)
}

// TestAudit_ForwardedPreview: what only asks a linked machine changes nothing there.
func TestAudit_ForwardedPreview(t *testing.T) {
	for _, c := range []struct {
		tail, query, body string
		want              bool
	}{
		{"config", "?dry_run=1", `{}`, true},
		{"config", "", `{"config":{}}`, false},
		{"v1/templates/from-group", "", `{"preview":true}`, true},
		{"v1/process/import", "", "a file", true},
		{"v1/process/import", "?apply=1", "a file", false},
		{"v1/config-bundle/import", "", `{"apply":true}`, false},
		{"v1/config-bundle/import", "", `{}`, true},
		{"v1/templates/import", "", `{}`, false},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/peer/bob/"+c.tail+c.query, nil)
		r.SetPathValue("tail", c.tail)
		assert.Equal(t, c.want, forwardedPreview(r, []byte(c.body)), "%s%s %s", c.tail, c.query, c.body)
	}
}
