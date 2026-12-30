package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

const sandboxImplAssignedBody = `{
	"conv_id":"5f8c1e2a-1111-2222-3333-444455556666",
	"agent_id":"agt_abc","harness":"claude",
	"sandbox_implementation":"resource-only",
	"previous_sandbox_implementation":"harness-builtin",
	"sandbox":"off","sandbox_source":"operator sandbox assignment",
	"online":false,"resource_cgroup":true
}`

func TestRunSandboxImplSet_PostsTheSelectorAndBody(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, func(method, path string) (int, string, string) {
		assert.Equal(t, http.MethodPost, method)
		assert.Equal(t, "/v1/agent/legacy-worker/sandbox", path)
		return 200, "", sandboxImplAssignedBody
	})

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{
		Agent: "legacy-worker", Implementation: "resource-only",
	}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	require.Len(t, calls, 1)
	body, ok := calls[0].body.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "resource-only", body["implementation"])
	assert.Equal(t, "", body["sandbox"], "an unpinned mode is sent empty, not omitted")

	out := stdout.String()
	assert.Contains(t, out, "harness-builtin → resource-only",
		"the operator needs to see what the assignment replaced")
	assert.Contains(t, out, "per-agent cgroup: yes")
	assert.Contains(t, out, "wake the agent")
}

func TestRunSandboxImplSet_MoveOutIsRefusedWithoutYes(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, func(_, _ string) (int, string, string) {
		if len(calls) == 1 {
			return http.StatusConflict, sandboxMoveOutConfirmCode, ""
		}
		return http.StatusOK, "", sandboxImplAssignedBody
	})
	params := &sandboxImplSetParams{Agent: "legacy-worker", Implementation: "harness-builtin"}

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(params, &stdout, &stderr)
	assert.NotEqual(t, rcOK, rc)
	assert.Contains(t, stderr.String(), "stub error", "the daemon's facts are printed")
	assert.Contains(t, stderr.String(), "--yes")
	assert.NotContains(t, calls[0].body, "confirm_move_out")

	params.Yes = true
	stdout.Reset()
	stderr.Reset()
	require.Equal(t, rcOK, runSandboxImplSet(params, &stdout, &stderr), "stderr=%s", stderr.String())
	require.Len(t, calls, 2)
	assert.Equal(t, true, calls[1].body.(map[string]any)["confirm_move_out"])
}

func TestRunSandboxImplSet_RestartIsSentAndReported(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"conv_id":"conv-legacy","sandbox_implementation":"resource-only",
		"previous_sandbox_implementation":"harness-builtin","online":true,"restart":"resumed"}`))

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{
		Agent: "legacy-worker", Implementation: "resource-only", Restart: true,
	}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	require.Len(t, calls, 1)
	body, ok := calls[0].body.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, body["restart"])
	out := stdout.String()
	assert.Contains(t, out, "restarted")
	assert.NotContains(t, out, "applies to its next launch",
		"a restarted agent already runs under the new posture")
}

func TestRunSandboxImplSet_RestartPrintsWhatTheRelaunchReports(t *testing.T) {
	for _, tc := range []struct {
		warning string
		applied bool
	}{
		{"profiles could not be applied; " + agentwire.RelaunchFallbackNote, false},
		{"a standing notice", true},
	} {
		var calls []capturedReq
		stubDaemon(t, &calls, ok(`{"conv_id":"conv-legacy","sandbox_implementation":"tclaude-layer",
			"online":true,"restart":"resumed","warnings":["`+tc.warning+`"],"changes":["filesystem rules: 1 added, 0 removed"]}`))

		var stdout, stderr bytes.Buffer
		rc := runSandboxImplSet(&sandboxImplSetParams{
			Agent: "legacy-worker", Implementation: "tclaude-layer", Restart: true,
		}, &stdout, &stderr)

		require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
		out := stdout.String()
		assert.Contains(t, out, "Warning: "+tc.warning)
		assert.Contains(t, out, "Changed since last launch: filesystem rules: 1 added")
		assert.Contains(t, out, "restarted: the agent is running")
		assert.Equal(t, tc.applied, strings.Contains(out, "under the new sandbox posture"), out)
	}
}

func TestRunSandboxImplShow_SaysWhetherOmittedProfilesReturn(t *testing.T) {
	for body, want := range map[string]string{
		`"sandbox_profiles_omitted":true`:                                         "omitted (the agent's launches omit every",
		`"sandbox_profiles_omitted":true,"sandbox_profiles_omitted_derived":true`: "none now (the current sandbox can't carry one",
	} {
		var calls []capturedReq
		stubDaemon(t, &calls, ok(`{"conv_id":"conv-legacy","sandbox_implementation":"off",`+body+`}`))
		var stdout, stderr bytes.Buffer
		require.Equal(t, rcOK, runSandboxImplShow(&sandboxImplShowParams{Agent: "legacy-worker"}, &stdout, &stderr), stderr.String())
		assert.Contains(t, stdout.String(), want)
	}
}

func TestRunSandboxImplSet_PinsAnExplicitMode(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(sandboxImplAssignedBody))

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{
		Agent: "legacy-worker", Implementation: "harness-builtin", Sandbox: "on",
	}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	require.Len(t, calls, 1)
	body, ok := calls[0].body.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "on", body["sandbox"])
}

// A misspelling is caught locally against the closed set, so the operator gets
// the valid values back instead of a round-trip. The daemon still validates
// against the resolved harness and host, which is the authoritative refusal.
func TestRunSandboxImplSet_RejectsAnUnknownImplementationWithoutCallingTheDaemon(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(sandboxImplAssignedBody))

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{
		Agent: "legacy-worker", Implementation: "resource_only",
	}, &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	assert.Contains(t, stderr.String(), "invalid sandbox implementation")
	assert.Empty(t, calls, "a value the closed set rejects never reaches the daemon")
}

func TestRunSandboxImplSet_RequiresAnAgentSelector(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(sandboxImplAssignedBody))

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{
		Agent: "  ", Implementation: "resource-only",
	}, &stdout, &stderr)

	assert.Equal(t, rcInvalidArg, rc)
	assert.Empty(t, calls)
}

func TestRunSandboxImplShow_GetsAndRenders(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, func(method, path string) (int, string, string) {
		assert.Equal(t, http.MethodGet, method)
		assert.Equal(t, "/v1/agent/some%20agent/sandbox", path)
		return 200, "", `{
			"conv_id":"5f8c1e2a-1111-2222-3333-444455556666",
			"sandbox_implementation":"harness-builtin",
			"sandbox":"on","sandbox_source":"group default profile \"confined\"",
			"online":true,"resource_cgroup":false
		}`
	})

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplShow(&sandboxImplShowParams{Agent: "some agent"}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, "sandbox implementation harness-builtin")
	assert.NotContains(t, out, "→", "a read replaced nothing")
	assert.Contains(t, out, `harness sandbox mode: on (chosen by group default profile "confined")`)
	assert.Contains(t, out, "the agent is running")
	assert.NotContains(t, out, "per-agent cgroup")
}

func TestRunSandboxImplShow_JSONEmitsTheWireShape(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(sandboxImplAssignedBody))

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplShow(&sandboxImplShowParams{Agent: "legacy-worker", JSON: true}, &stdout, &stderr)

	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	assert.True(t, strings.HasPrefix(strings.TrimSpace(stdout.String()), "{"))
	assert.Contains(t, stdout.String(), `"sandbox_implementation": "resource-only"`)
}

func TestRunSandboxImplSet_ProfileOnlyChangeOmitsTheImplementation(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"conv_id":"conv-legacy","sandbox_implementation":"harness-builtin",
		"sandbox_profile":"strict","sandbox_profile_pending":true,"previous_sandbox_profile":"loose","online":false}`))

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{Agent: "legacy-worker", SandboxProfile: "strict"}, &stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	require.Len(t, calls, 1)
	body := calls[0].body.(map[string]any)
	assert.Equal(t, "", body["implementation"], "no implementation change is asked for")
	assert.Equal(t, "strict", body["sandbox_profile"])
	assert.Contains(t, stdout.String(), "explicit sandbox profile: loose → strict")
	assert.Contains(t, stdout.String(), "wake the agent")
}

