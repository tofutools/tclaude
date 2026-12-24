//go:build windows

package session

import (
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// TerminalNameAnswer never answers on Windows, which has no web terminals.
type TerminalNameAnswer struct{}

// Feed returns nil.
func (*TerminalNameAnswer) Feed([]byte) []byte { return nil }

func enableTerminalImages(string, *harness.Harness, bool) {}
func onlyImageProbeAttached(string) bool                  { return false }
func imageProbeCmd() *cobra.Command                       { return &cobra.Command{Use: "image-probe", Hidden: true} }
