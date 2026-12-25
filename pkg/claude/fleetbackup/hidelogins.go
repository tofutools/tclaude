package fleetbackup

import (
	"regexp"
	"strings"
)

var (
	// Up to the last @: a password may hold a / or @ that was not escaped.
	loginInAddress = regexp.MustCompile(`://\S*@`)
	loginOfAddress = regexp.MustCompile(`://(.*)@`) // It may hold a space too.
	// The settings in an rclone connection string, or a query.
	secretSetting = regexp.MustCompile(`(?i)([\w-]*(?:pass|secret|token|key|sig|sas_url)[\w-]*)=("(?:[^"]|"")*"|'(?:[^']|'')*'|[^\s,:&]+)`)
)

// HideAddressLogin is HideLogins for a text that is one address.
func HideAddressLogin(address string) string {
	return HideLogins(loginOfAddress.ReplaceAllString(address, "://"))
}

// hideLoginOf removes the parts of address's password from a text. An address
// whose password was not escaped is cut there, and the error quotes a piece.
func hideLoginOf(address, text string) string {
	m := loginOfAddress.FindStringSubmatch(address)
	if m == nil {
		return text
	}
	_, password, ok := strings.Cut(m[1], ":")
	if !ok {
		password = m[1]
	}
	for _, part := range strings.FieldsFunc(password, func(r rune) bool { return strings.ContainsRune("/#?@ ", r) }) {
		if len(part) > 2 { // Shorter ones say little, and are in many words.
			text = strings.ReplaceAll(text, part, "…")
		}
	}
	return text
}

// HideLogins removes the logins from the addresses in a text: a repository's
// address, or what restic or Git said about one.
func HideLogins(s string) string {
	return secretSetting.ReplaceAllString(loginInAddress.ReplaceAllString(s, "://"), "$1=…")
}
