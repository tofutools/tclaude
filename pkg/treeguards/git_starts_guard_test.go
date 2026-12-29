//ci:whole-tree
//ci:reads none
//
// This guard reads the calls of the whole module, so PR CI's package selection
// cannot tell whether a change reached it. The marker runs it on every change.

package treeguards

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitStarts are the files that name git or gh as a program, how often, and why
// they may. A question about a repository goes through pkg/claude/common/repogit
// (Ask, Look, HasChanges), work in one through pkg/claude/common/gitwork, and gh
// through agentd's runGH. A new place belongs there and not in this list.
var gitStarts = map[string]struct {
	times int
	why   string
}{
	"pkg/claude/common/repogit/repogit.go":   {1, "the one place for questions"},
	"pkg/claude/common/repogit/own.go":       {2, "git in a folder of tclaude's own, and where it is"},
	"pkg/claude/common/gitbound/gitbound.go": {2, "names files in git's folder of programs; asks git about itself, in no repository"},
	"pkg/claude/common/gitwork/plain.go":     {1, "work in a repository that names no program"},
	"pkg/claude/common/gitwork/missing.go":   {1, "fetches what a work tree lacks"},

	"pkg/claude/agentd/branchlinks.go":            {1, "runGH, which stands in no repository"},
	"pkg/claude/agentd/trackedprs.go":             {1, "gh, in executil.NeutralDir"},
	"pkg/claude/agentd/githubapi.go":              {1, "gh, in executil.NeutralDir"},
	"pkg/claude/agentd/gitproxy.go":               {3, "the Git proxy finds its git"},
	"pkg/claude/agentd/branchlinks_repo.go":       {1, "the Git proxy's git"},
	"pkg/claude/agentd/prs_access.go":             {1, "the Git proxy's git"},
	"pkg/claude/agentd/group_repository_clone.go": {1, "a new clone"},

	"pkg/claude/agentd/copilot_model_catalog.go": {1, "finds gh for its login; it runs in executil.NeutralDir"},
	"pkg/claude/agentd/copilot_quota.go":         {1, "finds gh for its login; it runs in executil.NeutralDir"},

	"pkg/claude/fleetbackup/gitform.go": {1, "the backup's own repository"},
	"pkg/federation/jobrepo/repo.go":    {2, "a job's own repository"},
	"pkg/selfupdate/branch.go":          {1, "the checkout that the operator builds tclaude from"},
	"pkg/selfupdate/plan.go":            {2, "the checkout that the operator builds tclaude from"},
	"pkg/claude/doctor/doctor.go":       {1, "only looks whether git is there"},

	"pkg/claude/resumeprovenance/provenance.go": {1, "a kind of repository"},
	"pkg/claude/agentd/audit.go":                {1, "a route"},
	"pkg/claude/harness/pi_walled_agent.go":     {1, "a folder"},
	"pkg/selfupdate/methods.go":                 {1, "the tools a way to update needs"},

	"pkg/claude/proxy/github.go":        {1, "another name of a command"},
	"pkg/claude/proxy/git.go":           {1, "runs as whoever types the command"},
	"pkg/claude/statusbar/statusbar.go": {2, "runs in the harness's own pane"},
	"pkg/claude/task/run.go":            {12, "runs as whoever types the command"},
	"pkg/claude/worktree/add.go":        {1, "runs as whoever types the command"},
	"pkg/claude/worktree/remove.go":     {2, "runs as whoever types the command"},
	"pkg/claude/worktree/restore.go":    {3, "runs as whoever types the command"},
	"pkg/claude/worktree/worktree.go":   {8, "runs as whoever types the command"},
}

// notStarts are functions that take the same word for something else.
var notStarts = []string{"Join", "HasPrefix", "writeError", "logFleetBackup", "packageInstallCommand", "Own", "under"}

func TestGitAndGHStartOnlyWhereListed(t *testing.T) {
	root := moduleRoot(t)
	found := map[string]int{}
	for _, top := range []string{"cmd", "pkg"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, top), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "testdata" || entry.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			if times := programNames(file); times > 0 {
				name, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				found[filepath.ToSlash(name)] = times
			}
			return nil
		}))
	}
	for name, times := range found {
		assert.LessOrEqual(t, times, gitStarts[name].times,
			"%s starts git or gh by itself; use repogit, gitwork or runGH (see gitStarts)", name)
	}
	for name, listed := range gitStarts {
		assert.GreaterOrEqual(t, found[name], listed.times, "%s starts it less often now: lower its number in gitStarts, or take it out", name)
	}
}

// programNames counts where a file has "git" or "gh" as a program's name: given
// to a call, in a list, or put in a variable, constant or field.
func programNames(file *ast.File) (times int) {
	count := func(values ...ast.Expr) {
		for _, value := range values {
			if literal, ok := value.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				if name, _ := strconv.Unquote(literal.Value); name == "git" || name == "gh" {
					times++
				}
			}
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.CallExpr:
			name := ""
			switch callee := node.Fun.(type) {
			case *ast.Ident:
				name = callee.Name
			case *ast.SelectorExpr:
				name = callee.Sel.Name
			}
			if !slices.Contains(notStarts, name) {
				count(node.Args...)
			}
		case *ast.CompositeLit:
			if list, ok := node.Type.(*ast.ArrayType); ok && list.Len == nil {
				count(node.Elts...)
			}
		case *ast.KeyValueExpr:
			if key, ok := node.Key.(*ast.Ident); ok && (key.Name == "Path" || key.Name == "Program") {
				count(node.Value)
			}
		case *ast.AssignStmt:
			count(node.Rhs...)
		case *ast.ValueSpec:
			count(node.Values...)
		}
		return true
	})
	return times
}

func TestProgramNames(t *testing.T) {
	for source, want := range map[string]int{
		`0; const program = "git"`:                     1,
		`exec.Command("git", "status")`:                1,
		`exec.CommandContext(ctx, "gh", args...)`:      1,
		`helper(dir, "git")`:                           1,
		`run(ctx, []string{"git", "-C", dir})`:         1,
		`run(ctx, append([]string{"git", "a"}, b...))`: 1,
		`start(Command{Program: "git"})`:               1,
		`func() { program := "git"; start(program) }`:  1,
		`[]string{"copilot", "gh"}`:                    1,
		`filepath.Join(home, "git")`:                   0,
		`exec.Command("sh", "-c", "git")`:              1,
		`exec.Command("github")`:                       0,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x\nvar _ = "+source, 0)
		require.NoError(t, err, source)
		assert.Equal(t, want, programNames(file), source)
	}
}
