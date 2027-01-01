package harness

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const vibeCapability = "Vibe launch executable"

// VibeLaunchExecutable is Vibe's entry point frozen on the host, in the shape
// the Node CLIs have: here the interpreter is the Python of Vibe's virtual
// environment.
type VibeLaunchExecutable = NodeLaunchExecutable

// ResolveVibeLaunchExecutable resolves `vibe` from PATH to its console script
// and the Python that runs it, for a constructed root, where neither exists
// unless it is mounted. uv, pipx and Homebrew all install Vibe in a virtual
// environment of its own, `<env>/bin/vibe` beside `<env>/pyvenv.cfg`; the
// environment holds Vibe's Rust program and its packages. Any other install (a
// plain `pip install --user`, a source checkout) is refused, as its packages
// lie among everything else that Python has.
func ResolveVibeLaunchExecutable() (VibeLaunchExecutable, error) {
	entry, err := resolveLaunchExecutable("vibe", vibeCapability)
	if err != nil {
		return VibeLaunchExecutable{}, err
	}
	return resolveVibeLaunchFrom(entry.Path)
}

func vibeLaunchRefusal(format string, args ...any) error {
	return &NestedSandboxCapabilityError{Capability: vibeCapability, Detail: fmt.Sprintf(format, args...)}
}

func resolveVibeLaunchFrom(entry string) (VibeLaunchExecutable, error) {
	env := filepath.Dir(filepath.Dir(entry))
	_, statErr := os.Stat(filepath.Join(env, "pyvenv.cfg"))
	if filepath.Base(entry) != "vibe" || filepath.Base(filepath.Dir(entry)) != "bin" || statErr != nil || holdsHome(env) {
		return VibeLaunchExecutable{}, vibeLaunchRefusal(
			"`vibe` on PATH resolves to %q, which is not in a virtual environment of its own; "+
				"tclaude can start Vibe inside a constructed root only when uv, pipx or Homebrew installed it", entry)
	}
	// The environment's own name for Python, not what it links to: Python
	// finds the environment by the name it is started under.
	python := filepath.Join(env, "bin", "python")
	resolved, err := inspectExecutableFile(python, "python", vibeCapability)
	if err != nil {
		return VibeLaunchExecutable{}, err
	}
	readPaths := []string{env}
	roots, err := vibePythonRoots(python, resolved.Path)
	if err != nil {
		return VibeLaunchExecutable{}, err
	}
	return VibeLaunchExecutable{Interpreter: python, Path: entry, ReadPaths: append(readPaths, roots...)}, nil
}

// vibePythonRoots is the Python installations python links to, each
// `<root>/bin/python…` named by one step of the links: uv links an environment
// to `cpython-3.12-…`, itself a link to `cpython-3.12.11-…`, and both names
// must exist in the sandbox. A root must look like an installation
// (`<root>/lib/python3.x`) and not hold the home directory. The system's own
// needs no mount.
func vibePythonRoots(python, resolved string) ([]string, error) {
	var roots []string
	add := func(executable string) error {
		root := filepath.Dir(filepath.Dir(executable))
		if filepath.Base(filepath.Dir(executable)) != "bin" {
			return vibeLaunchRefusal("Vibe's interpreter %q is not in an installation's bin directory", executable)
		}
		if root == "/" || root == "/usr" || strings.HasPrefix(root, "/usr/") {
			return nil // the system's own, which every sandbox has
		}
		libs, _ := filepath.Glob(filepath.Join(root, "lib", "python3*"))
		if len(libs) == 0 || holdsHome(root) {
			return vibeLaunchRefusal("Vibe's interpreter %q is not in an installation of its own", executable)
		}
		roots = append(roots, root)
		return nil
	}
	step := python
	for range 16 {
		target, err := os.Readlink(step)
		if err != nil {
			break // not a link: the program itself, added below
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(step), target)
		}
		step = filepath.Clean(target)
		if filepath.Dir(step) == filepath.Dir(python) {
			continue // `python` → `python3` inside the environment
		}
		if err := add(step); err != nil {
			return nil, err
		}
	}
	if home := pyvenvHome(filepath.Join(filepath.Dir(filepath.Dir(python)), "pyvenv.cfg")); home != "" && filepath.Base(home) == "bin" {
		// Where the environment says its Python is, which Python reads to
		// find its standard library.
		if err := add(filepath.Join(home, filepath.Base(resolved))); err != nil {
			return nil, err
		}
	}
	if err := add(resolved); err != nil {
		return nil, err
	}
	out := roots[:0]
	for _, root := range roots {
		if !oneOf(root, out...) {
			out = append(out, root)
		}
	}
	return out, nil
}

// holdsHome is whether the home directory is dir or lies in it, under any name:
// mounting dir would show the sandbox all of it. What cannot be resolved counts
// as holding it.
func holdsHome(dir string) bool {
	home, homeErr := filepath.EvalSymlinks(backupHome())
	dir, dirErr := filepath.EvalSymlinks(dir)
	return homeErr != nil || dirErr != nil || !filepath.IsAbs(home) || home == dir || geminiLaunchPathWithin(dir, home)
}

// pyvenvHome is the `home` line of a pyvenv.cfg: the directory of the Python
// the environment was made with.
func pyvenvHome(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	for lines := bufio.NewScanner(f); lines.Scan(); {
		if key, value, ok := strings.Cut(lines.Text(), "="); ok && strings.TrimSpace(key) == "home" {
			if value = strings.TrimSpace(value); filepath.IsAbs(value) {
				return filepath.Clean(value)
			}
		}
	}
	return ""
}
