package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// selfPkgDir is this tool's own directory, relative to the module root. The
// selector must never grade a change to itself.
const selfPkgDir = "scripts/ci/affected"

// wholeTreeMarker opts a package out of selection entirely: a test file
// carrying it scans the whole module rather than only what its package
// imports, so the import graph cannot tell whether a change reached it. Such a
// package is selected by every change. scripts/ci/affected's own guard test
// keeps the marker and the scanners in sync, and it carries the marker itself
// so that it, too, runs on every change.
const wholeTreeMarker = "//ci:whole-tree"

// readsDirective declares, on its own comment line in a test file, a
// documentation path that file's tests read: `//ci:reads docs/dashboard.md`
// for one file, or a trailing slash (`//ci:reads docs/learn/`) for a tree. It
// works in a Go test file and in a `.test.mjs` suite, which is credited to the
// nearest Go package above it (the one whose test runs it). A changed doc
// selects exactly the packages that declare it, and a doc nobody declares
// selects nothing. scripts/ci/affected's doc-reader guard test fails when a
// test reaches into the docs without the directive. Declare it even in a
// whole-tree package: the package is selected anyway, but its reverse
// dependents are reached only through the declaration. `//ci:reads none`
// declares nothing; it silences the guard for a file it misjudges.
const readsDirective = "//ci:reads "

// readsNothing is the readsDirective target that declares no doc at all.
const readsNothing = "none"

// helperRoot holds the helpers that tests of several packages share. `./...`
// leaves out a folder called testdata, so newSelector names its packages:
// without them neither a change in a helper nor one in a package that a test
// reaches only through a helper would select that test.
const helperRoot = "pkg/testdata"

// goPkg is the slice of `go list -json` output this tool consumes. Deps is the
// transitive import closure of the non-test package; the Test/XTest imports
// are direct only, so their own Deps are folded in when the graph is built.
type goPkg struct {
	ImportPath   string
	Dir          string
	Deps         []string
	TestImports  []string
	XTestImports []string
}

// selector holds the module's package graph plus the filesystem facts needed
// to map a changed file back to the package that owns it.
type selector struct {
	root string // module root, absolute

	// dirToPkg maps a module-root-relative directory to the import path of
	// the package `go list` reports there, for the current GOOS/GOARCH.
	dirToPkg map[string]string
	// goDirs is every module-root-relative directory that contains at least
	// one .go file, build tags ignored. A directory in goDirs but not in
	// dirToPkg is excluded on this platform, which the mapper treats as
	// unknown rather than guessing.
	goDirs map[string]bool

	// testClosure maps an import path to every in-module package its test
	// binary is built from, itself included.
	testClosure map[string]map[string]bool

	// alwaysDirs holds the module-root-relative directories whose tests carry
	// wholeTreeMarker. They are selected by every change.
	alwaysDirs map[string]bool

	// docReaders maps each readsDirective target to the module-root-relative
	// directories of the packages whose tests declare it.
	docReaders map[string][]string
}

func newSelector() (*selector, error) {
	root, err := runGit("", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("locating the module root: %w", err)
	}
	root = strings.TrimSpace(root)

	// From the module root, so the graph covers the whole module whatever
	// directory the tool (or its own tests) runs in.
	scan, err := scanGoDirs(root)
	if err != nil {
		return nil, err
	}
	pkgs, err := listPackages(root, append([]string{"./..."}, helperDirs(scan.dirs)...))
	if err != nil {
		return nil, err
	}

	s := &selector{
		root:       root,
		dirToPkg:   make(map[string]string, len(pkgs)),
		goDirs:     scan.dirs,
		alwaysDirs: scan.always,
		docReaders: scan.docReaders,
	}
	for _, p := range pkgs {
		rel, err := filepath.Rel(root, p.Dir)
		if err != nil {
			return nil, fmt.Errorf("relativizing %s: %w", p.Dir, err)
		}
		s.dirToPkg[filepath.ToSlash(rel)] = p.ImportPath
	}
	s.testClosure = buildTestClosure(pkgs)
	return s, nil
}

// helperDirs returns the Go directories right below helperRoot, as patterns for
// `go list`.
func helperDirs(dirs map[string]bool) []string {
	var out []string
	for dir := range dirs {
		if path.Dir(dir) == helperRoot {
			out = append(out, "./"+dir)
		}
	}
	sort.Strings(out)
	return out
}

