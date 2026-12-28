package claude

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/daemon"
	"github.com/tofutools/tclaude/pkg/claude/pickup"
	"github.com/tofutools/tclaude/pkg/claude/proxy"
	"github.com/tofutools/tclaude/pkg/federation/hubcmd"
)

// TestWriteCommands writes every command of the three programs, with its flags
// and help, to the file that TCLAUDE_WRITE_COMMANDS names, for scripts/surface.py.
// From the commands themselves: --help leaves out the hidden ones, which other
// processes call, and those that a setting switches on.
func TestWriteCommands(t *testing.T) {
	file := os.Getenv("TCLAUDE_WRITE_COMMANDS")
	if file == "" {
		t.Skip("only for scripts/surface.py")
	}
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	var lines []string
	var walk func(string, *cobra.Command)
	walk = func(above string, cmd *cobra.Command) {
		name := strings.TrimSpace(above + " " + cmd.Name())
		add := func(format string, args ...any) {
			for line := range strings.SplitSeq(fmt.Sprintf(format, args...), "\n") {
				lines = append(lines, name+": "+strings.ReplaceAll(line, home, "~"))
			}
		}
		add("use %s hidden=%t runs=%t aliases=%v deprecated=%q", cmd.Use, cmd.Hidden, cmd.Runnable(), cmd.Aliases, cmd.Deprecated)
		add("short %s", cmd.Short)
		add("long %s", cmd.Long)
		add("example %s", cmd.Example)
		for kind, flags := range map[string]*pflag.FlagSet{"flag": cmd.LocalNonPersistentFlags(), "flag for all below": cmd.PersistentFlags()} {
			flags.VisitAll(func(f *pflag.Flag) {
				add("%s --%s -%s %s default=%q hidden=%t deprecated=%q %s", kind, f.Name, f.Shorthand, f.Value.Type(), f.DefValue, f.Hidden, f.Deprecated, f.Usage)
			})
		}
		for _, below := range cmd.Commands() {
			walk(name, below)
		}
	}
	walk("tclaude:", Cmd())
	walk("switched on:", proxy.Cmd())
	walk("switched on:", pickup.Cmd())
	walk("tclaude-agentd:", daemon.RootCmd())
	walk("tclaude-hub:", hubcmd.RootCmd())
	slices.Sort(lines)
	require.Greater(t, len(lines), 5000)
	require.NoError(t, os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
}
