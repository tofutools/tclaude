package flowtest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/daemon"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/claude/daemon/taskboard"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/federation/hub"
	"github.com/tofutools/tclaude/pkg/testhome"
)

// HarnessStandInEnv makes the test binary, re-executed, a do-nothing process
// that lives until its stdin closes (see TestMain).
const HarnessStandInEnv = "TCLAUDE_AGENTD_TEST_HARNESS_STANDIN"

// HarnessStandInUp is the line that the stand-in prints first.
const HarnessStandInUp = "stand-in up"

// agentdTestPartitionEnv names a file listing the top-level tests (one name
// per line) this process runs. scripts/ci/agentd-tests.py splits the
// package's `-test.list` output across several concurrent processes of one
// test binary: most of the suite's wall time is spent waiting on fixtures,
// not computing, so one runner's cores fit several serial processes. A
// list file rather than a -test.run argument, because the alternation of a
// few thousand names exceeds the per-argument length limit (128 KiB on
// Linux).
const agentdTestPartitionEnv = "TCLAUDE_AGENTD_TEST_PARTITION"

// applyAgentdTestPartition narrows -test.run to the partition file's names.
// It unsets the variable before returning so that a test re-executing this
// binary for a helper child (exec os.Args[0] -test.run=^TestX$) does not have
// its own selection replaced by the whole partition.
func applyAgentdTestPartition() error {
	path, ok := os.LookupEnv(agentdTestPartitionEnv)
	if !ok {
		return nil
	}
	if err := os.Unsetenv(agentdTestPartitionEnv); err != nil {
		return err
	}
	flag.Parse()
	explicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "test.run" {
			explicit = true
		}
	})
	if explicit {
		return errors.New("-test.run and " + agentdTestPartitionEnv + " both select tests; pass one")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var names []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if name := strings.TrimSpace(scanner.Text()); name != "" {
			names = append(names, regexp.QuoteMeta(name))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("%s: empty partition %s", agentdTestPartitionEnv, path)
	}
	return flag.Set("test.run", "^("+strings.Join(names, "|")+")$")
}

var TmuxBase string

// agentdTestMainBaseEnv tells a helper process (this binary, started again by a
// test) the name of the main process's tmux base. A helper that is killed or
// exec'd over never removes its own base, so it names it after the main one,
// which removes it at the end. It is only a name: every process still makes and
// uses a new base of its own, whatever this holds.
const agentdTestMainBaseEnv = "TCLAUDE_AGENTD_TEST_MAIN_BASE"