// buildTestClosure computes, for every package, the set of in-module packages
// that its test binary compiles in: the package itself, its own dependencies,
// and the dependency closure of everything its internal and external test
// files import.
func buildTestClosure(pkgs []goPkg) map[string]map[string]bool {
	inModule := make(map[string]goPkg, len(pkgs))
	for _, p := range pkgs {
		inModule[p.ImportPath] = p
	}
	closure := make(map[string]map[string]bool, len(pkgs))
	for _, p := range pkgs {
		seen := map[string]bool{p.ImportPath: true}
		add := func(imports []string) {
			for _, dep := range imports {
				if _, ok := inModule[dep]; !ok {
					continue // outside the module: it cannot be a changed package
				}
				seen[dep] = true
			}
		}
		add(p.Deps)
		for _, list := range [][]string{p.TestImports, p.XTestImports} {
			add(list)
			for _, dep := range list {
				if d, ok := inModule[dep]; ok {
					add(d.Deps)
				}
			}
		}
		closure[p.ImportPath] = seen
	}
	return closure
}

// affectedBy returns every in-module package whose test binary is built from
// at least one changed package, plus the packages that scan the whole module
// and so are reachable from any change at all.
func (s *selector) affectedBy(changed map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for p, deps := range s.testClosure {
		for c := range changed {
			if deps[c] {
				out[p] = true
				break
			}
		}
	}
	for dir := range s.alwaysDirs {
		if ip, ok := s.dirToPkg[dir]; ok {
			out[ip] = true
		}
	}
	return out
}

// mapChangedFiles turns changed paths into the packages that own them. A
// non-empty reason means the caller must fall back to a full run; it is
// returned instead of, not alongside, a package set.
func (s *selector) mapChangedFiles(changed []string) (map[string]bool, string) {
	out := make(map[string]bool)
	for _, f := range changed {
		f = filepath.ToSlash(f)
		if f == selfPkgDir || strings.HasPrefix(f, selfPkgDir+"/") {
			return nil, fmt.Sprintf("%s changed, running the full shard", selfPkgDir)
		}
		dir, ok := s.ownerDir(f)
		if !ok && isDoc(f) {
			// Docs feed no build, so only the tests that declare reading
			// them can notice the change.
			for _, dir := range s.readersOf(f) {
				ip, ok := s.dirToPkg[dir]
				if !ok {
					return nil, fmt.Sprintf("%s is read by %s, which `go list` does not report on this platform, running the full shard", f, dir)
				}
				out[ip] = true
			}
			continue
		}
		if !ok {
			return nil, fmt.Sprintf("%s is not owned by a Go package, running the full shard", f)
		}
		ip, ok := s.dirToPkg[dir]
		if !ok {
			return nil, fmt.Sprintf("%s maps to %s, which `go list` does not report on this platform, running the full shard", f, dir)
		}
		out[ip] = true
	}
	return out, ""
}

// isDoc reports whether a module-root-relative path is documentation: the
// docs tree, the mkdocs config, or Markdown at the module root. It matches
// scripts/ci/docs-only.py, except that the docs/paf schema and examples count
// here too — their readers declare them, so they are graded rather than
// skipped. Markdown deeper in the tree may be embedded runtime input (skills)
// and stays with its owning package.
func isDoc(file string) bool {
	return strings.HasPrefix(file, "docs/") || file == "mkdocs.yml" ||
		(!strings.Contains(file, "/") && strings.HasSuffix(file, ".md"))
}

// readersOf returns the directories of the packages whose tests declare
// reading the given doc, either by its exact path or by a directory prefix.
func (s *selector) readersOf(doc string) []string {
	var out []string
	for target, dirs := range s.docReaders {
		if doc == target || (strings.HasSuffix(target, "/") && strings.HasPrefix(doc, target)) {
			out = append(out, dirs...)
		}
	}
	return out
}

// ownerDir walks up from a changed file to the nearest directory that holds Go
// source, which is the package that embeds, reads, or compiles it. Reaching
// the module root means the file belongs to no package below it — go.mod,
// workflows, shell scripts, docs — and is reported as unowned so the caller
// runs everything. Only a .go file at the root maps to the root package.
func (s *selector) ownerDir(file string) (string, bool) {
	dir := path.Dir(file)
	if dir == "." {
		if strings.HasSuffix(file, ".go") && s.goDirs["."] {
			return ".", true
		}
		return "", false
	}
	for d := dir; d != "." && d != "/"; d = path.Dir(d) {
		if s.goDirs[d] {
			return d, true
		}
	}
	return "", false
}

