//ci:whole-tree

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The names in the testonly_*.go of agentd, the chat, the processes and the task board are in normal code only for the flow tests in packages of their own. No
// code that isn't a test may use them, or import those packages, and each function among them stops
// outside a test program. So nothing there may run one when the program starts.
func TestTestOnlyNames(t *testing.T) {
	const agentd, chat, processes, taskboard, flowtest = "pkg/claude/agentd", "pkg/claude/daemon/chat", "pkg/claude/daemon/processes", "pkg/claude/daemon/taskboard", "pkg/testdata/flowtest"
	root := moduleRoot(t)
	parse := func(path string) *ast.File {
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}

	names := map[string]string{} // name → its file
	var values []ast.Expr        // what their variables start with
	var files []string
	for _, dir := range []string{agentd, chat, processes, taskboard} {
		found, err := filepath.Glob(filepath.Join(root, dir, "testonly_*.go"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, found...)
	}
	for _, path := range files {
		file := filepath.Base(path)
		for _, d := range parse(path).Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.Name == "init" {
					t.Errorf("%s has an init, which runs in every program", file)
				} else if d.Recv == nil {
					names[d.Name.Name] = file
				}
				if d.Name.Name != "onlyInTests" && !startsWithCall(d, "onlyInTests") {
					t.Errorf("%s: %s has to begin with onlyInTests()", file, d.Name.Name)
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						names[s.Name.Name] = file
					case *ast.ValueSpec:
						for _, n := range s.Names {
							names[n.Name] = file
						}
						values = append(values, s.Values...)
					}
				}
			}
		}
	}
	if names["AsHumanPeer"] != "testonly_checks.go" || names["SetChatMachineForTest"] != "testonly_chat.go" ||
		names["WaitForProcessDispatchForTest"] != "testonly_processes.go" || names["SweepTaskboardForTest"] != "testonly_taskboard.go" {
		t.Fatal("the test-only names were not found")
	}

	for _, v := range values {
		ast.Inspect(v, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && names[id.Name] != "" {
				t.Errorf("a variable in testonly_*.go starts with %s of %s, which runs in every program", id.Name, names[id.Name])
			}
			return true
		})
	}

	read := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == "testdata" && rel != helperRoot || rel == flowtest || rel != "." && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		here := dir == agentd || dir == chat || dir == processes || dir == taskboard
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || here && strings.HasPrefix(d.Name(), "testonly_") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !here && !strings.Contains(string(raw), agentd+`"`) && !strings.Contains(string(raw), chat+`"`) && !strings.Contains(string(raw), processes+`"`) && !strings.Contains(string(raw), taskboard+`"`) && !strings.Contains(string(raw), flowtest) {
			return nil
		}
		read++
		f := parse(path)
		for _, i := range f.Imports {
			if strings.Contains(i.Path.Value, flowtest) {
				t.Errorf("%s imports %s, which is only for tests", rel, i.Path.Value)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && names[id.Name] != "" {
				t.Errorf("%s uses %s of %s, which is only for tests", rel, id.Name, names[id.Name])
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if read < 100 {
		t.Fatalf("only %d files read: the walk means nothing", read)
	}
}

func startsWithCall(f *ast.FuncDecl, name string) bool {
	if f.Body == nil || len(f.Body.List) == 0 {
		return false
	}
	s, ok := f.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	c, ok := s.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := c.Fun.(*ast.Ident)
	return ok && id.Name == name
}
