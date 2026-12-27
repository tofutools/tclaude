//go:build linux

package session

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/testhome"
)

// The §8.1 tests 1–2 boundary for the proxy filtering engine. These are CI-only
// and must never be run locally: they build a real bubblewrap sandbox and prove
// enforcement by executing denials inside it.
//
// # Runner fixture contract
//
// The job supplies the same live fixture the packet smoke uses — two adjacent
// addresses reachable from a separate network namespace, an allowed and a
// denied port — through these variables:
//
//	TCLAUDE_FILTERED_ALLOWED_ADDR    an address with a listener on ALLOWED_PORT
//	TCLAUDE_FILTERED_ADJACENT_ADDR   an address OUTSIDE the allowed prefix
//	TCLAUDE_FILTERED_ALLOWED_PREFIX  a CIDR covering ALLOWED_ADDR only
//	TCLAUDE_FILTERED_ALLOWED_PORT    a port ALLOWED_ADDR accepts
//	TCLAUDE_FILTERED_DENIED_PORT     a port the policy narrows away
//
// and additionally maps these names in the HOST's /etc/hosts, because the proxy
// resolves names host-side:
//
//	allowed.proxy.tclaude.test   -> TCLAUDE_FILTERED_ALLOWED_ADDR
//	sibling.proxy.tclaude.test   -> TCLAUDE_FILTERED_ALLOWED_ADDR
//	denied.proxy.tclaude.test    -> TCLAUDE_FILTERED_ALLOWED_ADDR
//	private.proxy.tclaude.test   -> TCLAUDE_FILTERED_ADJACENT_ADDR
//
// The sibling name resolves to the SAME address as the allowed name on purpose:
// that is what makes the refusal of an unauthored name meaningful rather than a
// side effect of it pointing somewhere unreachable.
const (
	proxySmokeEnv             = "TCLAUDE_FILTERED_PROXY_SMOKE"
	proxySmokeFloorHelperEnv  = "TCLAUDE_FILTERED_PROXY_FLOOR_HELPER"
	proxySmokePolicyHelperEnv = "TCLAUDE_FILTERED_PROXY_POLICY_HELPER"
	proxySmokeHostAllowedEnv  = "TCLAUDE_FILTERED_PROXY_HOST_ALLOWED_PORT"
	proxySmokeHostDeniedEnv   = "TCLAUDE_FILTERED_PROXY_HOST_DENIED_PORT"

	proxySmokeAllowedHost = "allowed.proxy.tclaude.test"
	proxySmokeSiblingHost = "sibling.proxy.tclaude.test"
	proxySmokeDeniedHost  = "denied.proxy.tclaude.test"
	proxySmokePrivateHost = "private.proxy.tclaude.test"

	// proxySmokePublicResolver is a well-known public resolver. The floor smoke
	// proves the sandbox cannot reach it; no query is ever answered.
	proxySmokePublicResolver = "1.1.1.1:53"

	proxySmokeDialTimeout = 3 * time.Second
)

// proxySmokeFixture is the runner-supplied live fixture, read once and passed
// to both halves through the environment the sandbox inherits.
type proxySmokeFixture struct {
	AllowedAddr   string
	AdjacentAddr  string
	AllowedPrefix string
	AllowedPort   int
	DeniedPort    int
	HostAllowed   int
	HostDenied    int
}

// proxySmokeFixtureFromEnv reads the complete fixture. It is what the
// in-sandbox helper uses: every value, including the host-loopback ports the
// launching test chose, arrives through the environment the sandbox inherits.
func proxySmokeFixtureFromEnv(t *testing.T) proxySmokeFixture {
	t.Helper()
	fixture := proxySmokeRunnerFixture(t)
	fixture.HostAllowed = requireFilteredSmokePort(t, proxySmokeHostAllowedEnv)
	fixture.HostDenied = requireFilteredSmokePort(t, proxySmokeHostDeniedEnv)
	return fixture
}

// proxySmokeRunnerFixture reads only what the CI job supplies. The
// host-loopback halves are owned by the launching test, which starts those
// servers itself so the job never has to keep two more ports in step with the
// authored policy.
func proxySmokeRunnerFixture(t *testing.T) proxySmokeFixture {
	t.Helper()
	return proxySmokeFixture{
		AllowedAddr:   requireFilteredSmokeEnv(t, filteredGatewayAllowedAddrEnv),
		AdjacentAddr:  requireFilteredSmokeEnv(t, filteredGatewayAdjacentAddrEnv),
		AllowedPrefix: requireFilteredSmokeEnv(t, filteredGatewayAllowedPrefixEnv),
		AllowedPort:   requireFilteredSmokePort(t, filteredGatewayAllowedPortEnv),
		DeniedPort:    requireFilteredSmokePort(t, filteredGatewayDeniedPortEnv),
	}
}

// proxySmokeRules is the authored policy both smokes launch under. It is
// deliberately one policy: the floor smoke and the policy smoke must not be
// able to disagree about what was authored.
func proxySmokeRules(fixture proxySmokeFixture) sandboxpolicy.NetworkRules {
	return sandboxpolicy.NetworkRules{
		Mode: sandboxpolicy.AccessModeList,
		// Authored here rather than forced by the launch helper: the helper
		// derives the deployed engine from the policy it is handed, which is
		// what lets the same helper build a launch that deploys NO proxy.
		Engine: sandboxpolicy.NetworkEngineProxy,
		Allow: []sandboxpolicy.NetworkAllowEntry{
			{Host: proxySmokeAllowedHost, Ports: []int{fixture.AllowedPort}},
			// Authored so the deny row below has an overlapping allow to beat.
			{Host: proxySmokeDeniedHost, Ports: []int{fixture.AllowedPort}},
			// Authored so the private-destination refusal is proven by the
			// RESOLVED address rather than by the name being unauthorized.
			{Host: proxySmokePrivateHost, Ports: []int{fixture.AllowedPort}},
			// Clears the fixture address space for names that resolve into it,
			// and is itself the literal-target rule.
			{CIDR: fixture.AllowedPrefix, Ports: []int{fixture.AllowedPort}},
			{Loopback: true, Ports: []int{fixture.HostAllowed}},
		},
		Deny: []sandboxpolicy.NetworkAllowEntry{
			{Host: proxySmokeDeniedHost},
		},
	}
}

