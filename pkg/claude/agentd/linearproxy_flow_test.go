package agentd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// linearproxy_flow_test.go drives the Linear proxy through the real daemon mux
// with the outbound-HTTP boundary stubbed.
//
// The assertions concentrate on what would fail SILENTLY: that the team
// allow-list actually bounds what an agent can reach (in both the request the
// daemon builds and the answer it will return), that reading does not confer
// writing, that the operator's own allow_write ceiling is independent of the
// permission slug, and that no caller value can reach the GraphQL document.

const linearProxyTestConv = "conv-linear-proxy"

// linearRecorder captures every GraphQL request the daemon builds and replays
// a scripted response. Capturing the document AND the variables separately is
// the point: it is what lets a test assert that a caller's string landed in
// `variables` and never in the document.
type linearRecorder struct {
	mu       sync.Mutex
	calls    []linearCall
	response func(call linearCall) (int, string)
	err      error
}

type linearCall struct {
	Key       string
	Query     string
	Variables map[string]any
}

func (r *linearRecorder) do(_ context.Context, key string, req any) (int, []byte, error) {
	// req is agentd.linearRequest, unexported — round-trip it through JSON,
	// which is also exactly what the real transport does with it.
	raw, err := json.Marshal(req)
	if err != nil {
		return 0, nil, err
	}
	var decoded struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return 0, nil, err
	}
	call := linearCall{Key: key, Query: decoded.Query, Variables: decoded.Variables}

	r.mu.Lock()
	r.calls = append(r.calls, call)
	respond := r.response
	stubErr := r.err
	r.mu.Unlock()

	if stubErr != nil {
		return 0, nil, stubErr
	}
	if respond == nil {
		return http.StatusOK, []byte(`{"data":{}}`), nil
	}
	status, body := respond(call)
	return status, []byte(body), nil
}

func (r *linearRecorder) snapshot() []linearCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]linearCall(nil), r.calls...)
}

func (r *linearRecorder) count() int { return len(r.snapshot()) }

func (r *linearRecorder) sawAnyCall() bool { return r.count() > 0 }

// only returns the single call the recorder saw.
func (r *linearRecorder) only(t *testing.T) linearCall {
	t.Helper()
	calls := r.snapshot()
	require.Len(t, calls, 1, "expected exactly one Linear call")
	return calls[0]
}

// linearWorld builds a daemon world with an enrolled agent and an operator
// policy. allowed == nil writes no linear_proxy block at all, which is the
// fail-closed "operator never opted in" case.
func linearWorld(t *testing.T, allowed []string, tweak ...func(*config.LinearProxyConfig)) (*testharness.Flow, *linearRecorder) {
	t.Helper()
	f := newFlow(t)
	f.HaveConvWithTitle(linearProxyTestConv, "ticket-worker")
	f.HaveEnrolledAgent(linearProxyTestConv)

	if allowed == nil {
		require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{}}))
	} else {
		writeLinearConfig(t, allowed, tweak...)
	}

	rec := &linearRecorder{}
	t.Cleanup(agentd.SetLinearTransportForTestJSON(rec.do))
	// A key in the environment, so the tests exercise the same resolution path
	// an operator without an api_key_file uses.
	t.Setenv("LINEAR_API_KEY", "lin_api_testkey")
	return f, rec
}

func writeLinearConfig(t *testing.T, allowed []string, tweak ...func(*config.LinearProxyConfig)) {
	t.Helper()
	proxy := &config.LinearProxyConfig{AllowedTeams: allowed}
	for _, fn := range tweak {
		fn(proxy)
	}
	require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{LinearProxy: proxy}}))
}

func linearPost(t *testing.T, f *testharness.Flow, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return testharness.Serve(f.Mux,
		agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, path, body), linearProxyTestConv))
}

// issueJSON builds a scripted `issue` response for a given identifier/team.
// It carries an `id` because the real linearQueryIssue selects one — the write
// verbs mutate by that UUID rather than by the identifier.
func issueJSON(identifier, teamKey string) string {
	return `{"data":{"issue":{"id":"` + issueUUIDFor(identifier) + `","identifier":"` + identifier +
		`","title":"A thing","url":"https://linear.app/acme/issue/` + identifier +
		`","team":{"key":"` + teamKey + `","name":"Team"}}}}`
}

// issueUUIDFor is a stable fake UUID per identifier, so a test can assert that
// the mutation carried the UUID and not the identifier.
func issueUUIDFor(identifier string) string {
	return "uuid-of-" + strings.ToLower(identifier)
}

// --- fail-closed configuration ---

// TestLinearProxy_DisabledUntilTeamsAllowListed is the fail-closed contract:
// an operator who has not configured the proxy has not enabled it, and no
// grant can change that.
func TestLinearProxy_DisabledUntilTeamsAllowListed(t *testing.T) {
	t.Run("no linear_proxy block at all", func(t *testing.T) {
		f, rec := linearWorld(t, nil)
		require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
		assert.Equal(t, http.StatusServiceUnavailable, res.Code, "body=%s", res.Body.String())
		assert.Contains(t, res.Body.String(), "linear_proxy_disabled")
		assert.False(t, rec.sawAnyCall(), "a disabled proxy must not reach Linear at all")
	})

	t.Run("an explicitly empty allow-list is still disabled", func(t *testing.T) {
		f, rec := linearWorld(t, []string{})
		require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
		assert.Equal(t, http.StatusServiceUnavailable, res.Code, "body=%s", res.Body.String())
		assert.False(t, rec.sawAnyCall())
	})
}

// --- permission gating ---

// TestLinearProxy_WriteRequiresItsOwnSlug — reading a ticket must not confer
// the ability to write to the workspace under the operator's name.
func TestLinearProxy_WriteRequiresItsOwnSlug(t *testing.T) {
	t.Run("ungranted", func(t *testing.T) {
		f, rec := linearWorld(t, []string{"TCL"})
		res := linearPost(t, f, "/v1/linear/issue/comment",
			map[string]any{"identifier": "TCL-1", "body": "done"})
		assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
		assert.False(t, rec.sawAnyCall(), "a denied caller must not reach Linear — not even a probe")
	})

	t.Run("proxy.linear.read does not confer proxy.linear.write", func(t *testing.T) {
		f, rec := linearWorld(t, []string{"TCL"})
		require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
		res := linearPost(t, f, "/v1/linear/issue/comment",
			map[string]any{"identifier": "TCL-1", "body": "done"})
		assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
		assert.False(t, rec.sawAnyCall())
	})
}

// TestLinearProxy_WriteAlsoNeedsTheOperatorCeiling is the second half of the
// write gate, and the one that is easy to lose: the slug says THIS AGENT may
// write, allow_write says the OPERATOR wants any agent to be able to. A grant
// must not be able to override the operator's own setting.
func TestLinearProxy_WriteAlsoNeedsTheOperatorCeiling(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}) // allow_write defaults to false
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))

	res := linearPost(t, f, "/v1/linear/issue/comment",
		map[string]any{"identifier": "TCL-1", "body": "done"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "linear_write_disabled")
	assert.False(t, rec.sawAnyCall(),
		"the operator's ceiling must be checked before anything reaches Linear")
}

// --- the team gate ---