// changedFiles lists the paths that differ between base and head — the working
// tree when head is empty — as module-root-relative slash paths.
func (s *selector) changedFiles(base, head string) ([]string, error) {
	// --no-renames on purpose: with rename detection a file moved from one
	// package to another is reported only under its new path, which would
	// leave the package that lost it untested.
	args := []string{"diff", "--name-only", "--no-renames", base}
	if head != "" {
		args = append(args, head)
	}
	out, err := s.git(append(args, "--")...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	sort.Strings(files)
	return files, nil
}

// goScan is what scanGoDirs learns from the source tree without `go list`.
type goScan struct {
	dirs       map[string]bool     // every directory holding a .go file
	always     map[string]bool     // directories whose tests carry wholeTreeMarker
	docReaders map[string][]string // readsDirective target -> declaring directories
}

// scanGoDirs records every directory under root holding at least one .go file,
// build tags ignored, so a file excluded on this platform still marks its
// directory as Go-owned. It also reports the directories whose test files
// carry wholeTreeMarker, and the docs their test files declare reading.
func scanGoDirs(root string) (goScan, error) {
	dirs := make(map[string]bool)
	always := make(map[string]bool)
	readers := make(map[string]map[string]bool)
	declare := func(target, dir string) {
		if readers[target] == nil {
			readers[target] = make(map[string]bool)
		}
		readers[target][dir] = true
	}
	jsReads := make(map[string][]string) // directory -> targets, credited once dirs is complete
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); p != root && (name == ".git" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".test.mjs") {
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if targets := readsTargets(string(body)); len(targets) > 0 {
				rel, err := filepath.Rel(root, filepath.Dir(p))
				if err != nil {
					return err
				}
				jsReads[filepath.ToSlash(rel)] = append(jsReads[filepath.ToSlash(rel)], targets...)
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, filepath.Dir(p))
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(rel)
		dirs[dir] = true
		if strings.HasSuffix(d.Name(), "_test.go") {
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if strings.Contains(string(body), wholeTreeMarker) {
				always[dir] = true
			}
			for _, target := range readsTargets(string(body)) {
				declare(target, dir)
			}
		}
		return nil
	})
	if err != nil {
		return goScan{}, fmt.Errorf("scanning for Go directories: %w", err)
	}
	for dir, targets := range jsReads {
		owner := dir
		for owner != "." && !dirs[owner] {
			owner = path.Dir(owner)
		}
		if !dirs[owner] {
			return goScan{}, fmt.Errorf("%s declares %s but no Go package above it runs it", dir, readsDirective)
		}
		for _, target := range targets {
			declare(target, owner)
		}
	}
	docReaders := make(map[string][]string, len(readers))
	for target, set := range readers {
		for dir := range set {
			docReaders[target] = append(docReaders[target], dir)
		}
		sort.Strings(docReaders[target])
	}
	return goScan{dirs: dirs, always: always, docReaders: docReaders}, nil
}

// readsTargets returns the readsDirective targets a source file declares,
// leaving out readsNothing.
func readsTargets(body string) []string {
	targets, _ := parseReads(body)
	return targets
}

// parseReads returns the readsDirective targets a source file declares, and
// whether it carries a directive at all (readsNothing included).
func parseReads(body string) (targets []string, declared bool) {
	for _, line := range strings.Split(body, "\n") {
		if target, ok := strings.CutPrefix(strings.TrimSpace(line), readsDirective); ok {
			declared = true
			if target = strings.TrimSpace(target); target != "" && target != readsNothing {
				targets = append(targets, target)
			}
		}
	}
	return targets, declared
}

// resolvePackages expands the caller's package patterns to import paths,
// preserving the order `go list` reports.
func resolvePackages(patterns []string) ([]string, error) {
	pkgs, err := listPackages("", patterns)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(pkgs))
	for _, p := range pkgs {
		out = append(out, p.ImportPath)
	}
	return out, nil
}

// listPackages runs `go list` in dir, the caller's working directory when
// empty.
func listPackages(dir string, patterns []string) ([]goPkg, error) {
	args := append([]string{"list", "-json=ImportPath,Dir,Deps,TestImports,XTestImports"}, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	stdout, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	dec := json.NewDecoder(strings.NewReader(string(stdout)))
	var pkgs []goPkg
	for {
		var p goPkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decoding go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// git runs a git command in the module root, so the selector does not depend
// on the caller's working directory.
func (s *selector) git(args ...string) (string, error) {
	return runGit(s.root, args...)
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