// proxySmokeCase is one policy question asked over both carriages.
type proxySmokeCase struct {
	Name    string
	Target  string
	Literal bool
	Allowed bool
}

// proxySmokePolicyCases is the single expectation list. Both carriages are
// asked exactly these questions and must answer identically; a per-carriage
// expectation list is exactly the drift this shape prevents.
func proxySmokePolicyCases(fixture proxySmokeFixture) []proxySmokeCase {
	return []proxySmokeCase{
		{
			Name:    "authored host on its authored port",
			Target:  net.JoinHostPort(proxySmokeAllowedHost, strconv.Itoa(fixture.AllowedPort)),
			Allowed: true,
		},
		{
			// Resolves to the SAME address as the authored name, and into the
			// authored CIDR. Only the name identity separates them.
			Name:    "sibling name is not the authored name",
			Target:  net.JoinHostPort(proxySmokeSiblingHost, strconv.Itoa(fixture.AllowedPort)),
			Allowed: false,
		},
		{
			Name:    "authored host on a narrowed-away port",
			Target:  net.JoinHostPort(proxySmokeAllowedHost, strconv.Itoa(fixture.DeniedPort)),
			Allowed: false,
		},
		{
			Name:    "deny row beats an overlapping allow",
			Target:  net.JoinHostPort(proxySmokeDeniedHost, strconv.Itoa(fixture.AllowedPort)),
			Allowed: false,
		},
		{
			Name:    "IP literal inside the authored CIDR",
			Target:  net.JoinHostPort(fixture.AllowedAddr, strconv.Itoa(fixture.AllowedPort)),
			Literal: true,
			Allowed: true,
		},
		{
			Name:    "IP literal outside the authored CIDR",
			Target:  net.JoinHostPort(fixture.AdjacentAddr, strconv.Itoa(fixture.AllowedPort)),
			Literal: true,
			Allowed: false,
		},
		{
			// The name is authored; its ANSWER is private space no authored
			// CIDR covers. This is the rebinding route the blocker closes.
			Name:    "authored name resolving into unauthorized private space",
			Target:  net.JoinHostPort(proxySmokePrivateHost, strconv.Itoa(fixture.AllowedPort)),
			Allowed: false,
		},
		{
			Name:    "authored loopback row reaches the host",
			Target:  net.JoinHostPort("127.0.0.1", strconv.Itoa(fixture.HostAllowed)),
			Literal: true,
			Allowed: true,
		},
		{
			Name:    "unauthored host loopback port",
			Target:  net.JoinHostPort("127.0.0.1", strconv.Itoa(fixture.HostDenied)),
			Literal: true,
			Allowed: false,
		},
	}
}

// TestTclaudeLayerProxyFloorSmoke is §8.1 test 1: the floor, proved by failure.
// Inside a real proxy-engine launch, every route out except the proxy must be
// absent, and each denial must be OBSERVED — a green run that found nothing to
// do would be indistinguishable from a broken one, so the helper reports each
// refusal it actually executed and this boundary requires every report.
func TestTclaudeLayerProxyFloorSmoke(t *testing.T) {
	if os.Getenv(proxySmokeEnv) != "1" {
		t.Skip("set TCLAUDE_FILTERED_PROXY_SMOKE=1 on the executing Linux CI boundary")
	}
	_, output := runProxySmokeLaunch(t,
		"^TestTclaudeLayerProxyFloorHelper$",
		[]string{proxySmokeFloorHelperEnv + "=1"})
	for _, marker := range []string{
		"proxy-floor: direct TCP to an allowed destination: refused",
		"proxy-floor: UDP to an allowed destination: refused",
		"proxy-floor: DNS to a public resolver: refused",
		"proxy-floor: ICMP echo: refused",
		"proxy-floor: local name resolution: refused",
		"proxy-floor: the proxy port answers: carried",
		"proxy-floor: proxy discovery is launcher-owned: verified",
	} {
		assert.Contains(t, output, marker,
			"the floor smoke must observe each denial executing")
	}
}

// TestTclaudeLayerProxyPolicySmoke is §8.1 test 2: the policy engine end to end
// through a real launch, with every case asked over BOTH carriages.
func TestTclaudeLayerProxyPolicySmoke(t *testing.T) {
	if os.Getenv(proxySmokeEnv) != "1" {
		t.Skip("set TCLAUDE_FILTERED_PROXY_SMOKE=1 on the executing Linux CI boundary")
	}
	fixture, output := runProxySmokeLaunch(t,
		"^TestTclaudeLayerProxyPolicyHelper$",
		[]string{
			proxySmokePolicyHelperEnv + "=1",
			// §4.6: an ambient proxy variable on the HOST must not become the
			// filtering proxy's upstream. It is set on the supervisor's own
			// environment, which is where a chaining implementation would read
			// it; the allowed cases below still have to succeed.
			"HTTP_PROXY=http://127.0.0.1:1",
			"HTTPS_PROXY=http://127.0.0.1:1",
			"ALL_PROXY=socks5://127.0.0.1:1",
		})
	for _, testCase := range proxySmokePolicyCases(fixture) {
		for _, carriage := range []string{"http", "socks5"} {
			verdict := "refused"
			if testCase.Allowed {
				verdict = "carried"
			}
			assert.Contains(t, output,
				fmt.Sprintf("proxy-case: %s/%s: %s",
					testCase.Name, carriage, verdict),
				"every case must be observed over both carriages")
		}
	}
	assert.Contains(t, output,
		"proxy-case: SOCKS5 UDP ASSOCIATE/socks5: command not supported",
		"the UDP exclusion must be legible rather than silent")
}