// TestLinearProxy_TeamAllowListBoundsTheIdentifier refuses a team the operator
// never allow-listed, before any credential is spent.
func TestLinearProxy_TeamAllowListBoundsTheIdentifier(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "SECRET-1"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "team_not_allowed")
	assert.False(t, rec.sawAnyCall(),
		"the cheap gate must run before the network, not after it")
}

// TestLinearProxy_TeamGateReChecksLinearsAnswer is the load-bearing half of the
// team gate.
//
// The identifier check is a check on a string the CALLER supplied. Linear can
// legitimately resolve that identifier to an issue in a different team — an
// issue moved between teams keeps answering to its old identifier — so a proxy
// that trusted the prefix alone would hand over an issue the operator never
// allow-listed. The daemon must refuse on the team LINEAR REPORTED, and the
// issue's contents must not appear in the response.
func TestLinearProxy_TeamGateReChecksLinearsAnswer(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) {
		// The caller asked for TCL-1; Linear answers with an issue in SECRET.
		return http.StatusOK, `{"data":{"issue":{"identifier":"SECRET-9","title":"Acquisition plan",` +
			`"description":"confidential","team":{"key":"SECRET","name":"Secret"}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
	assert.NotContains(t, res.Body.String(), "Acquisition plan",
		"an issue outside the allow-list must not leak through the refusal")
	assert.NotContains(t, res.Body.String(), "confidential")
}

// TestLinearProxy_ListIsBoundedByTheAllowList checks both halves of the
// listing gate: the filter the daemon SENDS, and the rows it will RETURN.
func TestLinearProxy_ListIsBoundedByTheAllowList(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL", "JOH"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) {
		// Linear returns a row the filter should have excluded. The daemon's
		// own check, not the filter, is the gate.
		return http.StatusOK, `{"data":{"issues":{"nodes":[
			{"identifier":"TCL-1","title":"mine","team":{"key":"TCL"}},
			{"identifier":"SECRET-1","title":"not mine","team":{"key":"SECRET"}}
		]}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/list", map[string]any{})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "TCL-1")
	assert.NotContains(t, res.Body.String(), "SECRET-1",
		"a row outside the allow-list must be dropped even when Linear returns it")

	// And the request itself carried the allow-list, so the common case does
	// not depend on the post-filter above.
	call := rec.only(t)
	vars, _ := json.Marshal(call.Variables)
	assert.Contains(t, strings.ToLower(string(vars)), "tcl")
	assert.Contains(t, strings.ToLower(string(vars)), "joh")
}

// --- per-agent team scoping ---

// TestLinearProxy_TeamScopedGrantNarrowsWithinTheAllowList is the core of the
// per-agent gate: the operator allows two teams, this agent's grant covers one,
// and the intersection is what it may reach — in the identifier gate, in the
// filter the daemon sends, and in the rows it will return.
func TestLinearProxy_TeamScopedGrantNarrowsWithinTheAllowList(t *testing.T) {
	scopeTCL := `{"linear_team":["TCL"]}`

	t.Run("the scoped team passes", func(t *testing.T) {
		f, rec := linearWorld(t, []string{"TCL", "JOH"})
		require.NoError(t, db.GrantAgentPermissionWithScope(
			linearProxyTestConv, agentd.PermLinearRead, scopeTCL, "test"))
		rec.response = func(linearCall) (int, string) { return http.StatusOK, issueJSON("TCL-1", "TCL") }

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
		require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())
	})

	t.Run("another allow-listed team is refused by the scope", func(t *testing.T) {
		f, rec := linearWorld(t, []string{"TCL", "JOH"})
		require.NoError(t, db.GrantAgentPermissionWithScope(
			linearProxyTestConv, agentd.PermLinearRead, scopeTCL, "test"))

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "JOH-1"})
		assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
		assert.Contains(t, res.Body.String(), "team_out_of_scope",
			"the refusal must name the grant scope, not the operator's list — they need different fixes")
		assert.False(t, rec.sawAnyCall(), "the scope refusal must precede the credential")
	})

	t.Run("the operator's list still bounds what the scope permits", func(t *testing.T) {
		// The grant names SECRET; the operator never allow-listed it. A grant
		// must not be able to widen past the operator's own ceiling.
		f, rec := linearWorld(t, []string{"TCL"})
		require.NoError(t, db.GrantAgentPermissionWithScope(
			linearProxyTestConv, agentd.PermLinearRead, `{"linear_team":["SECRET"]}`, "test"))

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "SECRET-1"})
		assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
		assert.Contains(t, res.Body.String(), "team_scope_empty",
			"a grant that overlaps the operator's list nowhere authorizes nothing at all")
		assert.False(t, rec.sawAnyCall())
	})

	t.Run("listings carry the scoped set, not the operator's", func(t *testing.T) {
		f, rec := linearWorld(t, []string{"TCL", "JOH"})
		require.NoError(t, db.GrantAgentPermissionWithScope(
			linearProxyTestConv, agentd.PermLinearRead, scopeTCL, "test"))
		rec.response = func(linearCall) (int, string) {
			// Linear returns a JOH row the filter should have excluded. The
			// daemon's own check, not the filter, is the gate.
			return http.StatusOK, `{"data":{"issues":{"nodes":[
				{"identifier":"TCL-1","title":"mine","team":{"key":"TCL"}},
				{"identifier":"JOH-1","title":"not mine","team":{"key":"JOH"}}
			]}}}`
		}

		res := linearPost(t, f, "/v1/linear/issue/list", map[string]any{})
		require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())
		assert.Contains(t, res.Body.String(), "TCL-1")
		assert.NotContains(t, res.Body.String(), "JOH-1",
			"an out-of-scope row must be dropped even when Linear returns it")

		vars, _ := json.Marshal(rec.only(t).Variables)
		assert.Contains(t, strings.ToLower(string(vars)), "tcl")
		assert.NotContains(t, strings.ToLower(string(vars)), "joh",
			"the request itself must carry the scoped set")
	})

	t.Run("a moved issue is refused on the team Linear reported", func(t *testing.T) {
		// JOH is on the operator's list, so only the grant scope excludes it.
		// This is the case a set-intersection bug leaks.
		f, rec := linearWorld(t, []string{"TCL", "JOH"})
		require.NoError(t, db.GrantAgentPermissionWithScope(
			linearProxyTestConv, agentd.PermLinearRead, scopeTCL, "test"))
		rec.response = func(linearCall) (int, string) {
			return http.StatusOK, `{"data":{"issue":{"identifier":"JOH-9","title":"Reorg plan",` +
				`"description":"confidential","team":{"key":"JOH","name":"Johan"}}}}`
		}

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
		assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
		assert.NotContains(t, res.Body.String(), "Reorg plan",
			"an out-of-scope issue must not leak through the refusal")
		assert.NotContains(t, res.Body.String(), "confidential")
	})
}

