//ci:whole-tree
//ci:reads none
//
// This guard reads the imports of the whole module, so PR CI's package selection
// cannot tell whether a change reached it. The marker runs it on every change.

package treeguards

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testHelpers holds the helpers that tests of several packages share. It is
// called testdata, which Go's `./...` and these walks leave out, so that
// GitHub's code scan doesn't read them; the guards here do.
const testHelpers = "pkg/testdata"

// importRule says which packages may use one package. Paths are below the
// module; "x/..." is x and all below it, "." the module's own main.go.
type importRule struct {
	pkg   string
	users []string
	why   string
	// debt breaks the rule today. It may only get shorter: take a line out when
	// its import is gone (the test asks for it), and put none in.
	debt []string
}

var importRules = []importRule{
	{
		pkg:   "pkg/claude/agentd",
		users: []string{"pkg/claude/daemon", testHelpers + "/flowtest"},
		why:   "agentd takes half a minute to compile; what imports it is compiled after it, and the daemon's files are handed in by pkg/claude/daemon",
		debt:  []string{"pkg/claude/ask"},
	},
	{
		pkg:   "pkg/claude/daemon",
		users: []string{"pkg/claude", "cmd/tclaude-agentd", testHelpers + "/flowtest"},
		why:   "it's the top of the daemon: only the programs stand above it",
	},
	{
		pkg:   "pkg/claude/daemon/chat",
		users: []string{"pkg/claude/daemon", testHelpers + "/flowtest"},
		why:   "the chat stands beside agentd: they know each other by the lists of pkg/claude/daemon/chatseam only",
	},
	{
		pkg:   "pkg/claude/daemon/chatseam",
		users: []string{"pkg/claude/agentd", "pkg/claude/daemon", "pkg/claude/daemon/chat"},
		why:   "who a chat request comes from is between the chat and agentd",
	},
	{
		pkg:   "pkg/claude/daemon/processseam",
		users: []string{"pkg/claude/agentd", "pkg/claude/daemon", "pkg/claude/daemon/processes"},
		why:   "it's between the processes and agentd; the chat and the processes don't know each other",
	},
	{
		pkg:   "pkg/claude/daemon/processes",
		users: []string{"pkg/claude/daemon", testHelpers + "/flowtest"},
		why:   "the processes stand beside agentd: they know each other by the lists of pkg/claude/daemon/processseam only",
	},
	{
		pkg:   "pkg/claude/daemon/taskboardseam",
		users: []string{"pkg/claude/agentd", "pkg/claude/daemon", "pkg/claude/daemon/taskboard"},
		why:   "it's between the task board and agentd; the chat, the processes and the task board don't know each other",
	},
	{
		pkg:   "pkg/claude/daemon/taskboard",
		users: []string{"pkg/claude/daemon", testHelpers + "/flowtest"},
		why:   "the task board stands beside agentd: they know each other by the lists of pkg/claude/daemon/taskboardseam only",
	},
	{
		pkg:   "pkg/claude/daemon/core",
		users: []string{"pkg/claude/agentd", "pkg/claude/daemon/..."},
		why:   "it's what the daemon's parts share among themselves",
	},
	{
		pkg:   "pkg/claude/agentd/dashboard",
		users: []string{"pkg/claude/daemon"},
		why:   "every package that imports the page is compiled again after each edit of it",
	},
	{
		pkg:   "docs",
		users: []string{"pkg/claude/daemon"},
		why:   "every package that imports the docs is compiled again after each edit of them",
	},
	{
		pkg: "pkg/claude/agent",
		users: []string{"pkg/claude", "pkg/claude/ask", "pkg/claude/daemon", testHelpers + "/flowtest", "pkg/claude/federationcmd", "pkg/claude/host", "pkg/claude/instructionscmd", "pkg/claude/pafcmd",
			"pkg/claude/pickup", "pkg/claude/processcmd", "pkg/claude/proxy", "pkg/claude/setup", "pkg/claude/usage"},
		why: "it's the CLI: other commands may use it, and the daemon's top and the flow tests' helpers; agentd and what lies below may not. What both sides need is in pkg/claude/agentwire",
	},
	{
		pkg:   "pkg/claude/statusbar",
		users: []string{"pkg/claude", "pkg/claude/doctor", "pkg/claude/setup"},
		why:   "it's a command",
		debt:  []string{"pkg/claude/agentd"},
	},
	{
		pkg:   "pkg/claude/cli",
		users: []string{".", "cmd/...", "pkg/claude", "pkg/federation/hubcmd"},
		why:   "it's how a program starts",
		debt:  []string{"pkg/claude/agentd"},
	},
}

func importAllowed(patterns []string, user string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		below, all := strings.CutSuffix(p, "/...")
		return p == user || all && (user == below || strings.HasPrefix(user, below+"/"))
	})
}

// TestImports_PackagesUseOnlyWhatIsBelowThem holds the order of the packages:
// programs, daemon, agentd and the commands, then the rest. Tests may import what
// they like. Files for every system count.
func TestImports_PackagesUseOnlyWhatIsBelowThem(t *testing.T) {
	root := moduleRoot(t)
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	require.NoError(t, err)
	first, _, _ := strings.Cut(string(mod), "\n")
	module := strings.TrimPrefix(strings.TrimSpace(first), "module ")

	users := map[string]map[string]string{} // package -> who imports it -> a file that does
	require.NoError(t, filepath.WalkDir(root, func(file string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if file == root {
				return nil
			}
			name := e.Name()
			_, nested := os.Stat(filepath.Join(file, "go.mod"))
			if nested == nil || name == "testdata" && file != filepath.Join(root, testHelpers) || name == "node_modules" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return nil
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for _, spec := range parsed.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if below, ok := strings.CutPrefix(imported, module+"/"); ok {
				if users[below] == nil {
					users[below] = map[string]string{}
				}
				users[below][path.Dir(rel)] = rel
			}
		}
		return nil
	}))

	for used, by := range users {
		if strings.HasPrefix(used, testHelpers+"/") {
			for user, file := range by {
				assert.True(t, strings.HasPrefix(user, testHelpers+"/"),
					"%s imports %s, which is for tests: GitHub's code scan would read it again", file, used)
			}
		}
	}
	require.NotEmpty(t, users[testHelpers+"/testharness"], "the shared test helpers were not read")

	for _, rule := range importRules {
		require.NotEmpty(t, users[rule.pkg], "nothing imports %s: it moved, or the rule can go", rule.pkg)
		for user, file := range users[rule.pkg] {
			assert.True(t, importAllowed(rule.users, user) || slices.Contains(rule.debt, user),
				"%s imports %s, which only %s may: %s. Have the package above hand in what you need, or move the shared part below both", file, rule.pkg, strings.Join(rule.users, ", "), rule.why)
		}
		for _, user := range rule.debt {
			assert.Contains(t, users[rule.pkg], user, "%s doesn't import %s any more: take it out of the rule's debt", user, rule.pkg)
		}
	}
}

// `./...` leaves the shared test helpers out, so CI's lint has to name each folder.
func TestLintNamesTheSharedTestHelpers(t *testing.T) {
	root := moduleRoot(t)
	lint, err := os.ReadFile(filepath.Join(root, ".github/workflows/reusable-lint.yml"))
	require.NoError(t, err)
	folders, err := os.ReadDir(filepath.Join(root, testHelpers))
	require.NoError(t, err)
	require.NotEmpty(t, folders)
	for _, folder := range folders {
		assert.Contains(t, strings.Fields(string(lint)), "./"+testHelpers+"/"+folder.Name())
	}
}