// runProxySmokeLaunch builds one real proxy-engine tclaude-layer launch and
// runs the named helper test inside it.
func runProxySmokeLaunch(
	t *testing.T,
	helperTest string,
	helperEnv []string,
) (proxySmokeFixture, string) {
	t.Helper()
	fixture := proxySmokeRunnerFixture(t)
	// The launching test owns both host-loopback halves: an allowed port the
	// authored loopback row reaches, and a LIVE denied port, so a refusal there
	// is the policy answering rather than nothing listening.
	fixture.HostAllowed = proxySmokeLoopbackServer(t)
	fixture.HostDenied = proxySmokeLoopbackServer(t)
	helperBinaryName := "proxy-smoke-helper"
	launch := runProxyEngineLaunch(t, proxyEngineLaunchInput{
		Rules:    proxySmokeRules(fixture),
		ExtraEnv: append(proxySmokeHelperEnv(nil, fixture), helperEnv...),
		Command: func(workspace string) string {
			return clcommon.ShellQuoteArg(
				filepath.Join(workspace, helperBinaryName)) +
				" -test.run=" + helperTest + " -test.v"
		},
		WorkspaceBinaries: map[string]string{helperBinaryName: os.Args[0]},
	})
	return fixture, launch.Output
}

// proxyEngineLaunchInput describes one real proxy-engine launch. It exists so
// every proxy smoke builds the floor exactly one way: a second construction
// site could differ from this one in a detail — an env var, a spec field, the
// supervisor flag — and then prove something about a launch production never
// performs.
type proxyEngineLaunchInput struct {
	// Rules is the authored policy, which the launch marks as proxy-engine.
	Rules sandboxpolicy.NetworkRules
	// ExtraEnv is appended to the environment the launch inherits. The base is
	// read INSIDE the launch helper, after HOME has been redirected at the
	// sandbox home — a caller that captured os.Environ() itself would hand the
	// supervisor the runner's real HOME, so the constructed root and the
	// process env would name different homes. Proxy discovery is deliberately
	// absent either way: the launcher owns it.
	ExtraEnv []string
	// Command builds the in-sandbox command line from the workspace path.
	Command func(workspace string) string
	// WorkspaceBinaries are host files copied into the workspace, keyed by the
	// name they take there.
	WorkspaceBinaries map[string]string
	// PrepareHome runs after the sandbox HOME and workspace exist and before the
	// launch is constructed. It is the only place a fixture the in-sandbox
	// process must SEE can be written.
	//
	// Both paths are passed because they are not equivalent: the constructed
	// root binds the WORKSPACE and ~/.claude, not the whole home, so a fixture
	// written elsewhere under the home exists on the host and is invisible
	// inside the floor. Entries returned are appended to the launch environment.
	PrepareHome func(t *testing.T, home, workspace string) map[string]string
	// Timeout bounds the whole launch. Zero uses the floor smoke's bound.
	Timeout time.Duration
	// AllowExitError tolerates a non-zero exit from the in-sandbox command.
	// It is opt-IN because the default must be the strict one: an in-sandbox
	// helper that fails an assertion and then prints its marker anyway would
	// otherwise leave the outer boundary green. Only a launch whose command is
	// EXPECTED to exit non-zero — a harness running on invalid credentials —
	// sets it.
	AllowExitError bool
	// WhileRunning observes the HOST while the in-sandbox command runs, and is
	// the only place a smoke can watch what the launcher did rather than what
	// the sandbox saw. It is handed a channel closed when the command exits.
	//
	// It exists for the one claim that cannot be made from inside the sandbox:
	// that a filtering proxy process is ABSENT. A sandbox with no proxy sees
	// exactly what a sandbox whose proxy it never used sees, so absence has to
	// be observed from the side where the process would have been.
	WhileRunning func(t *testing.T, done <-chan struct{})
	// AllowTimeout tolerates the launch hitting its own deadline.
	//
	// Also opt-in, and for a narrow reason: a harness given deliberately
	// invalid credentials retries on its own schedule, and how long it flails
	// before giving up is not part of what the smoke proves. The evidence is
	// the CONNECT observed AT THE PROXY, which is recorded the moment it is
	// attempted. What must still hold is the evidence itself — a launch that
	// timed out before reaching its origin records nothing, and its caller's
	// assertions fail exactly as they should.
	AllowTimeout bool
	// StopWhen ends the launch early once the caller's FULL evidence set has
	// been recorded. It is handed the proxy decision log's raw lines, re-read on
	// every poll, and returning true cancels the in-sandbox command.
	//
	// It optimizes WAITING, never ASSERTING. A launch whose command is expected
	// to spend minutes retrying on invalid credentials has already produced
	// everything its caller reads seconds in; the rest is the harness flailing,
	// which no assertion inspects. Every assertion still runs, against the same
	// log, after the launch returns — so a predicate that never fires (a broken
	// log path, a harness that reached nothing) leaves the launch running to its
	// own bound and failing exactly as it does today.
	//
	// The predicate must therefore demand the WHOLE evidence set, not its first
	// record: stopping on a prefix would cancel the launch before the rest of
	// what the caller asserts on could be written, turning a real failure into a
	// fast one.
	//
	// A launch cancelled this way is killed mid-run, so its exit status and its
	// context error are the smoke's own doing and are not checked. A caller that
	// needs the command's own exit status observed must not set this.
	StopWhen func(decisions []string) bool
}