// TestLinearProxy_TeamScopedWriteIsSeparateFromRead — the two slugs carry their
// own scopes, so an agent may be allowed to read one team and write another
// (or read a team it may not write).
func TestLinearProxy_TeamScopedWriteIsSeparateFromRead(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL", "JOH"},
		func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermissionWithScope(
		linearProxyTestConv, agentd.PermLinearRead, `{"linear_team":["TCL","JOH"]}`, "test"))
	require.NoError(t, db.GrantAgentPermissionWithScope(
		linearProxyTestConv, agentd.PermLinearWrite, `{"linear_team":["TCL"]}`, "test"))
	rec.response = func(call linearCall) (int, string) {
		if strings.Contains(call.Query, "query IssueView") {
			return http.StatusOK, issueJSON("JOH-1", "JOH")
		}
		return http.StatusOK, `{"data":{"commentCreate":{"success":true,"comment":{"url":"u","createdAt":"t"}}}}`
	}

	// Reading JOH is in scope for proxy.linear.read.
	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "JOH-1"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	// Commenting on it is not in scope for proxy.linear.write.
	res = linearPost(t, f, "/v1/linear/issue/comment",
		map[string]any{"identifier": "JOH-1", "body": "progress"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "team_out_of_scope")
	for _, call := range rec.snapshot() {
		assert.NotContains(t, call.Query, "mutation CommentCreate",
			"a refused write must not have run the mutation")
	}
}

// TestLinearProxy_TeamScopedGrantWorksWithNoOperatorList mirrors the git
// proxy's remote-scoped grant against an empty allowed_remotes: a scope that
// names its own teams is a complete policy, so an operator can run a per-agent
// posture with no global list at all.
func TestLinearProxy_TeamScopedGrantWorksWithNoOperatorList(t *testing.T) {
	t.Run("the scoped team is reachable", func(t *testing.T) {
		f, rec := linearWorld(t, []string{})
		require.NoError(t, db.GrantAgentPermissionWithScope(
			linearProxyTestConv, agentd.PermLinearRead, `{"linear_team":["TCL"]}`, "test"))
		rec.response = func(linearCall) (int, string) { return http.StatusOK, issueJSON("TCL-1", "TCL") }

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
		require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())
	})

	t.Run("anything else is not", func(t *testing.T) {
		f, rec := linearWorld(t, []string{})
		require.NoError(t, db.GrantAgentPermissionWithScope(
			linearProxyTestConv, agentd.PermLinearRead, `{"linear_team":["TCL"]}`, "test"))

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "JOH-1"})
		assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
		assert.False(t, rec.sawAnyCall())
	})

	t.Run("an UNSCOPED grant is still disabled without a list", func(t *testing.T) {
		// The whole point of the fail-closed default: a scope is what makes the
		// empty-list posture safe, so a grant without one must not inherit it.
		f, rec := linearWorld(t, []string{})
		require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))

		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
		assert.Equal(t, http.StatusServiceUnavailable, res.Code, "body=%s", res.Body.String())
		assert.Contains(t, res.Body.String(), "linear_proxy_disabled")
		assert.False(t, rec.sawAnyCall())
	})
}

// TestLinearProxy_ScopeWithNoTeamDimensionAuthorizesNothing — a linear grant
// scoped only by a dimension a Linear request cannot describe must fail closed.
// Reading it as "no team constraint" would turn the narrowest possible grant
// into the widest one.
func TestLinearProxy_ScopeWithNoTeamDimensionAuthorizesNothing(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	// Written straight to the DB: the CLI and the HTTP writers refuse a
	// dimension the slug does not declare, so only a legacy row or a registry
	// change under a live grant can produce this.
	require.NoError(t, db.GrantAgentPermissionWithScope(
		linearProxyTestConv, agentd.PermLinearRead, `{"group":["dev"]}`, "test"))

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "team_scope_empty")
	assert.False(t, rec.sawAnyCall())
}

// TestLinearProxy_TeamScopeStillANDsTheOtherDimensions is the guard on the one
// simplification a future reader is most likely to reach for.
//
// The effective set is built by running every candidate team through the real
// evaluator, not by intersecting the enumerated `linear_team` matchers. The
// difference only shows when the scope constrains a SECOND dimension: a plain
// intersection would answer "TCL is in both lists, allow" and silently collapse
// the conjunction to its team term, admitting a request the `group` term
// refuses. Every other test in this file passes either way, which is exactly why
// this one exists.
//
// The refusal must also explain itself correctly. Blaming the operator's
// allow-list here would name TCL as missing from a list that contains it, and
// send the human to edit a setting that cannot fix the grant.
func TestLinearProxy_TeamScopeStillANDsTheOtherDimensions(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermissionWithScope(linearProxyTestConv, agentd.PermLinearRead,
		`{"linear_team":["TCL"],"group":["dev"]}`, "test"))

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "team_scope_empty")
	assert.Contains(t, res.Body.String(), "does not describe",
		"the refusal must blame the undescribable dimension, not the operator's allow-list")
	assert.NotContains(t, res.Body.String(), "must overlap",
		"TCL IS on the operator's list; saying otherwise sends the human to the wrong knob")
	assert.False(t, rec.sawAnyCall())
}

