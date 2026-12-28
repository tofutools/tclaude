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
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentd/dashboard"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/daemon/taskboard"
)

// HandIn gives agentd the page, the docs and the chat's skill, and agentd, the chat,
// the processes and the task board what each has from the other. The commands below do it; a test
// that starts the daemon's routes by itself calls it first.
func HandIn() {
	agentd.SetFiles(agentd.Files{Page: dashboard.FS, Docs: docs.FS, ChatSkill: agentd.ChatSkill{
		Hint: agent.ChatSkillHint, State: agent.ChatSkillState, Install: installChatSkill,
	}})
	chat.SetAgentd(agentd.ForChat())
	agentd.SetChat(chat.ForAgentd())
	processes.SetAgentd(agentd.ForProcesses())
	agentd.SetProcesses(processes.ForAgentd())
	taskboard.SetAgentd(agentd.ForTaskboard())
	agentd.SetTaskboard(taskboard.ForAgentd())
}

func installChatSkill() ([]string, error) {
	installed, err := agent.InstallChatSkills()
	var paths []string
	for _, s := range installed {
		paths = append(paths, s.Path)
	}
	return paths, err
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