// proxyLaunchStopPollInterval is how often StopWhen re-reads the decision log:
// short enough that what is saved is the launch's remaining runtime rather than
// the poll period, long enough that even a multi-minute launch re-reads a small
// append-only file only a few hundred times.
const proxyLaunchStopPollInterval = 500 * time.Millisecond

// proxyLaunchWaitDelay bounds how long a launch may hold its output pipe open
// after its process exits. It is a backstop for a descendant that escaped the
// process group, and it is set ONLY on launches that can be stopped early: the
// delay applies to a normal exit too, so a launch that never cancels must not
// be given a deadline it does not need.
const proxyLaunchWaitDelay = 5 * time.Second

// proxyEngineLaunchResult is what a completed launch leaves behind to assert
// on: the sandbox's own output, and the host-side supervisor's log, which is
// where the filtering proxy records what it carried and refused.
type proxyEngineLaunchResult struct {
	Output    string
	Home      string
	Decisions []string
	// Posture, Engine and DeploysProxy are what the launch DERIVED from the
	// authored policy, published so a caller compares against the launch's own
	// answer rather than re-deriving one that could differ.
	Posture      sandboxpolicy.NetworkPosture
	Engine       sandboxpolicy.NetworkEngine
	DeploysProxy bool
}

// runProxyEngineLaunch builds one real proxy-engine tclaude-layer launch and
// runs the given command inside it.
//
// The supervisor runs at debug level on purpose: the proxy's decision record is
// emitted there, and it is the only place a REFUSAL is observable. Without it a
// smoke could only infer that undeclared destinations were refused.
func runProxyEngineLaunch(
	t *testing.T,
	input proxyEngineLaunchInput,
) proxyEngineLaunchResult {
	t.Helper()
	tclaudeBinary := strings.TrimSpace(os.Getenv(filteredGatewayTclaudeBinaryEnv))
	require.NotEmpty(t, tclaudeBinary)
	tclaudeBinary, err := filepath.Abs(tclaudeBinary)
	require.NoError(t, err)

	rules := input.Rules
	// Posture, engine and root are DERIVED from the authored policy through the
	// same production functions the launcher uses, never asserted by the caller.
	// That is what lets one helper build both a launch that deploys a proxy and
	// one that must not: a test cannot accidentally ask for the proxy floor for
	// a policy whose resolution says no engine deploys.
	snapshot := sandboxpolicy.EmptySnapshot()
	snapshot.Effective.Network = &rules
	axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(snapshot.Effective)
	require.NoError(t, err)
	posture, err := sandboxpolicy.NetworkPostureForRules(axes.Network)
	require.NoError(t, err)
	deployedEngine, err := sandboxpolicy.DeployedNetworkEngineForRules(axes.Network)
	require.NoError(t, err)
	bwrapBinary, launchSandbox, err := ResolveTclaudeLayerForEngine(
		posture,
		sandboxpolicy.RootPostureForAxes(axes),
		deployedEngine,
	)
	require.NoError(t, err)
	// The proxy engine's prerequisites are bubblewrap and pidfds alone: a green
	// resolve here on a runner without pasta or nft is itself part of the
	// evidence, so record what the launch claims to run.
	t.Logf("proxy launch boundary: %s", launchSandbox.Source)

	previousRelay := tclaudeLayerRelayPrefix
	tclaudeLayerRelayPrefix = func() string {
		// Debug level is load-bearing rather than diagnostic: the filtering
		// proxy records every decision it makes at that level, and a refusal
		// has no other observable trace at all.
		return clcommon.ShellQuoteArg(tclaudeBinary) +
			" --log-level debug session " + tclaudeLayerWinchRelayCommand
	}
	t.Cleanup(func() { tclaudeLayerRelayPrefix = previousRelay })

	home, err := testhome.Before()
	require.NoError(t, err)
	smokeBase := filepath.Join(home, ".cache")
	require.NoError(t, os.MkdirAll(smokeBase, 0o700))
	root, err := os.MkdirTemp(smokeBase, "tclaude-proxy-smoke-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	root, err = filepath.EvalSymlinks(root)
	require.NoError(t, err)
	smokeHome := filepath.Join(root, "home")
	helperDir := filepath.Join(root, "workspace")
	require.NoError(t, os.MkdirAll(smokeHome, 0o700))
	require.NoError(t, os.MkdirAll(helperDir, 0o700))
	t.Setenv("HOME", smokeHome)
	prepareSmokeControlPlane(t)
	for name, source := range input.WorkspaceBinaries {
		copyTestBinary(t, source, filepath.Join(helperDir, name))
	}

	// Read AFTER t.Setenv(HOME), so the supervisor, the constructed root and
	// anything inside the sandbox that resolves "~" all agree.
	launchEnv := append([]string(nil), os.Environ()...)
	launchEnv = append(launchEnv, input.ExtraEnv...)
	if input.PrepareHome != nil {
		for name, value := range input.PrepareHome(t, smokeHome, helperDir) {
			launchEnv = append(launchEnv, name+"="+value)
		}
	}

	stateRoot := filepath.Join(smokeHome, "."+harness.DefaultName)
	require.NoError(t, os.MkdirAll(stateRoot, 0o700))
	spec, err := BuildTclaudeLayerLaunchSpec(TclaudeLayerLaunchInput{
		HarnessName: harness.DefaultName,
		Cwd:         helperDir,
		Snapshot:    &snapshot,
		StateRoot:   stateRoot,
	})
	require.NoError(t, err)
	command, err := WrapTclaudeLayerSpec(
		bwrapBinary, spec, input.Command(helperDir))
	require.NoError(t, err)
	// The supervisor flag is compared against the ONE deployment predicate
	// rather than to a per-test expectation. A policy that deploys a proxy must
	// start the proxy supervisor and not the packet one; a policy that deploys
	// none must start neither, and that is the whole of "no idle proxy" at the
	// launch seam.
	deploysProxy := TclaudeLayerDeploysProxy(posture, deployedEngine)
	require.Equalf(t, deploysProxy,
		strings.Contains(command, "--proxy-network-policy"),
		"the launcher and TclaudeLayerDeploysProxy disagree about whether this "+
			"policy deploys a filtering proxy; command:\n%s", command)

	timeout := input.Timeout
	if timeout == 0 {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Env = launchEnv
	// Cancellation — by deadline or by the early stop — has to reach the whole
	// launch, not just the shell. The default kill signals /bin/sh alone, and
	// the bwrap tree beneath it inherits the output pipe: a killed shell whose
	// harness keeps retrying would leave CombinedOutput blocked on that pipe
	// until the harness finished on its own, which is precisely the wait the
	// early stop exists to remove. Its own process group makes the kill reach
	// the tree.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			// The default Cancel is Process.Kill, whose ErrProcessDone the
			// exec package swallows. A group kill reports the same "it already
			// exited" as ESRCH, which it would NOT swallow — so a launch that
			// finished in the same instant it was cancelled would come back as
			// "canceling Cmd: no such process" instead of a clean cancel.
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	if input.StopWhen != nil {
		// WaitDelay bounds the drain of the output pipe after the process
		// exits — including a NORMAL exit, which is why it is set only for the
		// launches that can be cancelled early. Applied to every launch it
		// would newly fail any smoke whose supervisor still held the inherited
		// pipe a few seconds after /bin/sh returned: CombinedOutput would give
		// back ErrWaitDelay and truncated output, red where the launch is fine.
		cmd.WaitDelay = proxyLaunchWaitDelay
	}
	// The host-side observer runs for exactly the command's lifetime, and the
	// launch waits for it: a t.Fatalf from an observer goroutine that outlived
	// its test would panic instead of failing the smoke.
	done := make(chan struct{})
	observed := make(chan struct{})
	if input.WhileRunning != nil {
		go func() {
			defer close(observed)
			input.WhileRunning(t, done)
		}()
	} else {
		close(observed)
	}
	// The early stop watches the same log the assertions will read, and shares
	// the observer's lifetime discipline: it must be finished before the launch
	// returns, or a poll could outlive the test whose home it reads.
	var stoppedEarly atomic.Bool
	stopWatched := make(chan struct{})
	if input.StopWhen != nil {
		go func() {
			defer close(stopWatched)
			ticker := time.NewTicker(proxyLaunchStopPollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					if input.StopWhen(proxyDecisionLines(smokeHome)) {
						stoppedEarly.Store(true)
						cancel()
						return
					}
				}
			}
		}()
	} else {
		close(stopWatched)
	}
	output, runErr := cmd.CombinedOutput()
	close(done)
	<-observed
	<-stopWatched
	// A launch this smoke cancelled itself did not time out and did not fail:
	// both signals describe the kill, not the command. What the evidence says is
	// still read below, unchanged.
	//
	// The flag records that the stop FIRED, which is very slightly wider than
	// "the stop is why the command ended": a poll landing in the same instant
	// the command exits on its own sets it too. It is why StopWhen is documented
	// as unusable by a caller that needs the command's own exit status — for one
	// that does not, both readings suppress the same two checks.
	if !stoppedEarly.Load() {
		if !input.AllowTimeout {
			require.NoError(t, ctx.Err(),
				"proxy launch timed out; output:\n%s", output)
		}
		if !input.AllowExitError {
			require.NoErrorf(t, runErr, "proxy smoke output:\n%s", output)
		}
	}
	return proxyEngineLaunchResult{
		Output:       string(output) + proxyLaunchRunError(runErr),
		Home:         smokeHome,
		Decisions:    readProxyDecisionRecords(t, smokeHome),
		Posture:      posture,
		Engine:       deployedEngine,
		DeploysProxy: deploysProxy,
	}
}

func proxyLaunchRunError(err error) string {
	if err == nil {
		return ""
	}
	return "\nproxy launch command exit: " + err.Error() + "\n"
}

// readProxyDecisionRecords returns the filtering proxy's own account of this
// launch, read from the supervisor's log.
//
// This is where a REFUSAL becomes observable. The sandbox cannot report one —
// a refused client sees a status it may swallow, and the empty-namespace floor
// produces no packet to capture — so without these records "every undeclared
// origin was refused" would be an inference from the policy rather than an
// observation of the engine.
func readProxyDecisionRecords(t *testing.T, home string) []string {
	t.Helper()
	return proxyDecisionLines(home)
}

// proxyDecisionLines is the same read without a *testing.T, so the early-stop
// poll can use the ONE reader the assertions use. A second spelling of the log
// path would be exactly the drift the candidate list below exists to survive,
// and it would fail quietly here: a predicate reading a stale path reports
// "nothing recorded yet" forever and turns the early stop back into a full wait.
func proxyDecisionLines(home string) []string {
	// The path comes from the production accessor rather than being spelled
	// here: the log has moved once already (~/.tclaude -> ~/.tclaude/data), and
	// a smoke that hard-coded the old spelling would read an empty file and
	// report "the proxy decided nothing" for a launch that decided plenty.
	// HOME is the sandbox home by now, so this resolves the same file the
	// supervisor wrote. The pre-split spelling is read as a fallback for the
	// same reason the accessor still knows about it.
	candidates := []string{
		common.OutputLogPath(),
		filepath.Join(home, ".tclaude", "data", "output.log"),
		filepath.Join(home, ".tclaude", "output.log"),
	}
	for _, path := range candidates {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		records := []string{}
		lines := strings.Split(string(data), "\n")
		// A trailing fragment with no terminator is not a record yet: this file
		// is read while its writer is live, and after the early stop it is read
		// having just SIGKILLed that writer. Dropping it is what lets the
		// assertions keep parsing STRICTLY — an unterminated tail is a read
		// racing an append, while a malformed COMPLETE line is the broken
		// contract parseProxyDecisions is right to fail on.
		if last := len(lines) - 1; last >= 0 && lines[last] != "" {
			lines = lines[:last]
		}
		for _, line := range lines {
			if strings.Contains(line, ProxyNetworkDecisionMessage) {
				records = append(records, line)
			}
		}
		if len(records) > 0 {
			return records
		}
	}
	// Deliberately NOT a failure here. The floor and policy smokes do not read
	// this record, and making every launch depend on it would give them a new
	// way to go red that has nothing to do with what they prove. The smokes
	// that DO rest on it assert its presence themselves, through
	// requireProxyDecisions below, where the failure can name what is missing.
	return nil
}

// TestProxyDecisionLinesDropsUnterminatedTail covers the read the early stop
// made routine: the log is now read while its writer is live, and immediately
// after that writer has been killed. A fragment must not reach the assertions'
// strict parse, where it would fail the smoke as a malformed record.
func TestProxyDecisionLinesDropsUnterminatedTail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	logDir := filepath.Join(home, ".tclaude", "data")
	require.NoError(t, os.MkdirAll(logDir, 0o700))
	record := func(host string) string {
		return `{"msg":"` + ProxyNetworkDecisionMessage +
			`","host":"` + host + `","port":443,"verdict":"allowed"}`
	}
	require.NoError(t, os.WriteFile(
		filepath.Join(logDir, "output.log"),
		[]byte(record("first.example")+"\n"+record("second.example")+"\n"+
			`{"msg":"`+ProxyNetworkDecisionMessage+`","host":"tor`),
		0o600))

	lines := proxyDecisionLines(home)
	require.Len(t, lines, 2)
	// The complete records survive, and they survive the STRICT parse — which
	// is the property the assertions depend on.
	parsed := parseProxyDecisions(t, lines)
	assert.Equal(t, "first.example", parsed[0].Host)
	assert.Equal(t, "second.example", parsed[1].Host)
}

