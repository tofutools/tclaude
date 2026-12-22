package session

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// envWrapperScriptArg is, byte for byte, the last argument Claude Code
// 2.1.354 starts such a shell with.
const envWrapperScriptArg = `\eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"`

const envWrapperArgv = "/bin/bash -c " + envWrapperScriptArg

// procsOf makes unrelated processes out of bare argvs.
func procsOf(cmdlines ...string) []DescendantProcess {
	var out []DescendantProcess
	for i, c := range cmdlines {
		out = append(out, DescendantProcess{PID: 1000 + i, Parent: 1, Cmdline: c})
	}
	return out
}

// fakeEnvWrappers is a probe over fixed scripts and start times. A pid
// missing from scripts is unreadable.
func fakeEnvWrappers(scripts map[int]string, started map[int]time.Time) envWrapperProbe {
	return envWrapperProbe{
		script:    func(pid int) (string, bool) { s, ok := scripts[pid]; return s, ok },
		startedAt: func(pid int) (time.Time, bool) { at, ok := started[pid]; return at, ok },
	}
}

func ledgerOf(at time.Time, commands map[string]string) map[string]db.BgShellSeen {
	out := map[string]db.BgShellSeen{}
	for id, c := range commands {
		out[id] = db.BgShellSeen{Command: c, Seen: at}
	}
	return out
}

