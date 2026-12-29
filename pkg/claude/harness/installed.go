package harness

import "os/exec"

// Installed reports whether a start finds h's program: on this process's PATH, which its pane gets,
// or where OpenCode's own installer puts it.
func Installed(h *Harness) bool {
	if h == nil || h.Spawn == nil {
		return false
	}
	if h.Name == OpenCodeName {
		_, err := OpenCodeExecutable()
		return err == nil
	}
	_, err := exec.LookPath(h.Spawn.Binary())
	return err == nil
}

// FirstInstalled is the spawnable harness that a launch takes when nobody names one: Claude Code when
// it is installed, else the next in the registry's stable order, and nil when none is.
func FirstInstalled(installed func(*Harness) bool) *Harness {
	for _, name := range append([]string{DefaultName}, Names()...) {
		if h, err := ResolveSpawnable(name); err == nil && name != ShellName && installed(h) {
			return h
		}
	}
	return nil
}