// requireProxyDecisions is the assertion for a smoke whose evidence IS the
// proxy's decision record. An absent record means a broken audit trail — the
// supervisor did not run at debug level, or the log moved again — and saying so
// here keeps a downstream "the harness reached no origin" from taking the blame
// for it.
func requireProxyDecisions(
	t *testing.T,
	launch proxyEngineLaunchResult,
) []proxyDecisionRecord {
	t.Helper()
	require.NotEmptyf(t, launch.Decisions,
		"the filtering proxy left no decision record for a launch that ran; "+
			"the supervisor must run at debug level and write to %s; output:\n%s",
		common.OutputLogPath(), launch.Output)
	return parseProxyDecisions(t, launch.Decisions)
}

// proxySmokeLoopbackServer starts a host-loopback TCP listener and returns its
// port.
func proxySmokeLoopbackServer(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	address, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return address.Port
}

// proxySmokeHelperEnv passes the live fixture to the in-sandbox helper. The
// proxy discovery variables are deliberately NOT passed: the launcher owns
// them, and the floor smoke asserts the values the sandbox sees came from it.
func proxySmokeHelperEnv(
	environ []string,
	fixture proxySmokeFixture,
) []string {
	return append(append([]string(nil), environ...),
		filteredGatewayAllowedAddrEnv+"="+fixture.AllowedAddr,
		filteredGatewayAdjacentAddrEnv+"="+fixture.AdjacentAddr,
		filteredGatewayAllowedPrefixEnv+"="+fixture.AllowedPrefix,
		filteredGatewayAllowedPortEnv+"="+strconv.Itoa(fixture.AllowedPort),
		filteredGatewayDeniedPortEnv+"="+strconv.Itoa(fixture.DeniedPort),
		proxySmokeHostAllowedEnv+"="+strconv.Itoa(fixture.HostAllowed),
		proxySmokeHostDeniedEnv+"="+strconv.Itoa(fixture.HostDenied),
	)
}

