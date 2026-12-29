package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/session"
)

const (
	// distroBwrap is the only path that Ubuntu's profile for bubblewrap covers.
	distroBwrap = "/usr/bin/bwrap"

	bwrapProfile         = "/etc/apparmor.d/bwrap-userns-restrict"
	disabledBwrapProfile = "/etc/apparmor.d/disable/bwrap-userns-restrict"

	loadBwrapProfile = "sudo apparmor_parser -r " + bwrapProfile

	// installBwrapProfile is for releases that have the profile, but don't
	// switch it on (Ubuntu 24.04). It takes that one file out of the package:
	// installing apparmor-profiles would also confine PHP, Samba, dnsmasq and
	// others. In sh -c, as not every shell knows (…), and nobody's folder
	// should change.
	installBwrapProfile = `sh -c 'cd "$(mktemp -d)"` +
		` && apt-get download apparmor-profiles` +
		` && dpkg-deb -x apparmor-profiles_*.deb .` +
		` && sudo install -m 644 usr/share/apparmor/extra-profiles/bwrap-userns-restrict /etc/apparmor.d/` +
		` && ` + loadBwrapProfile + `'`

	// removeBwrapProfile undoes it. Only the docs show it.
	removeBwrapProfile = "sudo apparmor_parser -R " + bwrapProfile + " && sudo rm " + bwrapProfile
)

type bwrapProfileState int

const (
	bwrapProfileMissing bwrapProfileState = iota
	bwrapProfileInstalled
	bwrapProfileDisabled
)

func appArmorRestrictsUserns() bool {
	// A container sees the machine's setting, but can't load a profile.
	for _, mark := range []string{"/.dockerenv", "/run/.containerenv", "/run/systemd/container"} {
		if _, err := os.Stat(mark); err == nil {
			return false
		}
	}
	data, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	return err == nil && strings.TrimSpace(string(data)) == "1"
}

func hostBwrapProfile() bwrapProfileState {
	if _, err := os.Stat(bwrapProfile); err != nil {
		return bwrapProfileMissing
	}
	if _, err := os.Lstat(disabledBwrapProfile); err == nil {
		return bwrapProfileDisabled
	}
	return bwrapProfileInstalled
}

// blockedBwrapCheck says why an installed bubblewrap can't create a sandbox,
// and how to solve it. The commands allow it to bwrap alone: the restriction
// stays on for every other program.
func blockedBwrapCheck(p Probes, probeErr error) Check {
	const title = "bubblewrap is installed but cannot create a sandbox"
	if !errors.Is(probeErr, session.ErrBwrapNamespaces) ||
		errors.Is(probeErr, context.DeadlineExceeded) || errors.Is(probeErr, os.ErrPermission) {
		return Check{Title: title, Detail: probeErr.Error() + ". See docs/sandboxing.md."}
	}
	if !p.AppArmorRestrictsUserns() {
		return Check{
			Title: title,
			Detail: probeErr.Error() + ". This usually means that this machine, or the container that tclaude runs in, " +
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
	switch p.BwrapProfile() {
	case bwrapProfileInstalled:
		check.Detail = why + "The profile for bubblewrap is installed, but may not be loaded. The command loads it."
		check.Fix = loadBwrapProfile
		return check
	case bwrapProfileDisabled:
		check.Detail = why + "Somebody has switched off the profile for bubblewrap on this machine. The command switches it on again."
		check.Fix = "sudo rm " + disabledBwrapProfile + " && " + loadBwrapProfile
		return check
	}
	if !strings.HasPrefix(packageInstallCommand(p.OSRelease(), "bubblewrap"), "sudo apt ") {
		check.Detail = why + "Bubblewrap needs such a profile. See docs/sandboxing.md."
		return check
	}
	check.Detail = why + "The command switches on Ubuntu's own profile for bubblewrap, and nothing else. The protection stays on for all other programs."
	check.Fix = installBwrapProfile
	return check
}

func isDistroBwrap(path string) bool {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return path == distroBwrap
}
