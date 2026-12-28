package agent

import (
	"bytes"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/selfupdate"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestUpdateCLIRoutesValidationAndJobOutput(t *testing.T) {
	oldAvail, oldReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = oldAvail, oldReq })
	DaemonAvailableImpl = func() bool { return true }
	calls := 0
	agentwire.DaemonRequestImpl = func(method, path string, in, out any, opts agentwire.DaemonOpts) error {
		calls++
		require.True(t, opts.NoRetry)
		require.Equal(t, 20*time.Second, opts.Timeout)
		require.Equal(t, "POST", method)
		require.Equal(t, "/v1/federation/peer/bob%20node/node/update", path)
		require.Equal(t, selfupdate.Request{Action: "apply", Version: "v1.2.3"}, in)
		return json.Unmarshal([]byte(`{"id":"0123456789abcdef0123456789abcdef","action":"apply","version":"v1.2.3","state":"running","warnings":["source\u001b[31m\nwarning"],"peer_view":{"included":["node.update"]}}`), out)
	}
	var stdout, stderr bytes.Buffer
	require.Equal(t, rcInvalidArg, runUpdate(&updateParams{Apply: true, Rollback: true}, &stdout, &stderr))
	require.Zero(t, calls)
	require.Equal(t, rcInvalidArg, runUpdate(&updateParams{Apply: true, Version: "latest"}, &stdout, &stderr))
	require.Zero(t, calls)
	stdout.Reset()
	stderr.Reset()
	require.Zero(t, runUpdate(&updateParams{Node: "bob node", Apply: true, Version: "v1.2.3", NoWait: true, JSON: true}, &stdout, &stderr))
	require.Contains(t, stdout.String(), "peer_view")
	require.NotContains(t, stderr.String(), "\x1b")
	agentwire.DaemonRequestImpl = func(method, path string, in, out any, opts agentwire.DaemonOpts) error {
		require.Equal(t, "GET", method)
		require.Equal(t, "/v1/node/update/jobs/0123456789abcdef0123456789abcdef", path)
		return json.Unmarshal([]byte(`{"id":"0123456789abcdef0123456789abcdef","action":"check","version":"v1.2.3","current_version":"v1.2.2","update_available":true,"state":"succeeded"}`), out)
	}
	stdout.Reset()
	stderr.Reset()
	require.Zero(t, runUpdate(&updateParams{Job: "0123456789abcdef0123456789abcdef"}, &stdout, &stderr))
	require.Contains(t, stdout.String(), "update available: true")
}

func TestUpdateCLIDryRunPrintsThePlan(t *testing.T) {
	oldAvail, oldReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = oldAvail, oldReq })
	DaemonAvailableImpl = func() bool { return true }
	ready := false
	agentwire.DaemonRequestImpl = func(method, path string, in, out any, opts agentwire.DaemonOpts) error {
		require.Equal(t, "GET", method)
		require.Equal(t, "/v1/federation/peer/bob/node/update/preflight", path)
		body, _ := json.Marshal(selfupdate.Plan{Method: "custom", Ready: ready, CurrentVersion: "v1.0.0",
			Checks:     []selfupdate.PlanCheck{{Name: "Command", State: "fail", Detail: "No custom command is set"}},
			Steps:      []string{"Run the node's custom command"},
			NotChecked: []string{"What the custom command does"}})
		return json.Unmarshal(body, out)
	}
	var stdout, stderr bytes.Buffer
	require.Equal(t, rcInvalidArg, runUpdate(&updateParams{DryRun: true, Apply: true}, &stdout, &stderr))
	require.Equal(t, rcIOFailure, runUpdate(&updateParams{Node: "bob", DryRun: true}, &stdout, &stderr), "a failed check exits non-zero")
	out := stdout.String()
	require.Contains(t, out, "custom: would fail")
	require.Contains(t, out, "[FAIL] Command: No custom command is set")
	require.Contains(t, out, "1. Run the node's custom command")
	require.Contains(t, out, "Not checked:")
	ready = true
	stdout.Reset()
	require.Zero(t, runUpdate(&updateParams{Node: "bob", DryRun: true}, &stdout, &stderr))
	require.Contains(t, stdout.String(), "custom: ready")
}