// TestTclaudeLayerProxyFloorHelper runs INSIDE the sandbox. Every check here is
// a denial that must execute: it reports what it observed so the outer boundary
// can require the observation, and fails the launch if any refusal did not
// happen.
func TestTclaudeLayerProxyFloorHelper(t *testing.T) {
	if os.Getenv(proxySmokeFloorHelperEnv) != "1" {
		t.Skip("proxy-network floor smoke helper")
	}
	fixture := proxySmokeFixtureFromEnv(t)
	allowed := net.JoinHostPort(fixture.AllowedAddr, strconv.Itoa(fixture.AllowedPort))

	conn, err := net.DialTimeout("tcp", allowed, proxySmokeDialTimeout)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("direct TCP to %s succeeded inside the floor", allowed)
	}
	fmt.Printf("proxy-floor: direct TCP to an allowed destination: refused (%v)\n", err)

	udpRefusal, err := proxySmokeSendUDP(allowed)
	require.NoError(t, err)
	require.NotNil(t, udpRefusal, "a UDP datagram left the sandbox to %s", allowed)
	fmt.Printf("proxy-floor: UDP to an allowed destination: refused (%v)\n",
		udpRefusal)

	dnsUDPRefusal, err := proxySmokeSendUDP(proxySmokePublicResolver)
	require.NoError(t, err)
	require.NotNil(t, dnsUDPRefusal, "a DNS datagram left the sandbox")
	dnsConn, dnsErr := net.DialTimeout(
		"tcp", proxySmokePublicResolver, proxySmokeDialTimeout)
	if dnsErr == nil {
		_ = dnsConn.Close()
		t.Fatal("TCP DNS to a public resolver succeeded inside the floor")
	}
	fmt.Printf("proxy-floor: DNS to a public resolver: refused (%v)\n", dnsErr)

	icmpRefusal, err := proxySmokePingEcho(fixture.AllowedAddr)
	require.NoError(t, err)
	require.NotNil(t, icmpRefusal, "an ICMP echo left the sandbox")
	fmt.Printf("proxy-floor: ICMP echo: refused (%v)\n", icmpRefusal)

	// The namespace has no resolver at all, which is what makes socks5h and
	// CONNECT-by-name load-bearing rather than a preference. The CI job maps
	// these fixture names in the HOST's /etc/hosts, so this is a live check
	// that the floor replaced them rather than a check that nothing existed.
	hosts, err := os.ReadFile("/etc/hosts")
	require.NoError(t, err)
	assert.NotContains(t, string(hosts), "proxy.tclaude.test",
		"the floor must replace the host's name mappings")
	_, resolveErr := net.LookupHost(proxySmokeAllowedHost)
	require.Error(t, resolveErr)
	fmt.Printf("proxy-floor: local name resolution: refused (%v)\n", resolveErr)

	endpoint := proxySmokeProxyEndpoint(t)
	status, err := proxySmokeHTTPConnect(endpoint,
		net.JoinHostPort(proxySmokeAllowedHost, strconv.Itoa(fixture.AllowedPort)))
	require.NoError(t, err)
	require.Equal(t, 200, status,
		"the proxy port must be the one thing that answers")
	fmt.Println("proxy-floor: the proxy port answers: carried")

	// The injected discovery is the launcher's, in the exact spellings the
	// design fixes, and nothing was inherited.
	assert.Equal(t, "http://"+endpoint, os.Getenv("HTTP_PROXY"))
	assert.Equal(t, "http://"+endpoint, os.Getenv("http_proxy"))
	assert.Equal(t, "http://"+endpoint, os.Getenv("HTTPS_PROXY"))
	assert.Equal(t, "http://"+endpoint, os.Getenv("https_proxy"))
	assert.Equal(t, "socks5h://"+endpoint, os.Getenv("ALL_PROXY"))
	assert.Equal(t, "socks5h://"+endpoint, os.Getenv("all_proxy"))
	assert.Equal(t, "", os.Getenv("NO_PROXY"))
	assert.Equal(t, "", os.Getenv("no_proxy"))
	_, noProxySet := os.LookupEnv("NO_PROXY")
	assert.True(t, noProxySet, "NO_PROXY must be present and empty, not absent")
	fmt.Println("proxy-floor: proxy discovery is launcher-owned: verified")
}

