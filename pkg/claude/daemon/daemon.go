// Package daemon is the thin top of the daemon: it hands pkg/claude/agentd the
// files it serves, and the programs take the daemon's commands from here.
//
// agentd doesn't import those files itself. Go compiles a package again when
// anything that it imports changes, embedded files too, so each edit of the page
// or of docs/ would compile the whole of agentd. This package holds no logic of
// its own: it costs next to nothing to compile.
//
// pkg/treeguards has the test for who may import what.
package daemon

import (
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/docs"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentd/dashboard"
)

// HandIn gives agentd the page and the docs. The commands below do it; a test
// that starts the daemon's routes by itself calls it first.
func HandIn() {
	agentd.SetFiles(agentd.Files{Page: dashboard.FS, Docs: docs.FS})
}

// Cmd is `tclaude agentd`.
func Cmd() *cobra.Command {
	HandIn()
	return agentd.Cmd()
}

// RootCmd is the root command of the standalone `tclaude-agentd`.
func RootCmd() *cobra.Command {
	HandIn()
	return agentd.RootCmd()
}

// TUIDashboardCmd is `tclaude agent tui-dashboard`.
func TUIDashboardCmd() *cobra.Command {
	HandIn()
	return agentd.TUIDashboardCmd()
}
