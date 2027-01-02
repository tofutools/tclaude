//ci:whole-tree

package treeguards

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// boa fills exported fields only. An embedded type with a lower-case name is an
// unexported field, so all flags and arguments in it vanish from the command without
// an error: `cron enable` took no id any more. Export the embedded type instead.
func TestCommandParamsHaveNoHiddenFields(t *testing.T) {
	root := moduleRoot(t)
	packages := map[string][]*ast.File{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		packages[filepath.Dir(path)] = append(packages[filepath.Dir(path)], file)
		return err
	}))
	commands := 0
	for dir, files := range packages {
		seen, hidden := hiddenCommandFields(files)
		commands += seen
		for _, field := range hidden {
			name, err := filepath.Rel(root, dir)
			require.NoError(t, err)
			t.Errorf("%s: boa can't see %s, so the command lacks it; export the field or the embedded type", name, field)
		}
	}
	require.Greater(t, commands, 100, "the commands were not found, so this test sees nothing")
}

// hiddenCommandFields returns how many parameter types the package's commands use, and the
// fields of them, embedded structs of the same package included, that boa skips.
func hiddenCommandFields(files []*ast.File) (commands int, hidden []string) {
	structs, params := map[string]*ast.StructType{}, map[string]bool{}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.TypeSpec:
				if s, ok := n.Type.(*ast.StructType); ok {
					structs[n.Name.Name] = s
				}
			case *ast.IndexExpr:
				from, ok := n.X.(*ast.SelectorExpr)
				if !ok {
					break
				}
				pkg, isPkg := from.X.(*ast.Ident)
				param, isLocal := n.Index.(*ast.Ident)
				if isPkg && isLocal && pkg.Name == "boa" {
					params[param.Name] = true
				}
			}
			return true
		})
	}
	var check func(name string)
	checked := map[string]bool{}
	check = func(name string) {
		if structs[name] == nil || checked[name] {
			return
		}
		checked[name] = true
		for _, field := range structs[name].Fields.List {
			if len(field.Names) == 0 {
				typ := field.Type
				if pointer, ok := typ.(*ast.StarExpr); ok {
					typ = pointer.X
				}
				if embedded, ok := typ.(*ast.Ident); ok {
					if !embedded.IsExported() {
						hidden = append(hidden, name+"."+embedded.Name)
					}
					check(embedded.Name)
				}
				continue
			}
			for _, fieldName := range field.Names {
				if !fieldName.IsExported() && field.Tag != nil && strings.Contains(field.Tag.Value, "help:") {
					hidden = append(hidden, name+"."+fieldName.Name)
				}
			}
		}
	}
	for name := range params {
		check(name)
	}
	return len(params), hidden
}

func TestHiddenCommandFields(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", `package x
type shared struct { ID string }
type Shared struct { ID string; lost string `+"`help:\"x\"`"+` }
type bad struct { shared; Name string }
type good struct { Shared; note string }
type unused struct { shared }
var _ = boa.CmdT[bad]{}
var _ = boa.CmdT[good]{}
`, parser.SkipObjectResolution)
	require.NoError(t, err)
	commands, hidden := hiddenCommandFields([]*ast.File{file})
	require.Equal(t, 2, commands)
	require.ElementsMatch(t, []string{"bad.shared", "Shared.lost"}, hidden)
}