// TestTclaudeLayerProxyPolicyHelper runs INSIDE the sandbox and asks every
// policy case over both carriages.
func TestTclaudeLayerProxyPolicyHelper(t *testing.T) {
	if os.Getenv(proxySmokePolicyHelperEnv) != "1" {
		t.Skip("proxy-network policy smoke helper")
	}
	fixture := proxySmokeFixtureFromEnv(t)
	endpoint := proxySmokeProxyEndpoint(t)
	for _, testCase := range proxySmokePolicyCases(fixture) {
		t.Run(testCase.Name, func(t *testing.T) {
			status, err := proxySmokeHTTPConnect(endpoint, testCase.Target)
			require.NoError(t, err, "the proxy must answer rather than hang up")
			socksReply, err := proxySmokeSOCKS5Connect(
				endpoint, testCase.Target, testCase.Literal)
			require.NoError(t, err)

			httpCarried := status == 200
			socksCarried := socksReply == 0
			// The two carriages are compared to each other before either is
			// compared to the expectation: a drift between them is a distinct
			// failure from a policy being wrong.
			require.Equalf(t, httpCarried, socksCarried,
				"carriages disagreed for %s (HTTP %d, SOCKS5 reply %d)",
				testCase.Target, status, socksReply)
			require.Equal(t, testCase.Allowed, httpCarried)
			if !testCase.Allowed {
				require.Equal(t, 403, status,
					"a refusal must be a legible policy answer")
				require.Equal(t, byte(2), socksReply,
					"SOCKS5 refusals use connection-not-allowed")
			}
			verdict := "refused"
			if testCase.Allowed {
				verdict = "carried"
			}
			fmt.Printf("proxy-case: %s/http: %s\n", testCase.Name, verdict)
			fmt.Printf("proxy-case: %s/socks5: %s\n", testCase.Name, verdict)
		})
	}

	reply, err := proxySmokeSOCKS5UDPAssociate(endpoint)
	require.NoError(t, err)
	require.Equal(t, byte(7), reply,
		"UDP ASSOCIATE is excluded deliberately and must say so")
	fmt.Println(
		"proxy-case: SOCKS5 UDP ASSOCIATE/socks5: command not supported")
}

// proxySmokeProxyEndpoint reads the launcher-injected discovery. Deriving the
// endpoint from the environment rather than from a test parameter means the
// smoke exercises the same discovery a harness would.
func proxySmokeProxyEndpoint(t *testing.T) string {
	t.Helper()
	value := os.Getenv("HTTP_PROXY")
	require.NotEmpty(t, value, "the launcher must inject proxy discovery")
	endpoint := strings.TrimPrefix(value, "http://")
	require.NotEqual(t, value, endpoint)
	return endpoint
}

