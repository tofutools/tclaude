package session

import (
	"os"
	"os/signal"
	"syscall"
)

// terminalInterruptSignals are the signals the terminal driver sends the
// pane's foreground process group on ^C and ^\ while the terminal is in
// cooked mode.
var terminalInterruptSignals = []os.Signal{syscall.SIGINT, syscall.SIGQUIT}

// survivePaneTerminalInterrupts keeps a pane wrapper (resource-limit-exec,
// the sandbox's winch relay) alive through a terminal ^C or ^\ until the
// stop is undone.
//
// Those keystrokes belong to the harness. A sandboxed harness runs in its own
// session (bubblewrap --new-session), so the pane's foreground group holds
// only the wrappers: whatever the terminal sends there reaches every wrapper
// and never the harness. tclaude's soft exit sends a harness several ^C
// presses; the first ones quit it, and it restores cooked mode before it runs
// its SessionEnd hooks. The rest then became a SIGINT that killed the wrapper
// chain, and with it the pane, and bubblewrap's --die-with-parent SIGKILLed
// the harness in the middle of its own shutdown. Its hooks reached agentd from
// under init, after their pane was gone, and were refused.
//
// The signals are caught and dropped rather than set to SIG_IGN on purpose: a
// caught signal reverts to its default in an exec'd child, while SIG_IGN
// would be inherited by the harness and every tool process it starts. A
// wrapper still exits when its child does, and every hard-stop path (tmux's
// SIGHUP, the soft-exit ladder's SIGTERM and SIGKILL to the pane's group) is
// untouched.
func survivePaneTerminalInterrupts() (undo func()) {
	ch, stop := catchPaneTerminalInterrupts()
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ch:
			case <-done:
				return
			}
		}
	}()
	return func() {
		stop()
		close(done)
	}
}

// catchPaneTeardown catches a pane hard stop (SIGHUP, SIGTERM) for a wrapper
// that must end what it runs itself rather than just die. One already ignored
// stays ignored.
func catchPaneTeardown() (<-chan os.Signal, func()) {
	return catchUnlessIgnored(syscall.SIGHUP, syscall.SIGTERM)
}

// catchPaneTerminalInterrupts is survivePaneTerminalInterrupts for a wrapper
// that acts on what it catches (the relay may forward it into the sandbox).
// Until the caller reads the channel, one signal is buffered and further
// ones are dropped.
func catchPaneTerminalInterrupts() (<-chan os.Signal, func()) {
	return catchUnlessIgnored(terminalInterruptSignals...)
}

func catchUnlessIgnored(signals ...os.Signal) (<-chan os.Signal, func()) {
	// One already ignored stays ignored, and is inherited as before: catching
	// it here would hand the child the default action instead.
	var sigs []os.Signal
	for _, sig := range signals {
		if !signal.Ignored(sig) {
			sigs = append(sigs, sig)
		}
	}
	ch := make(chan os.Signal, 1)
	if len(sigs) > 0 {
		signal.Notify(ch, sigs...)
	}
	return ch, func() { signal.Stop(ch) }
}