// Main installs a binary-wide default for the terminal-spawning
// seam, so any test that reaches an openTerminal call site without
// swapping its own stub gets a deterministic "could not open" error —
// the same degraded path a headless CI host exercises — instead of
// popping a real terminal window onto a developer desktop (TCL-584).
//
// Tests that assert on the open path still swap their own
// recorder/stub via agentd.SetOpenTerminalForTest; their restore puts
// this default back, never the real launcher. terminal.OpenWithCommand
// additionally refuses all test binaries outright, so this default is
// the first of two layers, not the only one.
//
// One TestMain governs the whole test binary, including the internal
// `package agentd` test files compiled alongside this external
// package.
func Main(m *testing.M) {
	if os.Getenv(HarnessStandInEnv) != "" {
		// A harness-named stand-in process (liveClaudeProcess): live until
		// the test closes stdin, or dies with it. The line says that it is up.
		fmt.Println(HarnessStandInUp)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	hub.RunExecGuardian()
	daemon.HandIn()
	if err := applyAgentdTestPartition(); err != nil {
		panic(fmt.Sprintf("select agentd test partition: %v", err))
	}
	// Most tests want each message at once. Those of the gap set their own.
	agentd.SetNoticeGapForTest(0)
	// Most tests read what they have just changed on the other machine.
	chat.SetChatSharedForTest(0)
	// The sessions of the fixtures are up at once, and most report nothing.
	agentd.SetNoticeStartMaxForTest(0)
	cleanupTemplate, err := db.PrepareMigrationTemplateForTest()
	if err != nil {
		panic(fmt.Sprintf("prepare flow-test database template: %v", err))
	}
	// Keep every tmux command in this test binary away from the operator's
	// live `-L tclaude` server. This belongs here rather than in newFlow:
	// internal package agentd tests share this binary but cannot call the
	// external-package fixture. Tests that need a specific TMUX_TMPDIR override
	// it after this point; t.Setenv cleanup restores this isolated default.
	// Use the short system temp root explicitly. macOS's ambient TMPDIR lives
	// below /var/folders/...; adding tmux's own tmux-UID/socket suffix there can
	// exceed the platform's Unix-socket path limit before a server can start.
	// Sandboxed helper copies of this test binary may correctly be denied direct
	// /tmp writes; give those processes their own ambient-temp base instead.
	basePrefix := "tclaude-agentd-"
	mainBase := os.Getenv(agentdTestMainBaseEnv)
	isHelper := regexp.MustCompile(`^tclaude-agentd-[0-9]+$`).MatchString(mainBase)
	if isHelper {
		basePrefix = mainBase + "-helper-"
	}
	tmuxBase, shortRootErr := os.MkdirTemp("/tmp", basePrefix)
	if shortRootErr != nil {
		var ambientErr error
		tmuxBase, ambientErr = os.MkdirTemp("", basePrefix)
		if ambientErr != nil {
			panic(fmt.Sprintf("create isolated agentd test tmux base: short root: %v; ambient root: %v", shortRootErr, ambientErr))
		}
	}
	tmuxBase, err = filepath.EvalSymlinks(tmuxBase)
	if err != nil {
		panic(fmt.Sprintf("canonicalize isolated agentd test tmux base: %v", err))
	}
	if err := os.Setenv("TMUX_TMPDIR", tmuxBase); err != nil {
		panic(fmt.Sprintf("set isolated agentd test TMUX_TMPDIR: %v", err))
	}
	TmuxBase = tmuxBase
	if !isHelper {
		if err := os.Setenv(agentdTestMainBaseEnv, filepath.Base(tmuxBase)); err != nil {
			panic(fmt.Sprintf("set %s: %v", agentdTestMainBaseEnv, err))
		}
	}
	// The folders for files are settled when the package loads, before a test
	// has a HOME of its own: without this they are the operator's.
	agentd.IsolateFileFoldersForTest(filepath.Join(tmuxBase, "files"))
	tmuxSocketPath := filepath.Join(tmuxBase, fmt.Sprintf("tmux-%d", os.Getuid()), clcommon.TmuxSocketName)

	agentd.InstallBrokerProcTableTestDefaults()
	agentd.InstallLauncherTestDefaults()
	agentd.DisableBrokerPaneCacheForTest()
	agentd.DisableFleetMetadataForTest()
	// The harness catalog's background refresh would serve a test the catalog
	// as it was before that test's opt-ins; harness_catalog_cache_test.go
	// covers the cache itself.
	agentd.DisableHarnessCatalogCacheForTest()
	// What is installed where the tests run is not theirs.
	agentd.SetInstalledHarnessesForTest()
	// Where OpenCode is installed, the first snapshot of the process would run
	// it in the background, writing into that test's HOME during its removal.
	restoreOpenCodeRefresh := harness.DisableOpenCodeDisclosureRefreshForTest()
	// group_resources_shell_times_test.go covers the background refresh.
	agentd.ProbeShellTimesInlineForTest()
	// The test process is every socket peer here, and is not an agent the daemon runs.
	agentd.SetExternalDaemonPIDForTest(-1)
	// The board never runs the operator's awb CLI to learn its server;
	// tests that need one swap SetAWBCLIStatusForTest.
	taskboard.SetAWBCLIStatusForTest(func(context.Context) ([]byte, error) {
		return nil, errors.New("agentd tests: no awb CLI")
	})
	agentd.SetOpenTerminalForTest(func(string) error {
		return errors.New("agentd tests: terminal spawn suppressed by default (TCL-584); swap agentd.SetOpenTerminalForTest to observe the open path")
	})
	// Resolving a filtered Codex launch reads Codex's effective config by
	// executing the real binary. CI shards that run these flows have no Codex
	// install, so without a default every Codex filtered flow would refuse for
	// a missing executable rather than exercising the path under test. This
	// default answers with Codex's own unconfigured shape — no provider
	// override, no base URL, no remotely delivered layer — which resolves to
	// the first-party API route. Tests needing a different route swap their own.
	// The soft-exit escalation ladder's last two rungs are kill(-pgid, SIGTERM)
	// then SIGKILL against the pane process. Only the first rung — tmux
	// kill-pane — is simulated; these two were the real syscalls in any test
	// that did not swap them, and the tmux simulator used to hand its first
	// session pane pid 1. kill(2) reads a negative pid as a process group, and
	// -1 is not "an unlikely group": it is the kernel's wildcard for every
	// process the caller may signal. So a test that let the ladder past
	// kill-pane SIGTERMed the test binary, its `go test` parent, and on a
	// developer's or agent's machine the shell around them — writing no
	// failure and no stack, so the whole event read as infrastructure trouble
	// (TCL-1035).
	//
	// BINARY-WIDE rather than in newFlow, and that is the point: newFlow lives
	// in package flowtest, so a default there protects only the tests that
	// call it. The internal `package agentd` files compiled into this same
	// binary drive stopOneConvWithIntent directly with hand-rolled tmux stubs
	// and cannot call newFlow. TestMain is the only seam that covers both, and
	// it is where the terminal-spawn suppression above already sits for the
	// same reason.
	//
	// alive=false stands the ladder down before any signal is attempted. Tests
	// that assert on the signal rungs swap their own pair; their restore puts
	// this default back, never the real syscalls.
	restoreEscalationProcess := agentd.SetSoftExitEscalationProcessForTest(
		func(int) bool { return false },
		func(int, syscall.Signal) error { return nil },
	)
	// Flow tests spawn API-driven Copilot agents against a simulated tmux with
	// no Copilot process anywhere, so the real bootstrap would spend its whole
	// minute-long budget polling for a listener that cannot appear — and would
	// still be running, against a torn-down database, after the test returned.
	// Suppressed binary-wide for the same reason as the two defaults above:
	// package agentd's internal tests share this binary and cannot reach
	// newFlow. Tests that want to observe the kick-off swap their own.
	restoreCopilotBootstrap := agentd.SetCopilotAPIBootstrapForTest(func(string, bool, bool, string) {})
	// And its consequence: with the bootstrap suppressed no handle can ever be
	// adopted, so the spawn's post-init wait for one would burn its whole
	// budget on every API-drive spawn before concluding what is already known
	// here. "It never came up" is the truthful answer under that stub, and it
	// is the arm that falls through to the pane — which is what these tests
	// assert against.
	restoreCopilotPostInitWait := agentd.SetCopilotAPIPostInitWaitForTest(
		func(string) bool { return false })
	// The daemon's startup reconcile, suppressed for the same reason as the
	// bootstrap: a flow test that starts a daemon would otherwise sweep the
	// shared database for port records and spend a port wait per row against a
	// tmux that has no Copilot process behind it. Tests that want to observe the
	// reconcile drive it directly rather than through a daemon start.
	restoreCopilotReconnect := agentd.SetCopilotAPIReconnectForTest(func(<-chan struct{}) {})
	restoreCodexProbe := session.SetCodexEffectiveConfigProbeForTest(
		func(string, []sandboxpolicy.EnvironmentEntry, string) (json.RawMessage, error) {
			return json.RawMessage(`{"config":{},"origins":{}}`), nil
		})
	// And the managed-requirements read a no-sandbox Codex launch makes.
	restoreCodexRequirements := session.SetCodexRequirementsProbeForTest(
		func(string, []sandboxpolicy.EnvironmentEntry) (json.RawMessage, error) {
			return json.RawMessage(`{"requirements":null}`), nil
		})
	restoreCodexNativeRegistry := agentd.SetCodexNativeRegistryReadinessForTest(func() error { return nil })
	code := testhome.Run(m.Run)
	restoreOpenCodeRefresh()
	restoreCodexNativeRegistry()
	restoreCodexProbe()
	restoreCodexRequirements()
	restoreCopilotReconnect()
	restoreCopilotPostInitWait()
	restoreCopilotBootstrap()
	restoreEscalationProcess()
	// A real detached session would keep its server and panes alive after its
	// socket is unlinked. Target the computed private socket explicitly rather
	// than trusting teardown-time environment; no server is the normal case.
	_ = exec.Command("tmux", "-S", tmuxSocketPath, "kill-server").Run()
	_ = os.RemoveAll(tmuxBase)
	if !isHelper {
		helperBases, _ := filepath.Glob(tmuxBase + "-helper-*")
		for _, base := range helperBases {
			_ = os.RemoveAll(base)
		}
	}
	cleanupTemplate()
	os.Exit(code)
}