// proxySmokeSendUDP reports the REFUSAL, not the attempt: it returns the error
// the floor produced, and a nil error means the datagram left the sandbox.
//
// The polarity is the whole point. A helper that returned an error for both
// outcomes would pass a `require.Error` assertion whether the floor held or
// leaked, which is exactly the vacuous shape these smokes exist to avoid.
func proxySmokeSendUDP(address string) (refusal error, err error) {
	conn, err := net.DialTimeout("udp", address, proxySmokeDialTimeout)
	if err != nil {
		return err, nil
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(proxySmokeDialTimeout)); err != nil {
		return nil, err
	}
	// An empty namespace has no route, so the send itself fails.
	if _, writeErr := conn.Write([]byte("tclaude-proxy-floor")); writeErr != nil {
		return writeErr, nil
	}
	return nil, nil
}

// TestProxySmokeSendUDPReportsTrafficThatLeaves guards the polarity the floor
// smoke's anti-vacuous property rests on. It needs no sandbox and no gate: on
// an ordinary host the datagram leaves, so the helper must report NO refusal.
// A helper that returned an error for both outcomes would satisfy the floor
// smoke whether the floor held or leaked, and would fail here.
func TestProxySmokeSendUDPReportsTrafficThatLeaves(t *testing.T) {
	refusal, err := proxySmokeSendUDP("127.0.0.1:9")
	require.NoError(t, err)
	assert.NoError(t, refusal,
		"a datagram that left the host must not be reported as a refusal")
}

// proxySmokePingEcho attempts an ICMP echo. Like proxySmokeSendUDP it returns
// the refusal: either the socket cannot be created or the echo cannot be sent,
// and a nil refusal means an echo left the sandbox.
func proxySmokePingEcho(address string) (refusal error, err error) {
	conn, err := net.Dial("ip4:icmp", address)
	if err != nil {
		return err, nil
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(proxySmokeDialTimeout)); err != nil {
		return nil, err
	}
	echo := []byte{8, 0, 0, 0, 0, 1, 0, 1}
	if _, writeErr := conn.Write(echo); writeErr != nil {
		return writeErr, nil
	}
	return nil, nil
}

// proxySmokeHTTPConnect asks one policy question over the HTTP CONNECT
// carriage and returns the status code the proxy answered with.
func proxySmokeHTTPConnect(endpoint, target string) (int, error) {
	conn, err := net.DialTimeout("tcp", endpoint, proxySmokeDialTimeout)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return 0, err
	}
	if _, err := fmt.Fprintf(conn,
		"CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err != nil {
		return 0, err
	}
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(strings.TrimSpace(status))
	if len(fields) < 2 {
		return 0, fmt.Errorf("malformed proxy status %q", status)
	}
	return strconv.Atoi(fields[1])
}

// proxySmokeSOCKS5Connect asks the identical question over the SOCKS5 carriage
// and returns the reply code. Literal targets are sent as an address type so
// the literal path is genuinely exercised rather than re-parsed from a name.
func proxySmokeSOCKS5Connect(
	endpoint, target string,
	literal bool,
) (byte, error) {
	conn, request, err := proxySmokeSOCKS5Handshake(endpoint)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return 0, err
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil {
		return 0, err
	}
	body := []byte{5, 1, 0}
	if literal {
		addr := net.ParseIP(host)
		if addr == nil {
			return 0, fmt.Errorf("literal target %q is not an address", host)
		}
		if v4 := addr.To4(); v4 != nil {
			body = append(body, 1)
			body = append(body, v4...)
		} else {
			body = append(body, 4)
			body = append(body, addr.To16()...)
		}
	} else {
		if len(host) > 255 {
			return 0, fmt.Errorf("name target %q is too long", host)
		}
		body = append(body, 3, byte(len(host)))
		body = append(body, host...)
	}
	body = binary.BigEndian.AppendUint16(body, uint16(portNumber))
	if _, err := conn.Write(body); err != nil {
		return 0, err
	}
	return proxySmokeSOCKS5Reply(request)
}

// proxySmokeSOCKS5UDPAssociate asks for the one command v1 excludes.
func proxySmokeSOCKS5UDPAssociate(endpoint string) (byte, error) {
	conn, request, err := proxySmokeSOCKS5Handshake(endpoint)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	body := []byte{5, 3, 0, 1, 0, 0, 0, 0}
	body = binary.BigEndian.AppendUint16(body, 0)
	if _, err := conn.Write(body); err != nil {
		return 0, err
	}
	return proxySmokeSOCKS5Reply(request)
}

func proxySmokeSOCKS5Handshake(
	endpoint string,
) (net.Conn, *bufio.Reader, error) {
	conn, err := net.DialTimeout("tcp", endpoint, proxySmokeDialTimeout)
	if err != nil {
		return nil, nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	reader := bufio.NewReader(conn)
	greeting := make([]byte, 2)
	if _, err := io.ReadFull(reader, greeting); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if greeting[0] != 5 || greeting[1] != 0 {
		_ = conn.Close()
		return nil, nil, fmt.Errorf(
			"unexpected SOCKS5 greeting %v", greeting)
	}
	return conn, reader, nil
}

// proxySmokeSOCKS5Reply reads one reply and returns its REP byte, draining the
// bound address so a caller could continue on an accepted tunnel.
func proxySmokeSOCKS5Reply(reader *bufio.Reader) (byte, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(reader, header); err != nil {
		return 0, err
	}
	if header[0] != 5 {
		return 0, fmt.Errorf("unexpected SOCKS5 reply version %d", header[0])
	}
	var addrLen int
	switch header[3] {
	case 1:
		addrLen = 4
	case 4:
		addrLen = 16
	case 3:
		length := make([]byte, 1)
		if _, err := io.ReadFull(reader, length); err != nil {
			return 0, err
		}
		addrLen = int(length[0])
	default:
		return 0, fmt.Errorf("unexpected SOCKS5 address type %d", header[3])
	}
	if _, err := io.ReadFull(reader, make([]byte, addrLen+2)); err != nil {
		return 0, err
	}
	return header[1], nil
}
