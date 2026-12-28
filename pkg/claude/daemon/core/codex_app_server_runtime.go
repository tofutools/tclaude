package core

import (
	"strings"
)

// FirstNonEmpty is the first value that isn't blank, "unknown" when all are.
func FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return "unknown"
}
