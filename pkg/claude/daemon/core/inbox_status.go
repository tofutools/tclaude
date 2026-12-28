package core

import (
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

// ChatShellArg quotes an address for a command line, when a group's name needs it.
func ChatShellArg(s string) string {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(":/-_.", r):
		default:
			return clcommon.ShellQuoteArg(s)
		}
	}
	return s
}
