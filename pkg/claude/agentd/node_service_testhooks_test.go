package agentd

import (
	"context"

	"github.com/tofutools/tclaude/pkg/launcher"
)

// SetAppLauncherForTest swaps the AppLauncher (paths, FS, runner and the
// binary an install writes).
func SetAppLauncherForTest(l launcher.AppLauncher) func() {
	prev := appLauncherFactory
	appLauncherFactory = func() launcher.AppLauncher { return l }
	return func() { appLauncherFactory = prev }
}

// RefreshStaleAppLauncherForTest runs what serve runs at start.
func RefreshStaleAppLauncherForTest() { refreshStaleAppLauncher(context.Background()) }

// SetLauncherForTest swaps the process context and both supervisor runners,
// clearing the cached detection and any pending restart. stop stands in for
// the daemon's graceful shutdown on the in-place re-exec path.
func SetLauncherForTest(env launcher.Env, probe, restart launcher.Runner, stop func()) func() {
	prevEnv, prevProbe, prevRestart := launcherProcessEnv, launcherRunner, launcherRestartRunner
	launcherProcessEnv = func() launcher.Env { return env }
	launcherRunner, launcherRestartRunner = probe, restart
	resetLauncherState()
	updateRestartState.Lock()
	prevStop, prevPath, prevReq := updateRestartState.stop, updateRestartState.path, updateRestartState.requested
	updateRestartState.stop, updateRestartState.path, updateRestartState.requested = stop, "/test/tclaude", false
	updateRestartState.Unlock()
	return func() {
		launcherProcessEnv, launcherRunner, launcherRestartRunner = prevEnv, prevProbe, prevRestart
		resetLauncherState()
		updateRestartState.Lock()
		updateRestartState.stop, updateRestartState.path, updateRestartState.requested = prevStop, prevPath, prevReq
		updateRestartState.Unlock()
	}
}

func resetLauncherState() {
	launcherState.Lock()
	launcherState.info, launcherState.pending = nil, ""
	launcherState.Unlock()
}

// ExecRestartRequestedForTest reports whether the in-place re-exec is armed.
func ExecRestartRequestedForTest() bool {
	updateRestartState.Lock()
	defer updateRestartState.Unlock()
	return updateRestartState.requested
}

// SetAutostartForTest swaps the Autostart (paths, FS, runner) and the
// environment lookup planAutostart reads values from.
func SetAutostartForTest(a launcher.Autostart, lookupEnv func(string) (string, bool)) func() {
	prevFactory, prevLookup := autostartFactory, autostartLookupEnv
	autostartFactory = func() launcher.Autostart { return a }
	autostartLookupEnv = lookupEnv
	return func() { autostartFactory, autostartLookupEnv = prevFactory, prevLookup }
}

// PerformRestartForTest runs what serve does after it returns for a
// restart, with the process exit captured instead of taken.
func PerformRestartForTest() (exited bool, code int, err error) {
	prev := restartExit
	restartExit = func(c int) { exited, code = true, c }
	defer func() { restartExit = prev }()
	err = performSelfUpdateRestart()
	return exited, code, err
}

// SetOperatorTokenStoreForTest sets where the daemon says it keeps its
// operator token (file, keychain, ephemeral).
func SetOperatorTokenStoreForTest(store string) func() {
	prev, _ := operatorTokenStore.Load().(string)
	operatorTokenStore.Store(store)
	return func() { operatorTokenStore.Store(prev) }
}

// RelaunchRestartPlannedForTest reports whether the armed restart relaunches
// in a fresh process, and whether detached.
func RelaunchRestartPlannedForTest() (relaunch, detach bool) {
	updateRestartState.Lock()
	defer updateRestartState.Unlock()
	return updateRestartState.plan.relaunch, updateRestartState.plan.detach
}
