package claude

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every harness hook event and status-line render starts a tclaude process,
// several times a second per agent, so per-process start-up work is paid on
// the hook path. Package init must not do anything heavy: the embedded
// dashboard hash alone once cost ~12 ms and ~17 MB of allocation in every
// process. Allocation is the deterministic proxy for that work (wall time is
// not, on a shared CI runner), and every heavy init so far allocated in
// proportion to its cost.
const maxPackageInitBytes = 6 << 20

var initTraceLine = regexp.MustCompile(`^init (\S+) @\S+ ms, \S+ ms clock, (\d+) bytes, \d+ allocs`)

func TestStartup_NoHeavyPackageInit(t *testing.T) {
	if os.Getenv("TCLAUDE_INITTRACE_CHILD") != "" {
		return // the child only has to start: its init trace is the result
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestStartup_NoHeavyPackageInit$")
	cmd.Env = append(os.Environ(), "TCLAUDE_INITTRACE_CHILD=1", "GODEBUG=inittrace=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	seen := 0
	for _, line := range strings.Split(string(out), "\n") {
		m := initTraceLine.FindStringSubmatch(line)
		if m == nil || !strings.HasPrefix(m[1], "github.com/tofutools/tclaude/") {
			continue
		}
		seen++
		bytes, err := strconv.Atoi(m[2])
		require.NoError(t, err)
		assert.LessOrEqual(t, bytes, maxPackageInitBytes,
			"package %s allocates %d bytes at init; move the work behind a sync.OnceValue so only the processes that use it pay", m[1], bytes)
	}
	require.NotZero(t, seen, "no init trace for tclaude packages in the child's output:\n%s", out)
}

// The per-event callbacks run under a reduced root (CmdForArgs). It must
// resolve them to the same command, with the same root flag and pre-run, as
// the full tree does; anything else must still get the full tree.
func TestCmdForArgs_HotCallbacksResolveLikeTheFullTree(t *testing.T) {
	full := Cmd()
	for _, args := range [][]string{
		{"session", "hook-callback"},
		{"session", "status-callback"},
		{"status-bar"},
	} {
		root := CmdForArgs(args)
		assert.Less(t, countCommands(root), countCommands(full)/10, "%v should get a reduced tree", args)
		got, _, err := root.Find(args)
		require.NoError(t, err, "%v", args)
		want, _, err := full.Find(args)
		require.NoError(t, err, "%v", args)
		assert.Equal(t, want.CommandPath(), got.CommandPath(), "%v", args)
		assert.Equal(t, flagNames(want.LocalFlags()), flagNames(got.LocalFlags()), "%v local flags", args)
		assert.NotNil(t, root.PersistentFlags().Lookup("log-level"), "%v: --log-level must stay accepted", args)
		assert.NotNil(t, root.PersistentPreRunE, "%v: the root pre-run (config, logging) must still run", args)
	}
	for _, args := range [][]string{{"session", "ls"}, {"--log-level", "debug", "session", "hook-callback"}, {"agent"}, {}} {
		assert.Equal(t, countCommands(full), countCommands(CmdForArgs(args)), "%v should get the full tree", args)
	}
}

func countCommands(c *cobra.Command) int {
	n := 1
	for _, s := range c.Commands() {
		n += countCommands(s)
	}
	return n
}

func flagNames(fs *pflag.FlagSet) []string {
	var names []string
	fs.VisitAll(func(f *pflag.Flag) { names = append(names, f.Name) })
	return names
}