// TestLinearProxy_TeamScopedCallIsAuditedWithItsScope — the git proxy gets this
// row for free inside requirePermission; the Linear proxy resolves the scope
// itself and so writes the record by hand, which is the version that can be
// forgotten. It records the GRANT's scope, the same thing the field means on a
// git row, with the team actually acted on carried by the verb's own detail.
func TestLinearProxy_TeamScopedCallIsAuditedWithItsScope(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL", "JOH"})
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	require.NoError(t, db.GrantAgentPermissionWithScope(
		linearProxyTestConv, agentd.PermLinearRead, `{"linear_team":["TCL"]}`, "test"))
	rec.response = func(linearCall) (int, string) { return http.StatusOK, issueJSON("TCL-1", "TCL") }

	require.Equal(t, http.StatusOK,
		linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"}).Code)

	var detail string
	for _, e := range fetchAudit(t, agentd.BuildDashboardHandlerForTest(), "").Entries {
		if e.Verb == "linear.issue.view" {
			detail = e.Detail
		}
	}
	assert.Contains(t, detail, "scope: "+agentd.PermLinearRead+" [linear_team=tcl]",
		"a scoped authorization must be recorded on the audit row")
	assert.Contains(t, detail, "issue=TCL-1", "and the verb's own detail must survive alongside it")
}

// TestLinearProxy_ReportedGrantTeamsAreEvaluatedNotJustNamed — permissionScopeEnumerate
// UNIONS matchers across the winning tier's rows, so a tier holding
// {linear_team: TCL} beside {linear_team: JOH, group: dev} NAMES both while
// admitting only TCL. Reporting JOH as something the grant covers would claim
// authority it never conferred — on the audit row, in whoami, and in the
// refusal that tells an agent what its grant reaches.
//
// Two group grants rather than one row, because that is the only way a tier
// holds two scopes.
func TestLinearProxy_ReportedGrantTeamsAreEvaluatedNotJustNamed(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL", "JOH"})
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	tcl := f.HaveGroup("team-tcl")
	joh := f.HaveGroup("team-joh")
	f.HaveMember("team-tcl", linearProxyTestConv)
	f.HaveMember("team-joh", linearProxyTestConv)
	require.NoError(t, db.ReplaceAgentGroupPermissionGrants(tcl.ID,
		[]db.PermissionGrant{{
			Slug: agentd.PermLinearRead, Scope: `{"linear_team":["TCL"]}`, ScopeSpecified: true,
		}}, "test"))
	// The JOH row also constrains `group`, which no Linear request describes, so
	// the row admits nothing however the request is spelled.
	require.NoError(t, db.ReplaceAgentGroupPermissionGrants(joh.ID,
		[]db.PermissionGrant{{
			Slug:  agentd.PermLinearRead,
			Scope: `{"group":["dev"],"linear_team":["JOH"]}`, ScopeSpecified: true,
		}}, "test"))

	rec.response = func(linearCall) (int, string) { return http.StatusOK, issueJSON("TCL-1", "TCL") }
	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	var body struct {
		Teams []string `json:"teams"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &body))
	assert.Equal(t, []string{"tcl"}, body.Teams, "JOH is named by the tier but admitted by no row")

	// JOH must be refused, and must not be described as something the grant covers.
	refused := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "JOH-1"})
	assert.Equal(t, http.StatusForbidden, refused.Code, "body=%s", refused.Body.String())
	assert.Contains(t, refused.Body.String(), "team_out_of_scope")
	assert.NotContains(t, refused.Body.String(), "joh",
		"the refusal must not list the refused team as one the grant covers")

	var detail string
	for _, e := range fetchAudit(t, agentd.BuildDashboardHandlerForTest(), "").Entries {
		if e.Verb == "linear.issue.view" && e.Status == http.StatusOK {
			detail = e.Detail
		}
	}
	assert.Contains(t, detail, "[linear_team=tcl]",
		"the audit row must record the teams the grant ADMITS, not the ones it merely names")
}

// An UNSCOPED Linear call must leave no scope noise on its audit row — the same
// regression guard TestPermissionScope_UnscopedGrantIsUnaffected makes for the
// gate sites that pass no context.
func TestLinearProxy_UnscopedCallRecordsNoScope(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) { return http.StatusOK, issueJSON("TCL-1", "TCL") }

	require.Equal(t, http.StatusOK,
		linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"}).Code)

	for _, e := range fetchAudit(t, agentd.BuildDashboardHandlerForTest(), "").Entries {
		if e.Verb == "linear.issue.view" {
			assert.NotContains(t, e.Detail, "scope: ")
		}
	}
}

// TestLinearProxy_WhoamiExplainsBothLists — whoami is the verb an agent runs
// when something is refused, so with two lists in play it has to say which one
// excluded the team rather than reporting one number the agent cannot act on.
func TestLinearProxy_WhoamiExplainsBothLists(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL", "JOH"})
	require.NoError(t, db.GrantAgentPermissionWithScope(
		linearProxyTestConv, agentd.PermLinearRead, `{"linear_team":["TCL"]}`, "test"))
	rec.response = func(linearCall) (int, string) {
		return http.StatusOK, `{"data":{"viewer":{"name":"Op","email":"op@example.com"},"teams":{"nodes":[
			{"key":"TCL","name":"Tclaude"},{"key":"JOH","name":"Johan"},{"key":"SECRET","name":"Secret"}
		]}}}`
	}

	res := linearPost(t, f, "/v1/linear/whoami", nil)
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	var body struct {
		Teams []string `json:"teams"`
		JSON  struct {
			Teams []struct {
				Key     string `json:"key"`
				Allowed bool   `json:"allowed"`
			} `json:"teams"`
			AllowedTeams  []string `json:"allowed_teams"`
			OperatorTeams []string `json:"operator_teams"`
			GrantTeams    []string `json:"grant_teams"`
		} `json:"json"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &body))

	assert.Equal(t, []string{"tcl"}, body.JSON.AllowedTeams, "allowed_teams is what THIS caller may reach")
	assert.Equal(t, []string{"tcl", "joh"}, body.JSON.OperatorTeams)
	assert.Equal(t, []string{"tcl"}, body.JSON.GrantTeams)
	assert.Equal(t, []string{"tcl"}, body.Teams, "every response echoes the effective set")

	verdicts := map[string]bool{}
	for _, team := range body.JSON.Teams {
		verdicts[team.Key] = team.Allowed
	}
	assert.True(t, verdicts["TCL"])
	assert.False(t, verdicts["JOH"], "operator-allowed but out of this caller's scope")
	assert.False(t, verdicts["SECRET"])
}

// --- the document/variables invariant ---

// TestLinearProxy_CallerValuesNeverReachTheDocument is the structural property
// this whole design rests on: a caller can change what an operation is asked
// ABOUT, never which operation runs.
//
// It is asserted rather than assumed because the failure is invisible — a
// document built by string concatenation looks identical in every test that
// only checks the response.
func TestLinearProxy_CallerValuesNeverReachTheDocument(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) { return http.StatusOK, issueJSON("TCL-1", "TCL") }

	// A search term that would be catastrophic if it were interpolated into a
	// GraphQL document rather than carried as a variable.
	const hostile = `x") { id } } mutation { issueDelete(id: "TCL-1`
	res := linearPost(t, f, "/v1/linear/issue/search", map[string]any{"term": hostile})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	call := rec.only(t)
	assert.NotContains(t, call.Query, "issueDelete",
		"the caller's text reached the GraphQL document — it must only ever reach variables")
	assert.NotContains(t, call.Query, hostile)
	assert.Equal(t, hostile, call.Variables["term"],
		"the term must arrive intact as a variable")
	assert.Contains(t, call.Query, "query IssueSearch(",
		"the document must be the shipped constant, unchanged")
}

// TestLinearProxy_IdentifierMustBeInIdentifierForm — a raw UUID carries no team
// key, so accepting one would mean there was nothing to check the allow-list
// against before spending the credential.
func TestLinearProxy_IdentifierMustBeInIdentifierForm(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))

	for _, bad := range []string{
		"8a7d5f6e-1234-4a2b-9c8d-1122334455ff", // a real Linear UUID
		"TCL",
		"-1",
		"TCL-",
		"TCL-abc",
		"TCL-1-2",
	} {
		res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": bad})
		assert.Equal(t, http.StatusBadRequest, res.Code, "%q should be refused; body=%s", bad, res.Body.String())
	}
	assert.False(t, rec.sawAnyCall(), "a malformed identifier must not reach Linear")
}

// --- writes ---

