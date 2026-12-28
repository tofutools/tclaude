package common

// LauncherExitHint turns a browser launcher's exit status into the human-readable
// cause, since the launcher's stderr cannot be captured. Only xdg-open documents a
// status table (open(1) and cmd.exe's start do not), so the others get "" and the
// bare status.
func LauncherExitHint(name string, code int) string {
	if name != "xdg-open" {
		return ""
	}
	switch code {
	case 1:
		return "error in command line syntax"
	case 2:
		return "the file or URL does not exist"
	case 3:
		return "no method available for opening it (no browser or desktop opener found)"
	case 4:
		return "the opening action failed"
	}
	return ""
}
