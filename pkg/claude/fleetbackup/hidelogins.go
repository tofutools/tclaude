package fleetbackup

import "regexp"

var (
	// Up to the last @: a password may hold a / or @ that was not escaped.
	loginInAddress = regexp.MustCompile(`://\S*@`)
	// The settings in an rclone connection string, or a query.
	secretSetting = regexp.MustCompile(`(?i)([\w-]*(?:pass|secret|token|key)[\w-]*)=("(?:[^"]|"")*"|'(?:[^']|'')*'|[^\s,:&]+)`)
)

// HideLogins removes the logins from the addresses in a text: a repository's
// address, or what restic or Git said about one.
func HideLogins(s string) string {
	return secretSetting.ReplaceAllString(loginInAddress.ReplaceAllString(s, "://"), "$1=…")
}
