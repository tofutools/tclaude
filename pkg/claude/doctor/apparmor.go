package doctor

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	// distroBwrap is the only path that Ubuntu's profile for bubblewrap covers.
	distroBwrap = "/usr/bin/bwrap"

	bwrapProfile = "/etc/apparmor.d/bwrap-userns-restrict"
	// bwrapProfileSource is where the package apparmor-profiles puts the same
	// profile on releases that don't switch it on themselves (Ubuntu 24.04).
	bwrapProfileSource = "/usr/share/apparmor/extra-profiles/bwrap-userns-restrict"

	loadBwrapProfile    = "sudo apparmor_parser -r " + bwrapProfile
	installBwrapProfile = "sudo apt install apparmor-profiles" +
		" && sudo install -m 644 " + bwrapProfileSource + " /etc/apparmor.d/" +
		" && " + loadBwrapProfile
)

func appArmorRestrictsUserns() bool {
	data, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	return err == nil && strings.TrimSpace(string(data)) == "1"
}

func bwrapProfileInstalled() bool {
	_, err := os.Stat(bwrapProfile)
	return err == nil
}

// blockedBwrapCheck says why an installed bubblewrap can't create a sandbox,
// and how to solve it. The commands allow it to bwrap alone: the restriction
// stays on for every other program.
func blockedBwrapCheck(p Probes, probeErr error) Check {
	if !p.AppArmorRestrictsUserns() {
		return Check{
			Title: "bubblewrap is installed but cannot create a sandbox",
			Detail: probeErr.Error() + ". This usually means that this machine, or the container it is, " +
				"doesn't let ordinary users create user namespaces. See docs/sandboxing.md.",
		}
	}
	check := Check{Title: "AppArmor keeps bubblewrap from creating a sandbox"}
	why := probeErr.Error() + ". On this machine, only programs with an AppArmor profile that allows it may create a sandbox like this. "
	if path, err := p.LookPath("bwrap"); err == nil && !isDistroBwrap(path) {
		check.Detail = why + "The profile for bubblewrap covers " + distroBwrap + ", and tclaude finds " + path +
			". Install your distribution's bubblewrap and put it first on PATH, then look here again."
		if _, err := os.Stat(distroBwrap); err != nil {
			check.Fix = packageInstallCommand(p.OSRelease(), "bubblewrap")
		}
		return check
	}
	if p.BwrapProfileInstalled() {
		check.Detail = why + "The profile for bubblewrap is installed, but seems not to be loaded. The command loads it."
		check.Fix = loadBwrapProfile
		return check
	}
	if !strings.HasPrefix(packageInstallCommand(p.OSRelease(), "bubblewrap"), "sudo apt ") {
		check.Detail = why + "Bubblewrap needs such a profile. See docs/sandboxing.md."
		return check
	}
	check.Detail = why + "The command switches on Ubuntu's own profile for bubblewrap. The protection stays on for all other programs."
	check.Fix = installBwrapProfile
	return check
}

func isDistroBwrap(path string) bool {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return path == distroBwrap
}