func TestIsEnvWrapper(t *testing.T) {
	assert.True(t, isEnvWrapper(envWrapperArgv))
	assert.True(t, isEnvWrapper(strings.ReplaceAll(envWrapperArgv, `\`, `\\`)), "ps may double the backslashes")
	assert.False(t, isEnvWrapper(wrapperArgv("pgrep -af "+envWrapperVar)))
	assert.False(t, isEnvWrapper(wrapperArgv(envWrapperArgv)), "an ordinary shell whose command quotes the form")
}

func TestReconcileEnvWrappers_ReadableCommands(t *testing.T) {
	now := time.Now()
	multiline := "cd /srv/app\nnpm run watch -- --note 'Åsa — 🚀'\n\techo done"
	shells := ledgerOf(now, map[string]string{
		"new":      "npm run dev --port 4321",
		"old":      "go test ./pkg/... -count=1",
		"multi":    multiline,
		"finished": "pytest tests/integration",
	})
	monitors := map[string]db.MonitorSeen{
		"mon":  {Command: "gh pr checks 12 --watch", Seen: now},
		"gone": {Command: "tail -f /var/log/deploy.log", Seen: now},
	}
	procs := []DescendantProcess{
		{PID: 10, Parent: 1, Cmdline: envWrapperArgv},
		{PID: 11, Parent: 1, Cmdline: wrapperArgv("go test ./pkg/... -count=1")},
		{PID: 12, Parent: 1, Cmdline: envWrapperArgv},
		{PID: 13, Parent: 1, Cmdline: envWrapperArgv},
		{PID: 14, Parent: 1, Cmdline: envWrapperArgv}, // a foreground call
	}
	got := reconcileBackground(shells, monitors, procs, fakeEnvWrappers(map[int]string{
		10: wrapperArgv("npm run dev --port 4321"),
		12: wrapperArgv(multiline),
		13: wrapperArgv("gh pr checks 12 --watch"),
		14: wrapperArgv("make lint"),
	}, nil))
	assert.Equal(t, []string{"multi", "new", "old"}, got.Shells.Alive)
	assert.Equal(t, []string{"finished"}, got.Shells.Dead, "a foreground call whose command was read holds nothing")
	assert.Equal(t, []string{"mon"}, got.Monitors.Alive)
	assert.Equal(t, []string{"gone"}, got.Monitors.Dead)
}

// One task is one wrapper, however many of its processes show the command: a
// subshell keeps the wrapper's argv, and the command itself has its own.
func TestReconcileEnvWrappers_IdenticalCommandsOneFinished(t *testing.T) {
	now := time.Now()
	shells := ledgerOf(now, map[string]string{"a": "npm run dev", "b": "npm run dev"})
	procs := []DescendantProcess{
		{PID: 10, Parent: 1, Cmdline: envWrapperArgv},
		{PID: 11, Parent: 10, Cmdline: envWrapperArgv},
		{PID: 12, Parent: 11, Cmdline: "npm run dev"},
	}
	for name, scripts := range map[string]map[int]string{
		"readable":   {10: wrapperArgv("npm run dev"), 11: wrapperArgv("npm run dev")},
		"unreadable": nil,
	} {
		t.Run(name, func(t *testing.T) {
			got := reconcileBackground(shells, nil, procs, fakeEnvWrappers(scripts, nil))
			assert.Equal(t, []string{"a"}, got.Shells.Alive)
			assert.Equal(t, []string{"b"}, got.Shells.Dead)
		})
	}
}

// A script may run the command another entry recorded. That must not hand the
// script's shell to the other entry, whether that one still runs or not.
func TestReconcileEnvWrappers_ScriptRunningAnotherEntrysCommand(t *testing.T) {
	launch := time.Now().Add(-10 * time.Minute)
	shells := map[string]db.BgShellSeen{
		"ci": {Command: "./ci.sh", Seen: launch},
		"go": {Command: "go test ./...", Seen: launch.Add(time.Minute)},
	}
	onlyCI := []DescendantProcess{
		{PID: 10, Parent: 1, Cmdline: envWrapperArgv},
		{PID: 11, Parent: 10, Cmdline: "/bin/sh ./ci.sh"},
		{PID: 12, Parent: 11, Cmdline: "go test ./..."},
	}
	both := append([]DescendantProcess{
		{PID: 20, Parent: 1, Cmdline: envWrapperArgv},
		{PID: 21, Parent: 20, Cmdline: "go test ./..."},
	}, onlyCI...)
	started := map[int]time.Time{10: launch, 20: launch.Add(time.Minute)}
	for name, scripts := range map[string]map[int]string{
		"readable":   {10: wrapperArgv("./ci.sh"), 20: wrapperArgv("go test ./...")},
		"unreadable": nil,
	} {
		t.Run(name, func(t *testing.T) {
			probe := fakeEnvWrappers(scripts, started)
			got := reconcileBackground(shells, nil, both, probe)
			assert.Equal(t, []string{"ci", "go"}, got.Shells.Alive)

			got = reconcileBackground(shells, nil, onlyCI, probe)
			assert.Equal(t, []string{"ci"}, got.Shells.Alive)
			assert.Equal(t, []string{"go"}, got.Shells.Dead)
		})
	}
}

func TestReconcile_LongerCommandClaimsFirst(t *testing.T) {
	shells := ledgerOf(time.Now(), map[string]string{"a": "make build", "b": "make build && ./run"})
	got := ReconcileBgShells(shells, procsOf(wrapperArgv("make build && ./run")))
	assert.Equal(t, []string{"b"}, got.Alive)
	assert.Equal(t, []string{"a"}, got.Dead)
}

func TestReconcileEnvWrappers_UnreadableAccountsForOneEntryEach(t *testing.T) {
	launch := time.Now().Add(-10 * time.Minute)
	wrapper := func(pids ...int) (out []DescendantProcess) {
		for _, pid := range pids {
			out = append(out, DescendantProcess{PID: pid, Parent: 1, Cmdline: envWrapperArgv})
		}
		return out
	}

	t.Run("a shell and a monitor share the count", func(t *testing.T) {
		shells := ledgerOf(launch, map[string]string{"sh": "npm run dev"})
		monitors := map[string]db.MonitorSeen{"mon": {Command: "gh pr checks 12 --watch", Seen: launch.Add(time.Minute)}}
		probe := fakeEnvWrappers(nil, map[int]time.Time{10: launch, 11: launch.Add(time.Minute)})

		got := reconcileBackground(shells, monitors, wrapper(10, 11), probe)
		assert.Equal(t, []string{"sh"}, got.Shells.Alive)
		assert.Equal(t, []string{"mon"}, got.Monitors.Alive)

		// The start times tell which of the two ended.
		got = reconcileBackground(shells, monitors, wrapper(11), probe)
		assert.Equal(t, []string{"sh"}, got.Shells.Dead)
		assert.Equal(t, []string{"mon"}, got.Monitors.Alive)
		got = reconcileBackground(shells, monitors, wrapper(10), probe)
		assert.Equal(t, []string{"sh"}, got.Shells.Alive)
		assert.Equal(t, []string{"mon"}, got.Monitors.Dead)
	})

	t.Run("a later foreground call holds nothing", func(t *testing.T) {
		shells := ledgerOf(launch, map[string]string{"sh": "npm run dev"})
		got := reconcileBackground(shells, nil, wrapper(20),
			fakeEnvWrappers(nil, map[int]time.Time{20: launch.Add(5 * time.Minute)}))
		assert.Equal(t, []string{"sh"}, got.Shells.Dead)
	})

	t.Run("an unknown start time holds", func(t *testing.T) {
		shells := ledgerOf(launch, map[string]string{"sh": "npm run dev"})
		got := reconcileBackground(shells, nil, wrapper(10), fakeEnvWrappers(nil, nil))
		assert.Equal(t, []string{"sh"}, got.Shells.Alive)
	})

	t.Run("a too generic command is held last", func(t *testing.T) {
		shells := ledgerOf(launch, map[string]string{"a-short": "ls", "sh": "npm run dev"})
		got := reconcileBackground(shells, nil, wrapper(10), fakeEnvWrappers(nil, nil))
		assert.Equal(t, []string{"sh"}, got.Shells.Alive)
		assert.Equal(t, []string{"a-short"}, got.Shells.Undecided)

		got = reconcileBackground(shells, nil, wrapper(10, 11), fakeEnvWrappers(nil, nil))
		assert.Equal(t, []string{"a-short", "sh"}, got.Shells.Alive, "and then does not age out either")
	})
}

// startEnvWrapper runs command the way Claude Code does in the environment
// form, and returns the shell's pid and a func that ends it.
func startEnvWrapper(t *testing.T, command string) (pid int, stop func()) {
	t.Helper()
	cmd := exec.Command("/bin/bash", "-c", envWrapperScriptArg)
	cmd.Env = append(os.Environ(), envWrapperVar+"=true && eval '"+
		strings.ReplaceAll(command, `'`, `'"'"'`)+"' < /dev/null && pwd -P >| /dev/null")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_, _ = cmd.Process.Wait()
		}
	}
	t.Cleanup(stop)
	return cmd.Process.Pid, stop
}

func TestReconcileEnvWrappers_RealProcesses(t *testing.T) {
	marker := fmt.Sprintf("env-wrapper-%d", os.Getpid())
	commands := map[string]string{
		"plain":     ": " + marker + "-plain; sleep 60",
		"multiline": ": '" + marker + "-multi' \"Åsa — 🚀\"\nsleep 60\n: \tend",
	}
	stops := map[string]func(){}
	pids := map[string]int{}
	for id, c := range commands {
		pids[id], stops[id] = startEnvWrapper(t, c)
	}
	ledger := ledgerOf(time.Now(), commands)
	reconcile := func() BgShellLiveness {
		procs, ok := DescendantProcessesSince(os.Getpid(), time.Now())
		require.True(t, ok)
		return ReconcileBgShells(ledger, procs)
	}

	require.Eventually(t, func() bool {
		procs, ok := DescendantProcessesSince(os.Getpid(), time.Now())
		wrappers, _ := groupEnvWrappers(procs)
		if !ok || len(wrappers) != 2 {
			return false
		}
		// The environment can read as empty for a moment during the exec.
		for _, w := range wrappers {
			if w.load(hostEnvWrapperProbe); !w.readable && runtime.GOOS == "linux" {
				return false
			}
		}
		return true
	}, 10*time.Second, 20*time.Millisecond, "the two shells never showed the wrapper form")
	assert.Equal(t, []string{"multiline", "plain"}, reconcile().Alive)

	for id, pid := range pids {
		script, ok := readEnvWrapperScript(pid)
		if runtime.GOOS == "linux" {
			require.True(t, ok)
			assert.Contains(t, script, bgShellNeedle(commands[id]))
			assert.NotContains(t, script, envWrapperVar, "the value only")
		}
		started, ok := processStartedAt(pid)
		require.True(t, ok)
		assert.WithinDuration(t, time.Now(), started, 30*time.Second)
	}

	if runtime.GOOS == "linux" { // elsewhere which one ended is a guess
		stops["plain"]()
		got := reconcile()
		assert.Equal(t, []string{"multiline"}, got.Alive)
		assert.Equal(t, []string{"plain"}, got.Dead)
	}
	stops["plain"]()
	stops["multiline"]()
	assert.Equal(t, []string{"multiline", "plain"}, reconcile().Dead)
}
