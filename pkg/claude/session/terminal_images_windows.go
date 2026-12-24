//go:build windows

package session

import (
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/harness"
)

func enableTerminalImages(string, *harness.Harness, bool) {}
func onlyImageProbeAttached(string) bool                  { return false }
func imageProbeCmd() *cobra.Command                       { return &cobra.Command{Use: "image-probe", Hidden: true} }