// TestLinearProxy_CommentConfirmsTheTeamBeforeWriting — commentCreate takes an
// issue reference and would happily accept one outside the allow-list, so the
// daemon reads the issue first and refuses on Linear's own answer. Nothing may
// be written in that case.
func TestLinearProxy_CommentConfirmsTheTeamBeforeWriting(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))
	rec.response = func(call linearCall) (int, string) {
		if strings.Contains(call.Query, "query IssueView") {
			return http.StatusOK, issueJSON("SECRET-9", "SECRET")
		}
		return http.StatusOK, `{"data":{"commentCreate":{"success":true,"comment":{"url":"u","createdAt":"t"}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/comment",
		map[string]any{"identifier": "TCL-1", "body": "progress"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())

	for _, call := range rec.snapshot() {
		assert.NotContains(t, call.Query, "mutation CommentCreate",
			"a refused write must not have run the mutation")
	}
}

// TestLinearProxy_CommentSucceedsOnAnAllowedTeam is the happy path, and it
// pins the body into variables rather than the document.
func TestLinearProxy_CommentSucceedsOnAnAllowedTeam(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))
	rec.response = func(call linearCall) (int, string) {
		if strings.Contains(call.Query, "query IssueView") {
			return http.StatusOK, issueJSON("TCL-1", "TCL")
		}
		return http.StatusOK, `{"data":{"commentCreate":{"success":true,"comment":{"url":"https://linear.app/c/1","createdAt":"2026-08-08"}}}}`
	}

	const body = "Pushed the fix; CI is green."
	res := linearPost(t, f, "/v1/linear/issue/comment",
		map[string]any{"identifier": "TCL-1", "body": body})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	calls := rec.snapshot()
	require.Len(t, calls, 2, "expected a confirming read then the mutation")
	mutation := calls[1]
	assert.Contains(t, mutation.Query, "mutation CommentCreate(")
	assert.NotContains(t, mutation.Query, body, "the comment body must not reach the document")
	input, ok := mutation.Variables["input"].(map[string]any)
	require.True(t, ok, "the mutation must carry an input variable")
	assert.Equal(t, body, input["body"])
	assert.Equal(t, "TCL-1", input["issueId"])
}

// TestLinearProxy_UpdateRefusesAnUnknownState — a fuzzy match here would move a
// ticket to the wrong column silently, so a miss must be an error that lists
// the real states.
func TestLinearProxy_UpdateRefusesAnUnknownState(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))
	rec.response = func(call linearCall) (int, string) {
		switch {
		case strings.Contains(call.Query, "query IssueView"):
			return http.StatusOK, issueJSON("TCL-1", "TCL")
		case strings.Contains(call.Query, "query TeamMeta"):
			return http.StatusOK, `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"TCL","name":"Tclaude",
				"states":{"nodes":[{"id":"s1","name":"Todo"},{"id":"s2","name":"In Review"}]}}]}}}`
		}
		return http.StatusOK, `{"data":{"issueUpdate":{"success":true,"issue":{"identifier":"TCL-1","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update",
		map[string]any{"identifier": "TCL-1", "state": "In Revue"})
	assert.Equal(t, http.StatusBadRequest, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "In Review", "the refusal must list the real states")

	for _, call := range rec.snapshot() {
		assert.NotContains(t, call.Query, "mutation IssueUpdate",
			"an unresolved state must not reach the mutation")
	}
}

// TestLinearProxy_UpdateResolvesStateCaseInsensitively is the matching happy
// path: exact but case-insensitive, never fuzzy.
func TestLinearProxy_UpdateResolvesStateCaseInsensitively(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))
	rec.response = func(call linearCall) (int, string) {
		switch {
		case strings.Contains(call.Query, "query IssueView"):
			return http.StatusOK, issueJSON("TCL-1", "TCL")
		case strings.Contains(call.Query, "query TeamMeta"):
			return http.StatusOK, `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"TCL","name":"Tclaude",
				"states":{"nodes":[{"id":"s2","name":"In Review"}]}}]}}}`
		}
		return http.StatusOK, `{"data":{"issueUpdate":{"success":true,"issue":{"identifier":"TCL-1","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update",
		map[string]any{"identifier": "TCL-1", "state": "in review"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	calls := rec.snapshot()
	last := calls[len(calls)-1]
	require.Contains(t, last.Query, "mutation IssueUpdate(")
	input, ok := last.Variables["input"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "s2", input["stateId"], "the state name must have been resolved to its UUID")

	// issueUpdate is the one write path Linear does not document as accepting
	// an identifier, so the mutation must carry the UUID the confirming read
	// returned rather than "TCL-1".
	assert.Equal(t, issueUUIDFor("TCL-1"), last.Variables["id"],
		"issue update must mutate by the issue's UUID, not by its identifier")
}

// --- project, milestone, assignee and labels ---

// linearFieldStubs is a recorder script covering every lookup the name-shaped
// fields make, so a test only has to say which of them it cares about.
func linearFieldStubs(call linearCall) (int, string, bool) {
	switch {
	case strings.Contains(call.Query, "query IssueView"):
		return http.StatusOK, issueWithProjectJSON("TCL-1", "TCL", "prj-current", "Current"), true
	case strings.Contains(call.Query, "query TeamMeta"):
		return http.StatusOK, `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"TCL","name":"Tclaude",
			"states":{"nodes":[{"id":"s2","name":"In Review"}]}}]}}}`, true
	case strings.Contains(call.Query, "query ProjectResolve"):
		return http.StatusOK, `{"data":{"projects":{"nodes":[{"id":"prj-next","name":"Next"}]}}}`, true
	case strings.Contains(call.Query, "query MilestoneResolve"):
		return http.StatusOK, `{"data":{"projectMilestones":{"nodes":[
			{"id":"ms-beta","name":"Beta","project":{"id":"prj-current","name":"Current"}}]}}}`, true
	case strings.Contains(call.Query, "query UserResolve"):
		return http.StatusOK, `{"data":{"users":{"nodes":[
			{"id":"usr-1","displayName":"mikael","email":"m@example.com","active":true}]}}}`, true
	case strings.Contains(call.Query, "query LabelResolve"):
		return http.StatusOK, `{"data":{"issueLabels":{"nodes":[
			{"id":"lbl-bug","name":"Bug","team":{"key":"TCL"}}]}}}`, true
	}
	return 0, "", false
}

// issueWithProjectJSON is issueJSON for an issue that already sits in a
// project, which is what `--milestone` without `--project` resolves within.
func issueWithProjectJSON(identifier, teamKey, projectID, projectName string) string {
	return issuePlacedJSON(identifier, teamKey, projectID, projectName, "", "")
}

// issuePlacedJSON is the confirming read for an issue with a project and,
// optionally, a milestone within it — the shape linearQueryIssue really
// returns, and the one `issue update` reads its placement out of.
func issuePlacedJSON(identifier, teamKey, projectID, projectName, milestoneID, milestoneName string) string {
	placement := `"project":{"id":"` + projectID + `","name":"` + projectName + `"}`
	if milestoneID != "" {
		placement += `,"projectMilestone":{"id":"` + milestoneID + `","name":"` + milestoneName + `"}`
	}
	return `{"data":{"issue":{"id":"` + issueUUIDFor(identifier) + `","identifier":"` + identifier +
		`","title":"A thing","url":"https://linear.app/acme/issue/` + identifier +
		`","team":{"key":"` + teamKey + `","name":"Team"},` + placement + `}}}`
}

// linearWriteWorld is the setup every write test below repeats: an allow-listed
// team, the operator's write ceiling raised, and the write slug granted.
func linearWriteWorld(t *testing.T) (*testharness.Flow, *linearRecorder) {
	t.Helper()
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))
	return f, rec
}

// lastMutationInput is the `input` variable of the last call, which is what
// Linear will actually act on.
func lastMutationInput(t *testing.T, rec *linearRecorder) map[string]any {
	t.Helper()
	calls := rec.snapshot()
	require.NotEmpty(t, calls)
	input, ok := calls[len(calls)-1].Variables["input"].(map[string]any)
	require.True(t, ok, "the mutation must carry its input as a variable")
	return input
}

