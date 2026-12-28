package table

import (
	"os"

	"golang.org/x/term"
)

const (
	// DefaultTerminalWidth is used when terminal width cannot be determined
	DefaultTerminalWidth = 80
)

// GetTerminalWidth returns the current terminal width.
// Falls back to DefaultTerminalWidth if width cannot be determined.
func GetTerminalWidth() int {
	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || width <= 0 {
		return DefaultTerminalWidth
	}
	return width
}

// ListWidth is the width for a printed list: stdout's, or stderr's when stdout is
// piped, or 120.
func ListWidth() int {
	// Try stdout first
	if width, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && width > 0 {
		return width
	}
	// Try stderr (remains a TTY when stdout is piped)
	if width, _, err := term.GetSize(int(os.Stderr.Fd())); err == nil && width > 0 {
		return width
	}
	return 120 // default
}
