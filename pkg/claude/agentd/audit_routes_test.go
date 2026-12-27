package agentd

import (
	"net/http"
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
)

// Every route that can change something is recorded in the audit trail, or is
// one of the exceptions below with its reason. The routes are read from the
// daemon's own muxes, so a new one fails this test until it is one or the other.

// auditException are the changing requests that write no row, by reason. The
// prefix (/v1, /api) is left out, as in auditRoutes.
var auditExceptions = map[string][]string{
	"asks or shows something and changes nothing": {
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
		"POST companion/capture/{id}",
		"POST companion/presence",
		"POST companion/view",
		"POST drawing-boards/{id}/events",
		"POST drawing-boards/{id}/view",
		"POST federation/nodes/health/presence",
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
	"signs a browser in": {
		"POST login",
	},
	"the second half of a message to the operator, which is recorded": {
		"POST notify-human/file-proofs",
	},
}

// auditStillOpen are routes that will be recorded and are not yet. The list
// only gets shorter: a new route is never added here.
var auditStillOpen = []string{
	"DELETE agent-generations/{conv}",
	"DELETE agent/aliases/{alias}",
	"DELETE agent/{agent}/exports",
	"DELETE dashboard/marks",
	"DELETE dashboard/marks/{id}",
	"DELETE drawing-boards/{id}/session",
	"DELETE drawing-boards/{id}/sessions",
	"DELETE export-jobs/{id}",
	"DELETE federation/boards/{board}/snapshots/{item}/{version}",
	"DELETE federation/peer/{node}/{tail...}",
	"DELETE federation/repos/{name}",
	"DELETE groups/{name}/resources/{id}",
	"DELETE groups/{name}/standing-orders/{id}",
	"DELETE groups/{name}/taskboard/columns/{slug}",
	"DELETE instructions/{kind}",
	"DELETE peer/{node}/{tail...}",
	"DELETE process/groups/{group}/processes/{templateId}",
	"DELETE process/snippets/{id}",
	"DELETE profiles/{id}",
	"DELETE push/devices/{id}",
	"DELETE resilience/held/{peer}",
	"DELETE resilience/policies/{id}",
	"DELETE routes/host/{lease}",
	"DELETE routes/leases/{lease}",
	"DELETE routes/{route}",
	"DELETE saved-prompts/{name}",
	"DELETE snapshots/{name}",
	"DELETE standing-orders/{id}",
	"DELETE taskboard/tasks/{id}/attachments/{aid}",
	"DELETE taskboard/tasks/{id}/comments/{cid}",
	"DELETE templates/{name}",
	"DELETE triggers/{id}",
	"DELETE usage/fleet-limits/{id}",
	"DELETE usage/limits/{id}",
	"DELETE usage/profiles/{ref}",
	"DELETE wheels/{id}",
	"DELETE wheels/{id}/entries/{entry}",
	"PATCH chat/questions",
	"PATCH config",
	"PATCH drawing-boards/{id}",
	"PATCH federation/peer/{node}/{tail...}",
	"PATCH groups/{name}/taskboard/columns/{slug}",
	"PATCH peer/{node}/{tail...}",
	"PATCH process/snippets/{id}",
	"PATCH saved-prompts/{name}",
	"PATCH standing-orders/{id}",
	"PATCH taskboard/tasks/{id}/comments/{cid}",
	"PATCH templates/{name}",
	"PATCH triggers/{id}",
	"PATCH wheels/{id}",
	"POST agent-bundle/import",
	"POST agent/aliases",
	"POST agent/{agent}/dir",
	"POST agent/{agent}/export",
	"POST agent/{agent}/fast-mode/disable",
	"POST agent/{agent}/fast-mode/enable",
	"POST agent/{agent}/tags",
	"POST agent/{agent}/task",
	"POST broker-refusals/dismiss",
	"POST chat/direct",
	"POST chat/waiting/drop",
	"POST chat/wakes",
	"POST companion/marks/dismiss",
	"POST companion/marks/{id}/acknowledge",
	"POST companion/marks/{id}/dismiss",
	"POST companion/marks/{id}/reply",
	"POST config",
	"POST config-bundle/import",
	"POST cost-factor",
	"POST costs/ignore",
	"POST create-directory",
	"POST cron/{id}/disable",
	"POST cron/{id}/enable",
	"POST cron/{id}/run-now",
	"POST dashboard/cue",
	"POST dashboard/fill",
	"POST dashboard/marks",
	"POST delete-directory",
	"POST drawing-boards",
	"POST drawing-boards/{id}/copy",
	"POST drawing-boards/{id}/participants",
	"POST drawing-boards/{id}/session",
	"POST drawing-boards/{id}/undo",
	"POST export-jobs/{id}/artifact",
	"POST federation/boards/{board}/items",
	"POST federation/boards/{board}/items/{item}/versions/{version}/fetch",
	"POST federation/boards/{board}/items/{item}/versions/{version}/import",
	"POST federation/boards/{board}/snapshots",
	"POST federation/boards/{board}/snapshots/{item}/{version}/fetch",
	"POST federation/boards/{board}/snapshots/{item}/{version}/import",
	"POST federation/bundle-offers/{id}/decline",
	"POST federation/bundle-offers/{id}/fetch",
	"POST federation/bundle-offers/{id}/import",
	"POST federation/node-labels",
	"POST federation/nodes/health",
	"POST federation/nodes/health/silence",
	"POST federation/offer-config",
	"POST federation/peer-upload/{node}",
	"POST federation/peer/{node}/{tail...}",
	"POST federation/repos",
	"POST federation/routes/open",
	"POST federation/terminal-attachments",
	"POST groups/{name}/process/advance",
	"POST groups/{name}/rebrief",
	"POST groups/{name}/standing-orders/{id}",
	"POST groups/{name}/taskboard/archive-closed",
	"POST groups/{name}/taskboard/archive-done",
	"POST groups/{name}/taskboard/ask",
	"POST groups/{name}/taskboard/columns",
	"POST groups/{name}/taskboard/columns/{slug}/state",
	"POST human-messages/clear",
	"POST human-messages/delete",
	"POST human-messages/dismiss",
	"POST human-messages/reply",
	"POST instructions/{kind}",
	"POST knowledge/source",
	"POST library/rename",
	"POST notifications",
	"POST notify-human/dismiss",
	"POST open-prs/tracked-authors",
	"POST orphaned-dependents",
	"POST paf/consent",
	"POST paf/publish",
	"POST paf/redact",
	"POST pages/{name}/dom",
	"POST pages/{name}/snapshot/watch/{session}/capture",
	"POST peer-downloads",
	"POST peer-upload/{node}",
	"POST peer-uploads",
	"POST peer-uploads/finish",
	"POST peer/{node}/{tail...}",
	"POST pending/delete/{id}",
	"POST process/builtins/{id}/use",
	"POST process/groups/{group}/processes",
	"POST process/import",
	"POST process/snippets",
	"POST process/templates",
	"POST process/templates/{id}",
	"POST process/templates/{id}/listing",
	"POST profiles",
	"POST profiles/{id}/share",
	"POST push/config",
	"POST push/devices",
	"POST push/key",
	"POST push/reset-keys",
	"POST push/test",
	"POST queued-spawns/{id}/stage-attachments",
	"POST rename-directory",
	"POST resilience/held/{peer}/{offer}/import",
	"POST resilience/policies",
	"POST resilience/policies/{id}/run",
	"POST resilience/recalls",
	"POST resilience/recalls/{id}/import",
	"POST routes",
	"POST routes/channel",
	"POST routes/open",
	"POST routes/publish",
	"POST routes/{route}",
	"POST routes/{route}/host",
	"POST routes/{route}/{action}",
	"POST saved-prompts",
	"POST snapshots",
	"POST snapshots/prune",
	"POST spawn-attachments",
	"POST standing-orders",
	"POST standing-orders/{id}/disable",
	"POST standing-orders/{id}/enable",
	"POST starters/{name}/install",
	"POST taskboard/tasks/{id}/answer",
	"POST taskboard/tasks/{id}/archive",
	"POST taskboard/tasks/{id}/attachments",
	"POST taskboard/tasks/{id}/comments",
	"POST taskboard/tasks/{id}/drawings",
	"POST taskboard/tasks/{id}/questions",
	"POST taskboard/tasks/{id}/questions/{n}/answer",
	"POST taskboard/tasks/{id}/reopen",
	"POST taskboard/tasks/{id}/start",
	"POST taskboard/tasks/{id}/unarchive",
	"POST templates",
	"POST templates/from-group",
	"POST templates/import",
	"POST term/{conv}",
	"POST terminal-attachments",
	"POST triggers",
	"POST triggers/{id}/disable",
	"POST triggers/{id}/enable",
	"POST usage-history/point",
	"POST usage-history/reset",
	"POST usage/agents/{selector}/adjust",
	"POST usage/fleet-limits",
	"POST usage/limits",
	"POST usage/profiles",
	"POST wheels",
	"POST wheels/{id}/draw",
	"POST wheels/{id}/entries",
	"POST whoami/dir",
	"POST whoami/dir/repair",
	"POST whoami/tags",
	"POST whoami/task",
	"POST whoami/teleport/report",
	"POST worktrees/discard",
	"POST worktrees/prepare",
	"PUT agent/{agent}/tags",
	"PUT claude-settings/default-model",
	"PUT federation/boards/updates",
	"PUT federation/boards/{board}/items/{item}/pin",
	"PUT federation/peer/{node}/{tail...}",
	"PUT federation/repos/{name}",
	"PUT groups/{name}/parent",
	"PUT groups/{name}/spawn-harness-policy",
	"PUT peer/{node}/{tail...}",
	"PUT relaunch-policy",
	"PUT spawn-harness-policy",
	"PUT usage/assignments",
	"PUT usage/fleet-limits/{id}",
	"PUT usage/limits/{id}",
	"PUT usage/profiles/{ref}",
	"PUT whoami/tags",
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
	open := map[string]bool{}
	for _, key := range auditStillOpen {
		open[key] = true
	}
	served := map[string]bool{}
	var missing []string
	for _, request := range changingRequests(t) {
		key := auditRouteKey(request)
		served[key] = true
		method, path, _ := strings.Cut(request, " ")
		verb := auditVerbFor(method, path)
		switch {
		case verb != "" && (excepted[key] != "" || open[key]):
			t.Errorf("%s is recorded as %s; take it off the lists here", key, verb)
		case verb == "" && excepted[key] == "" && !open[key] && !slices.Contains(missing, key):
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
	for key := range open {
		assert.True(t, served[key], "still open, but no route: %s", key)
	}
}

// TestAudit_PathKeepsOnlyKnownNames: what a row keeps of a path is decided here
// for each name in braces.
func TestAudit_PathKeepsOnlyKnownNames(t *testing.T) {
	for _, route := range auditRoutes {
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