// TestLinearProxy_CreateResolvesNamesToIDs — an agent has no way to obtain a
// Linear UUID, so the whole point of these fields is that names reach the
// mutation as ids. Asserting on the input is the only way to see that happen:
// a name that failed to resolve would otherwise surface as a Linear error much
// later, or as a field silently not set.
func TestLinearProxy_CreateResolvesNamesToIDs(t *testing.T) {
	f, rec := linearWriteWorld(t)
	rec.response = func(call linearCall) (int, string) {
		if status, body, ok := linearFieldStubs(call); ok {
			return status, body
		}
		return http.StatusOK, `{"data":{"issueCreate":{"success":true,
			"issue":{"identifier":"TCL-2","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/create", map[string]any{
		"team": "TCL", "title": "A thing",
		"project": "Next", "milestone": "Beta", "assignee": "mikael", "labels": []string{"bug"},
	})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	input := lastMutationInput(t, rec)
	assert.Equal(t, "prj-next", input["projectId"])
	assert.Equal(t, "ms-beta", input["projectMilestoneId"])
	assert.Equal(t, "usr-1", input["assigneeId"])
	assert.Equal(t, []any{"lbl-bug"}, input["labelIds"])
}

// TestLinearProxy_UpdateResolvesNamesToIDs is the same contract on the update
// path, which additionally has to carry the issue's description.
func TestLinearProxy_UpdateResolvesNamesToIDs(t *testing.T) {
	f, rec := linearWriteWorld(t)
	rec.response = func(call linearCall) (int, string) {
		if status, body, ok := linearFieldStubs(call); ok {
			return status, body
		}
		return http.StatusOK, `{"data":{"issueUpdate":{"success":true,
			"issue":{"identifier":"TCL-1","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update", map[string]any{
		"identifier": "TCL-1", "description": "A new body",
		"project": "Next", "assignee": "mikael", "labels": []string{"bug"},
	})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	input := lastMutationInput(t, rec)
	assert.Equal(t, "A new body", input["description"])
	assert.Equal(t, "prj-next", input["projectId"])
	assert.Equal(t, "usr-1", input["assigneeId"])
	assert.Equal(t, []any{"lbl-bug"}, input["labelIds"])
}

// TestLinearProxy_UpdateResolvesAMilestoneInTheIssuesOwnProject — an agent that
// says "put this on the Beta milestone" is talking about the project the ticket
// is already in, and should not have to restate it.
func TestLinearProxy_UpdateResolvesAMilestoneInTheIssuesOwnProject(t *testing.T) {
	f, rec := linearWriteWorld(t)
	rec.response = func(call linearCall) (int, string) {
		if status, body, ok := linearFieldStubs(call); ok {
			return status, body
		}
		return http.StatusOK, `{"data":{"issueUpdate":{"success":true,
			"issue":{"identifier":"TCL-1","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update",
		map[string]any{"identifier": "TCL-1", "milestone": "Beta"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	var milestoneFilter map[string]any
	for _, call := range rec.snapshot() {
		if strings.Contains(call.Query, "query MilestoneResolve") {
			milestoneFilter, _ = call.Variables["filter"].(map[string]any)
		}
	}
	require.NotNil(t, milestoneFilter, "the milestone name must have been resolved")
	encoded, err := json.Marshal(milestoneFilter)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), "prj-current",
		"the lookup must be scoped to the project the confirming read reported")

	assert.Equal(t, "ms-beta", lastMutationInput(t, rec)["projectMilestoneId"])
}

// TestLinearProxy_UpdateRefusesAMilestoneWithNoProject — the same verb on an
// issue that sits in no project. Refusing beats searching the workspace: a
// milestone name is unique only inside a project.
func TestLinearProxy_UpdateRefusesAMilestoneWithNoProject(t *testing.T) {
	f, rec := linearWriteWorld(t)
	rec.response = func(call linearCall) (int, string) {
		if strings.Contains(call.Query, "query IssueView") {
			return http.StatusOK, issueJSON("TCL-1", "TCL") // no project
		}
		return http.StatusOK, `{"data":{}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update",
		map[string]any{"identifier": "TCL-1", "milestone": "Beta"})
	assert.Equal(t, http.StatusBadRequest, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "milestone_needs_project")

	for _, call := range rec.snapshot() {
		assert.NotContains(t, call.Query, "mutation IssueUpdate",
			"an unresolved milestone must not reach the mutation")
	}
}

// TestLinearProxy_UnresolvableNamesNeverReachTheMutation generalises the
// state-name contract to the new fields: a name that matches nothing is a
// refusal, and nothing is written on the way to it. The alternative — writing
// the fields that did resolve — would leave the ticket half-updated with no way
// for the agent to tell which half.
func TestLinearProxy_UnresolvableNamesNeverReachTheMutation(t *testing.T) {
	for _, tc := range []struct {
		name, field, value, code string
		empty                    string
	}{
		{name: "project", field: "project", value: "Nope", code: "unknown_project",
			empty: `{"data":{"projects":{"nodes":[]}}}`},
		// The issue fixture carries a project, so the milestone name gets as far
		// as a lookup and misses there rather than being refused for having no
		// project to search — that refusal has its own test.
		{name: "milestone", field: "milestone", value: "Nope", code: "unknown_milestone",
			empty: `{"data":{"projectMilestones":{"nodes":[]}}}`},
		{name: "assignee", field: "assignee", value: "nobody", code: "unknown_assignee",
			empty: `{"data":{"users":{"nodes":[]}}}`},
		{name: "label", field: "labels", value: "nosuchlabel", code: "unknown_label",
			empty: `{"data":{"issueLabels":{"nodes":[]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := linearWriteWorld(t)
			rec.response = func(call linearCall) (int, string) {
				if strings.Contains(call.Query, "query IssueView") {
					return http.StatusOK, issueWithProjectJSON("TCL-1", "TCL", "prj-current", "Current")
				}
				return http.StatusOK, tc.empty
			}

			body := map[string]any{"identifier": "TCL-1"}
			if tc.field == "labels" {
				body[tc.field] = []string{tc.value}
			} else {
				body[tc.field] = tc.value
			}
			res := linearPost(t, f, "/v1/linear/issue/update", body)
			assert.Equal(t, http.StatusBadRequest, res.Code, "body=%s", res.Body.String())
			assert.Contains(t, res.Body.String(), tc.code)

			for _, call := range rec.snapshot() {
				assert.NotContains(t, call.Query, "mutation IssueUpdate",
					"an unresolved name must not reach the mutation")
			}
		})
	}
}

// TestLinearProxy_UpdateClearsWithoutLookingAnythingUp — clearing a field names
// nothing, so there is nothing to resolve and no credential to spend on it. The
// null is what Linear reads as "unset"; an absent key would mean "leave it".
func TestLinearProxy_UpdateClearsWithoutLookingAnythingUp(t *testing.T) {
	f, rec := linearWriteWorld(t)
	rec.response = func(call linearCall) (int, string) {
		if strings.Contains(call.Query, "query IssueView") {
			return http.StatusOK, issueWithProjectJSON("TCL-1", "TCL", "prj-current", "Current")
		}
		return http.StatusOK, `{"data":{"issueUpdate":{"success":true,
			"issue":{"identifier":"TCL-1","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update", map[string]any{
		"identifier": "TCL-1",
		"assignee":   "", "project": "", "description": "", "labels": []string{},
	})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	input := lastMutationInput(t, rec)
	for _, key := range []string{"assigneeId", "projectId"} {
		require.Contains(t, input, key, "a clear must send the key")
		assert.Nil(t, input[key], "Linear reads a null as 'unset' and an absent key as 'leave it'")
	}
	assert.Equal(t, "", input["description"])
	assert.Equal(t, []any{}, input["labelIds"])

	for _, call := range rec.snapshot() {
		for _, lookup := range []string{"ProjectResolve", "UserResolve", "LabelResolve"} {
			assert.NotContains(t, call.Query, lookup, "a clear names nothing to look up")
		}
	}
}

// TestLinearProxy_UpdateStillRefusesAnEmptyChangeSet — the daemon's own check,
// independent of the CLI's, now that there are eight fields it has to consider
// rather than three.
func TestLinearProxy_UpdateStillRefusesAnEmptyChangeSet(t *testing.T) {
	f, rec := linearWriteWorld(t)

	res := linearPost(t, f, "/v1/linear/issue/update", map[string]any{"identifier": "TCL-1"})
	assert.Equal(t, http.StatusBadRequest, res.Code, "body=%s", res.Body.String())
	assert.False(t, rec.sawAnyCall(), "an empty change set must be refused before a credential is spent")
}

// TestLinearProxy_MovingAnIssueDropsAStrandedMilestone is the end-to-end shape
// of the fix: an issue in a project, on a milestone, moved to another project
// by a caller who said nothing about the milestone.
//
// A milestone belongs to one project, so it cannot follow. The mutation must
// carry an explicit null for it — leaving it out would send Linear an issue
// pointing at a milestone of a project it is no longer in.
func TestLinearProxy_MovingAnIssueDropsAStrandedMilestone(t *testing.T) {
	f, rec := linearWriteWorld(t)
	rec.response = func(call linearCall) (int, string) {
		switch {
		case strings.Contains(call.Query, "query IssueView"):
			return http.StatusOK, issuePlacedJSON("TCL-1", "TCL", "prj-current", "Current", "ms-beta", "Beta")
		case strings.Contains(call.Query, "query ProjectResolve"):
			return http.StatusOK, `{"data":{"projects":{"nodes":[{"id":"prj-next","name":"Next"}]}}}`
		}
		return http.StatusOK, `{"data":{"issueUpdate":{"success":true,
			"issue":{"identifier":"TCL-1","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update",
		map[string]any{"identifier": "TCL-1", "project": "Next"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	input := lastMutationInput(t, rec)
	assert.Equal(t, "prj-next", input["projectId"])
	require.Contains(t, input, "projectMilestoneId",
		"the stranded milestone must be cleared in the same mutation")
	assert.Nil(t, input["projectMilestoneId"])
}

// TestLinearProxy_ViewReadsBackTheMilestone — SKILL.md tells agents `issue view`
// shows the milestone, which is how they check what `--milestone` set. The
// selection carrying it is one line in a GraphQL document, and a response type
// that failed to decode it would leave the field silently absent.
func TestLinearProxy_ViewReadsBackTheMilestone(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) {
		return http.StatusOK, issuePlacedJSON("TCL-1", "TCL", "prj-1", "Current", "ms-beta", "Beta")
	}

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "projectMilestone")
	assert.Contains(t, res.Body.String(), "Beta")
}

// TestLinearProxy_NameLookupsStayInsideTheTeamGate — these lookups are new
// places a caller's string reaches Linear, and each of them has to carry the
// team the gate approved rather than searching the workspace. A project or
// label resolved outside the gate would attach the ticket to something the
// agent was never allowed to see.
//
// `--assignee` is deliberately absent from the request below, because its
// lookup is the one that is NOT team-scoped — Linear's UserFilter has no team
// dimension. Asserting over it here would either fail or quietly weaken what
// this test claims about the other two.
func TestLinearProxy_NameLookupsStayInsideTheTeamGate(t *testing.T) {
	f, rec := linearWriteWorld(t)
	rec.response = func(call linearCall) (int, string) {
		if status, body, ok := linearFieldStubs(call); ok {
			return status, body
		}
		return http.StatusOK, `{"data":{"issueUpdate":{"success":true,
			"issue":{"identifier":"TCL-1","team":{"key":"TCL"}}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/update", map[string]any{
		"identifier": "TCL-1", "project": "Next", "labels": []string{"bug"},
	})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	var checked int
	for _, call := range rec.snapshot() {
		var want string
		switch {
		case strings.Contains(call.Query, "ProjectResolve"):
			// The team is ANDed with the name, not ORed beside it: an `or` here
			// would match every project named "Next" in the workspace.
			want = `{"accessibleTeams":{"some":{"key":{"eqIgnoreCase":"TCL"}}}}`
		case strings.Contains(call.Query, "LabelResolve"):
			// Team-or-workspace-wide, and that whole alternative ANDed with the
			// names — the one place a non-team clause is deliberately allowed.
			want = `{"or":[{"team":{"key":{"eqIgnoreCase":"TCL"}}},{"team":{"null":true}}]}`
		default:
			continue
		}
		filter, ok := call.Variables["filter"].(map[string]any)
		require.True(t, ok)
		clauses, ok := filter["and"].([]any)
		require.True(t, ok, "a scoped lookup must AND its team clause, not merely mention the team")

		var found bool
		for _, clause := range clauses {
			encoded, err := json.Marshal(clause)
			require.NoError(t, err)
			if string(encoded) == want {
				found = true
			}
		}
		assert.True(t, found, "expected an ANDed %s in %v", want, filter)
		checked++
	}
	assert.Equal(t, 2, checked, "both scoped lookups must have run and been checked")
}

// TestLinearProxy_LargeBodyIsAccepted — the skill tells agents to use
// --body-file "for anything multi-line", and a progress report is routinely
// several kilobytes. A transport-level cap below the validator's own limit
// would reject those with a raw "request body too large" that names neither
// the real limit nor the field.
func TestLinearProxy_LargeBodyIsAccepted(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))
	rec.response = func(call linearCall) (int, string) {
		if strings.Contains(call.Query, "query IssueView") {
			return http.StatusOK, issueJSON("TCL-1", "TCL")
		}
		return http.StatusOK, `{"data":{"commentCreate":{"success":true,"comment":{"url":"u","createdAt":"t"}}}}`
	}

	body := strings.Repeat("progress report line\n", 3000) // ~60 KB
	res := linearPost(t, f, "/v1/linear/issue/comment",
		map[string]any{"identifier": "TCL-1", "body": body})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	calls := rec.snapshot()
	input := calls[len(calls)-1].Variables["input"].(map[string]any)
	assert.Equal(t, body, input["body"], "the body must arrive intact")
}

// TestLinearProxy_OversizeBodyIsRefusedByName — past the real limit the
// refusal must be the validator's, which names the limit, not the transport's.
func TestLinearProxy_OversizeBodyIsRefusedByName(t *testing.T) {
	f, _ := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))

	res := linearPost(t, f, "/v1/linear/issue/comment", map[string]any{
		"identifier": "TCL-1",
		"body":       strings.Repeat("x", 300*1024),
	})
	assert.Equal(t, http.StatusBadRequest, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "maximum",
		"the refusal should state the limit rather than report a transport failure")
}

// TestLinearProxy_CommentsAreRenderedOldestFirst — Linear's connections return
// the newest first (there is no direction control on `first:`), which is the
// right SET but the wrong ORDER to read a discussion in. Reversing the meaning
// of a "then we decided…" exchange is a silent failure, so the ordering is
// pinned here against a response in the order Linear really sends.
func TestLinearProxy_CommentsAreRenderedOldestFirst(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) {
		// Newest first, as Linear sends it.
		return http.StatusOK, `{"data":{"issue":{"identifier":"TCL-1","title":"t","url":"u",
			"team":{"key":"TCL"},"comments":{"nodes":[
				{"body":"THIRD","createdAt":"2026-08-03T00:00:00Z"},
				{"body":"SECOND","createdAt":"2026-08-02T00:00:00Z"},
				{"body":"FIRST","createdAt":"2026-08-01T00:00:00Z"}
			]}}}}`
	}

	res := linearPost(t, f, "/v1/linear/issue/comments", map[string]any{"identifier": "TCL-1"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	out := res.Body.String()
	first, second, third := strings.Index(out, "FIRST"), strings.Index(out, "SECOND"), strings.Index(out, "THIRD")
	require.NotEqual(t, -1, first)
	assert.Less(t, first, second, "the oldest comment must be rendered first")
	assert.Less(t, second, third, "the thread must read in chronological order")
}

// TestLinearProxy_MissingIssueIsNotFoundNotABug — 502 is documented as "a
// tclaude bug, do not retry" or "could not reach Linear". A typo'd issue
// number is neither, and telling an agent to escalate one wastes a human.
func TestLinearProxy_MissingIssueIsNotFoundNotABug(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) {
		return http.StatusBadRequest, `{"errors":[{"message":"Entity not found: Issue - Could not find referenced Issue.",
			"extensions":{"type":"invalid input","code":"INVALID_INPUT"}}]}`
	}

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-99999"})
	assert.Equal(t, http.StatusNotFound, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "not_found")
	assert.NotContains(t, res.Body.String(), "linear_schema_drift")
}

// TestLinearProxy_WriteVerbsConfirmTheTeamBeforeWriting generalises the
// comment-path test to the other two write verbs, which run the same
// read-then-refuse sequence and had no coverage of their own.
func TestLinearProxy_WriteVerbsConfirmTheTeamBeforeWriting(t *testing.T) {
	for _, tc := range []struct {
		name, path, mutation string
		body                 map[string]any
	}{
		{
			name: "update", path: "/v1/linear/issue/update", mutation: "mutation IssueUpdate",
			body: map[string]any{"identifier": "TCL-1", "title": "Renamed"},
		},
		{
			name: "link", path: "/v1/linear/issue/link", mutation: "mutation AttachmentLink",
			body: map[string]any{"identifier": "TCL-1", "url": "https://example.com/pr/1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
			require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))
			rec.response = func(call linearCall) (int, string) {
				if strings.Contains(call.Query, "query IssueView") {
					// The identifier says TCL; Linear says otherwise.
					return http.StatusOK, issueJSON("SECRET-9", "SECRET")
				}
				return http.StatusOK, `{"data":{}}`
			}

			res := linearPost(t, f, tc.path, tc.body)
			assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
			for _, call := range rec.snapshot() {
				assert.NotContains(t, call.Query, tc.mutation,
					"a refused write must not have run the mutation")
			}
		})
	}
}

// TestLinearProxy_LinkRefusesNonHTTPURLs — an attachment renders as a
// clickable link in the operator's workspace.
func TestLinearProxy_LinkRefusesNonHTTPURLs(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))

	for _, bad := range []string{
		"javascript:alert(1)",
		"data:text/html,<script>",
		"file:///etc/passwd",
		"ftp://example.com/x",
	} {
		res := linearPost(t, f, "/v1/linear/issue/link",
			map[string]any{"identifier": "TCL-1", "url": bad})
		assert.Equal(t, http.StatusBadRequest, res.Code, "%q should be refused; body=%s", bad, res.Body.String())
	}
	assert.False(t, rec.sawAnyCall())
}

// TestLinearProxy_CreateRequiresAnAllowListedTeam — `issue create` names its
// team directly, which makes it the one verb where the allow-list is the only
// thing standing between an agent and any team in the workspace.
func TestLinearProxy_CreateRequiresAnAllowListedTeam(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"}, func(c *config.LinearProxyConfig) { c.AllowWrite = true })
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearWrite, "test"))

	res := linearPost(t, f, "/v1/linear/issue/create",
		map[string]any{"team": "SECRET", "title": "Backdoor"})
	assert.Equal(t, http.StatusForbidden, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "team_not_allowed")
	assert.False(t, rec.sawAnyCall())
}

// --- error surfacing ---

// TestLinearProxy_GraphQLErrorsSurfaceUsefully — a GraphQL error arrives with
// HTTP 200, so a proxy that only checked the status would report success on a
// failed call.
func TestLinearProxy_GraphQLErrorsSurfaceUsefully(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) {
		return http.StatusOK, `{"errors":[{"message":"Authentication required, not authenticated",
			"extensions":{"code":"AUTHENTICATION_ERROR","userPresentableMessage":"You need to authenticate."}}]}`
	}

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	assert.Equal(t, http.StatusServiceUnavailable, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "linear_auth")
	assert.Contains(t, res.Body.String(), "You need to authenticate.")
}

// TestLinearProxy_SchemaDriftIsNamedAsSuch — a validation failure is a tclaude
// bug, not a bad request, and saying so is what stops an agent retrying a call
// that can never succeed.
func TestLinearProxy_SchemaDriftIsNamedAsSuch(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) {
		return http.StatusBadRequest, `{"errors":[{"message":"Cannot query field \"titel\" on type \"Issue\".",
			"extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	}

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	assert.Equal(t, http.StatusBadGateway, res.Code, "body=%s", res.Body.String())
	assert.Contains(t, res.Body.String(), "linear_schema_drift")
	assert.Contains(t, res.Body.String(), "tclaude bug")
}

// TestLinearProxy_KeyIsSentButNeverReturned — the whole point of the proxy is
// that the agent does not hold the credential, so it must not come back in a
// response either.
func TestLinearProxy_KeyIsSentButNeverReturned(t *testing.T) {
	f, rec := linearWorld(t, []string{"TCL"})
	require.NoError(t, db.GrantAgentPermission(linearProxyTestConv, agentd.PermLinearRead, "test"))
	rec.response = func(linearCall) (int, string) { return http.StatusOK, issueJSON("TCL-1", "TCL") }

	res := linearPost(t, f, "/v1/linear/issue/view", map[string]any{"identifier": "TCL-1"})
	require.Equal(t, http.StatusOK, res.Code, "body=%s", res.Body.String())

	assert.Equal(t, "lin_api_testkey", rec.only(t).Key, "the daemon must authenticate with the operator's key")
	assert.NotContains(t, res.Body.String(), "lin_api_testkey",
		"the key must never reach the agent")
}