func TestRunSandboxImplSet_NoProfileSendsAnEmptyProfile(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, ok(`{"conv_id":"conv-legacy","sandbox_implementation":"harness-builtin","sandbox_profile":""}`))

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{Agent: "legacy-worker", NoProfile: true}, &stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	require.Len(t, calls, 1)
	profile, present := calls[0].body.(map[string]any)["sandbox_profile"]
	assert.True(t, present)
	assert.Equal(t, "", profile)
}

func TestRunSandboxImplSet_RequiresSomethingToChange(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{Agent: "legacy-worker"}, &stdout, &stderr)
	assert.Equal(t, rcInvalidArg, rc)
	assert.Contains(t, stderr.String(), "--sandbox-profile")
}

// A daemon older than the /sandbox route refuses it as an unknown verb; the
// CLI then retries the deprecated /sandbox-impl spelling it does serve.
func TestRunSandboxImplSet_FallsBackToTheLegacyRouteOnAnOlderDaemon(t *testing.T) {
	prevAvail, prevReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = prevAvail, prevReq })
	DaemonAvailableImpl = func() bool { return true }
	var paths []string
	agentwire.DaemonRequestImpl = func(_, path string, _, out any, _ agentwire.DaemonOpts) error {
		paths = append(paths, path)
		if strings.HasSuffix(path, "/sandbox") {
			return &agentwire.DaemonError{Status: http.StatusNotFound, Code: "not_found",
				Msg: "unknown verb sandbox for /v1/agent/{selector}/..."}
		}
		return json.Unmarshal([]byte(sandboxImplAssignedBody), out)
	}

	var stdout, stderr bytes.Buffer
	rc := runSandboxImplSet(&sandboxImplSetParams{
		Agent: "legacy-worker", Implementation: "resource-only",
	}, &stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	assert.Equal(t, []string{"/v1/agent/legacy-worker/sandbox", "/v1/agent/legacy-worker/sandbox-impl"}, paths)
}

// A selector that does not resolve is a 404 too, but not an unknown verb: it
// is reported, not retried.
func TestRunSandboxImplShow_DoesNotRetryAnUnresolvedAgent(t *testing.T) {
	var calls []capturedReq
	stubDaemon(t, &calls, func(_, _ string) (int, string, string) {
		return http.StatusNotFound, "not_found", ""
	})
	var stdout, stderr bytes.Buffer
	rc := runSandboxImplShow(&sandboxImplShowParams{Agent: "nobody"}, &stdout, &stderr)
	assert.NotEqual(t, rcOK, rc)
	assert.Len(t, calls, 1)
}

func TestSandboxImplLegacyCmd_IsDeprecatedAndHidden(t *testing.T) {
	cmd := sandboxImplLegacyCmd()
	assert.Equal(t, "sandbox-impl", cmd.Name())
	assert.True(t, cmd.Hidden)
	assert.Contains(t, cmd.Deprecated, "tclaude agent sandbox")
	set, _, err := cmd.Find([]string{"set"})
	require.NoError(t, err)
	assert.Contains(t, set.Deprecated, "tclaude agent sandbox set")
	assert.Equal(t, "sandbox", sandboxCmd().Name())
}
