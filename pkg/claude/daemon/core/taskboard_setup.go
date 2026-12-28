package core

import (
	"strings"
)

// QueryFalse reports whether a query or form value turns something off.
func QueryFalse(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "0", "no", "off":
		return true
	}
	return false
}