// An apply says before and after which version it is, and warnings that come
// up during the update are printed too, once.
func TestUpdateCLIPrintsBeforeAndAfter(t *testing.T) {
	oldAvail, oldReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = oldAvail, oldReq })
	DaemonAvailableImpl = func() bool { return true }
	apply := func(end selfupdate.Job) (int, string, string) {
		agentwire.DaemonRequestImpl = func(method, _ string, _, out any, _ agentwire.DaemonOpts) error {
			job := selfupdate.Job{ID: strings.Repeat("a", 32), Action: "apply", CurrentVersion: "v1.0.0", Version: "v1.1.0", State: "running", Phase: "staging", Warnings: []string{"standing"}}
			if method == http.MethodGet {
				end.ID, end.Action, end.CurrentVersion, end.Version = job.ID, job.Action, job.CurrentVersion, job.Version
				end.Warnings = append([]string{"standing"}, end.Warnings...)
				job = end
			}
			raw, err := json.Marshal(job)
			require.NoError(t, err)
			*out.(*json.RawMessage) = raw
			return nil
		}
		var stdout, stderr bytes.Buffer
		rc := runUpdate(&updateParams{Apply: true}, &stdout, &stderr)
		return rc, stdout.String(), stderr.String()
	}

	rc, stdout, stderr := apply(selfupdate.Job{State: "succeeded", InstalledVersion: "v1.1.0"})
	require.Zero(t, rc)
	require.Contains(t, stderr, "Installed: v1.0.0; updating to: v1.1.0")
	require.Contains(t, stdout, "Installed: v1.1.0, before v1.0.0")
	require.Equal(t, 1, strings.Count(stderr, "standing"))

	// A package manager that has no newer version yet.
	rc, stdout, stderr = apply(selfupdate.Job{State: "succeeded", InstalledVersion: "v1.0.0", Warnings: []string{"homebrew has no newer tclaude than v1.0.0 yet"}})
	require.Zero(t, rc)
	require.Contains(t, stdout, "Installed: still v1.0.0, not v1.1.0")
	require.Contains(t, stderr, "Warning: homebrew has no newer tclaude")

	rc, stdout, stderr = apply(selfupdate.Job{State: "failed", Error: "tclaude is still v1.0.0, not v1.1.0"})
	require.Equal(t, rcIOFailure, rc)
	require.NotContains(t, stdout, "Installed:")
	require.Contains(t, stderr, "still v1.0.0, not v1.1.0")
}

// A check says that it installed nothing, and what does: plain tclaude
// update only checks.
func TestUpdateCLICheckSaysThatNothingWasInstalled(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		available *bool
		node      string
		want      string
	}{
		{&yes, "", "nothing was installed. To install it: tclaude update --apply\n"},
		{&yes, "bob node", "tclaude update --apply --node 'bob node'\n"},
		{nil, "", "nothing was installed"},
		{&no, "", ""},
	} {
		raw, err := json.Marshal(selfupdate.Job{Action: "check", State: "succeeded", CurrentVersion: "v1.0.0", Version: "v1.1.0", UpdateAvailable: tc.available})
		require.NoError(t, err)
		var stdout, stderr bytes.Buffer
		require.Zero(t, printUpdateResult(&updateParams{Node: tc.node}, raw, &stdout, &stderr))
		if tc.want == "" {
			require.NotContains(t, stdout.String(), "installed")
			continue
		}
		require.Contains(t, stdout.String(), tc.want)
	}
}

// Plain tclaude update at a terminal asks whether to install what it found;
// only a yes installs.
func TestUpdateCLIAsksToInstallAtATerminal(t *testing.T) {
	oldAvail, oldReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = oldAvail, oldReq })
	DaemonAvailableImpl = func() bool { return true }
	for _, tc := range []struct {
		name        string
		p           updateParams
		answer      string
		interactive bool
		available   bool
		asks        bool
		installs    bool
		status      selfupdate.Status
	}{
		{name: "yes", answer: "y\n", interactive: true, available: true, asks: true, installs: true},
		{name: "no", answer: "n\n", interactive: true, available: true, asks: true},
		{name: "enter", answer: "\n", interactive: true, available: true, asks: true},
		{name: "end of input", interactive: true, available: true, asks: true},
		{name: "a peer", p: updateParams{Node: "bob"}, answer: "yes\n", interactive: true, available: true, asks: true, installs: true},
		{name: "no terminal", answer: "y\n", available: true},
		{name: "json", p: updateParams{JSON: true}, answer: "y\n", interactive: true, available: true},
		{name: "an explicit check", p: updateParams{Check: true}, answer: "y\n", interactive: true, available: true},
		{name: "nothing newer", answer: "y\n", interactive: true},
		{name: "no wait", p: updateParams{NoWait: true}, answer: "y\n", interactive: true, available: true},
		{name: "only notifies", answer: "y\n", interactive: true, available: true, status: selfupdate.Status{ChosenMethod: selfupdate.MethodManual}},
		{name: "package managed", answer: "y\n", interactive: true, available: true, status: selfupdate.Status{Binaries: []selfupdate.Binary{{Name: "tclaude", ManagedBy: selfupdate.ManagerHomebrew}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actions, paths []string
			agentwire.DaemonRequestImpl = func(method, path string, in, out any, _ agentwire.DaemonOpts) error {
				if method == http.MethodGet {
					raw, err := json.Marshal(tc.status)
					require.NoError(t, err)
					*out.(*json.RawMessage) = raw
					return nil
				}
				req := in.(selfupdate.Request)
				actions, paths = append(actions, req.Action), append(paths, path)
				raw, err := json.Marshal(selfupdate.Job{ID: strings.Repeat("a", 32), Action: req.Action, State: "succeeded", CurrentVersion: "v1.0.0", Version: "v1.1.0", UpdateAvailable: &tc.available})
				require.NoError(t, err)
				*out.(*json.RawMessage) = raw
				return nil
			}
			var stdout, stderr bytes.Buffer
			require.Zero(t, runUpdateAsking(&tc.p, strings.NewReader(tc.answer), tc.interactive, &stdout, &stderr))
			require.Equal(t, tc.asks, strings.Contains(stdout.String(), "Install v1.1.0 now? [y/N]"))
			want := []string{"check"}
			if tc.installs {
				want = append(want, "apply")
			}
			require.Equal(t, want, actions)
			for _, path := range paths {
				require.Equal(t, updateAPIPath(tc.p.Node, ""), path)
			}
		})
	}
}
