package claude

import (
	"fmt"
	"os"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/ask"
	"github.com/tofutools/tclaude/pkg/claude/backupcmd"
	"github.com/tofutools/tclaude/pkg/claude/cli"
	"github.com/tofutools/tclaude/pkg/claude/conv"
	"github.com/tofutools/tclaude/pkg/claude/dbcmd"
	"github.com/tofutools/tclaude/pkg/claude/federationcmd"
	"github.com/tofutools/tclaude/pkg/claude/host"
	"github.com/tofutools/tclaude/pkg/claude/instructionscmd"
	"github.com/tofutools/tclaude/pkg/claude/mcpserve"
	"github.com/tofutools/tclaude/pkg/claude/memoryfiles"
	"github.com/tofutools/tclaude/pkg/claude/pafcmd"
	"github.com/tofutools/tclaude/pkg/claude/pickup"
	"github.com/tofutools/tclaude/pkg/claude/processcmd"
	"github.com/tofutools/tclaude/pkg/claude/proxy"
	"github.com/tofutools/tclaude/pkg/claude/remoteaccess"
	"github.com/tofutools/tclaude/pkg/claude/selftest"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/claude/setup"
	"github.com/tofutools/tclaude/pkg/claude/stats"
	"github.com/tofutools/tclaude/pkg/claude/statusbar"
	"github.com/tofutools/tclaude/pkg/claude/task"
	"github.com/tofutools/tclaude/pkg/claude/usage"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/federation/hubcmd"
)

// CmdForArgs returns the root command to run args (os.Args without the
// program name) under. For the callbacks a harness runs on every hook event
// and status-line render it builds only the subtree the callback lives in,
// under a root configured exactly like Cmd's (same --log-level flag and
// pre-run). Building the full tree costs ~20 ms — hundreds of commands, each
// with its reflected flag set — and those callbacks run several times a
// second per agent, so the full tree would be most of their wall time.
// Anything else, including a callback invoked with a root flag before the
// subcommand, gets the full tree.
func CmdForArgs(args []string) *cobra.Command {
	if sub := hotCallbackSubtree(args); sub != nil {
		root := &cobra.Command{Use: "claude", Short: "Coding-agent utilities", SilenceUsage: true}
		root.AddCommand(sub)
		cli.ConfigureRoot(root)
		return root
	}
	return Cmd()
}

// hotCallbackSubtree returns the subtree containing the per-event callback
// args names, or nil when args is not one.
func hotCallbackSubtree(args []string) *cobra.Command {
	switch {
	case len(args) >= 2 && args[0] == "session" && (args[1] == "hook-callback" || args[1] == "status-callback"):
		return session.Cmd()
	case len(args) >= 1 && args[0] == "status-bar":
		return statusbar.Cmd()
	}
	return nil
}

// Cmd returns the claude subcommand for use in other binaries.
func Cmd() *cobra.Command {
	agentCmd := agent.Cmd()
	// The terminal dashboard implementation lives with agentd's TUI model,
	// but its operator-facing command belongs beside `agent dashboard`.
	agentCmd.AddCommand(agentd.TUIDashboardCmd())
	subCmds := []*cobra.Command{
		conv.Cmd(),
		session.Cmd(),
		worktree.Cmd(),
		stats.Cmd(),
		usage.Cmd(),
		host.Cmd(),
		usage.CostsCmd(),
		setup.Cmd(),
		statusbar.Cmd(),
		selftest.Cmd(),
		task.Cmd(),
		agentCmd,
		agent.ConfigCmd(),
		agent.NotificationsCmd(),
		agent.HarnessCmd(),
		agent.UpdateCmd(),
		agent.ServiceCmd(),
	}
	// The proxy lends the daemon's credentials to an agent, so keep the
	// entire surface absent unless the operator has opted into it. Besides
	// keeping help honest, omitting the command (rather than hiding only its
	// leaves) makes an unconfigured `tclaude proxy ...` an unknown command.
	if proxy.Configured() {
		subCmds = append(subCmds, proxy.Cmd())
	}
	// Likewise the operator's view of the AWB ready pollers: without an AWB
	// proxy there are no pollers, so `tclaude pickup` does not exist.
	if pickup.Enabled() {
		subCmds = append(subCmds, pickup.Cmd())
	}
	subCmds = append(subCmds,
		agentd.Cmd(),
		hubcmd.Cmd(),
		instructionscmd.Cmd("skill"), instructionscmd.Cmd("rule"),
		memoryfiles.Cmd(),
		processcmd.Cmd(),
		dbcmd.Cmd(),
		backupcmd.Cmd(),
		pafcmd.Cmd(),
		ask.Cmd(),
		remoteaccess.Cmd(),
		federationcmd.Cmd(),
		mcpserve.Cmd(),
	)
	cmd := boa.CmdT[session.NewParams]{
		Use:         "claude",
		Short:       "Coding-agent utilities",
		Long:        "Coding-agent utilities.\n\nWhen run without a subcommand, starts a new coding session in the current directory.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds:     subCmds,
		RunFunc: func(params *session.NewParams, cmd *cobra.Command, args []string) {
			if err := session.RunNewFromCommand(params, cmd); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
		},
	}.ToCobra()
	session.HideInternalFlags(cmd)
	cli.ConfigureRoot(cmd)
	cmd.Args = cobra.ArbitraryArgs
	session.RegisterJoinGroupCompletion(cmd)
	return cmd
}
