package jstest

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	// The dashboard package embeds the production dashboard tree. Keeping it
	// in this test binary's dependency graph makes dashboard contents part of
	// the build ID, so Go's test cache is invalidated by content, not only file
	// metadata — and PR CI selects this package when, and only when, those
	// contents change.
	_ "github.com/tofutools/tclaude/pkg/claude/agentd/dashboard"
)

// nodeTestInputs makes every suite, harness module, JSON fixture or baseline,
// and nested vendor runtime part of the test binary's content-addressed build
// ID, so a change to any of them alone still reruns the suites.
//
//go:embed *.mjs *.cjs *.json third_party
var nodeTestInputs embed.FS

// Dashboard pure-module and Preact component suites run with Node's
// built-in test runner. Preact suites use the committed test-only LinkeDOM
// runtime and exact dashboard modules, with no node_modules or install step.
// Keeping this wrapper in its own Go package lets the standard `go test ./...`
// scheduler overlap the JS suite with agentd's serial flow tests.
//
// Node availability:
//   - In CI the Test job runs actions/setup-node, so node is guaranteed.
//     A missing node there is a real failure; CI must not pass without running
//     the JS suites.
//   - Locally a node-less contributor skips this test, so they are not blocked.
func TestDashboardJS(t *testing.T) {
	ci := os.Getenv("CI") != ""
	nodeCacheKey := os.Getenv("TCLAUDE_NODE_TEST_CACHE_KEY")
	recordNodeInputs(t)

	node, err := exec.LookPath("node")
	if err != nil {
		if ci {
			t.Fatal("node not on PATH in CI — JS unit tests did not run " +
				"(the Test job is expected to run actions/setup-node)")
		}
		t.Skip("node not on PATH — skipping JS unit tests (install node to run them)")
	}
	if ci && nodeCacheKey == "" {
		t.Fatal("TCLAUDE_NODE_TEST_CACHE_KEY is empty in CI — the external Node runtime " +
			"must participate in Go's test-cache key")
	}
	if version, versionErr := exec.Command(node, "--version").Output(); versionErr == nil {
		t.Logf("Node runtime: %s (%s)", node, bytes.TrimSpace(version))
	}

	// go test runs with this package directory as the working directory. Pass
	// every suite explicitly because Node does not treat a bare directory as a
	// positional test path.
	files, err := filepath.Glob("*.test.mjs")
	if err != nil {
		t.Fatalf("globbing *.test.mjs: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no *.test.mjs files found")
	}
	files, err = suitePart(files, os.Getenv("TCLAUDE_JS_TEST_PART"))
	if err != nil {
		t.Fatal(err)
	}
	// Node runs one process per suite file, so serial execution pays a
	// full runtime start + module import per file (~90s across the whole
	// suite). Default to fanning files out across the spare cores, leaving
	// two for the Go packages (agentd's serial flow tests in particular)
	// that `go test -p` overlaps with this one. When this package has a
	// runner to itself — CI's jstest shard — that reservation would leave
	// the 3-core macOS runner effectively serial, so the shard overrides
	// with the full core count via TCLAUDE_JS_TEST_CONCURRENCY. Validated
	// here, before the flag-support probe, so a malformed value fails even
	// on a Node without --test-concurrency.
	concurrency := max(1, runtime.NumCPU()-2)
	if env := os.Getenv("TCLAUDE_JS_TEST_CONCURRENCY"); env != "" {
		parsed, parseErr := strconv.Atoi(env)
		if parseErr != nil || parsed < 1 {
			t.Fatalf("invalid TCLAUDE_JS_TEST_CONCURRENCY %q (want a positive integer)", env)
		}
		concurrency = parsed
	}
	args := []string{"--test"}
	help, helpErr := exec.Command(node, "--help").Output()
	if helpErr == nil && bytes.Contains(help, []byte("--test-concurrency")) {
		args = append(args, fmt.Sprintf("--test-concurrency=%d", concurrency))
	}
	// A test that fails midway can skip its own cleanup and leave a handle (a
	// timer, an open terminal) keeping its file's process alive. Without
	// force-exit that file never ends, the run sits idle under the memory
	// guard until go test's package timeout, and the buffered output that
	// names the failure is lost. With it, the file exits once its tests are
	// done and the failure is reported.
	if helpErr == nil && bytes.Contains(help, []byte("--test-force-exit")) {
		args = append(args, "--test-force-exit")
	}
	// CI's jstest shard asks for each suite file's wall time
	// (file-timings-reporter.mjs) and prints the slowest. A passing go test
	// keeps Node's output to itself, so the times go to a file the step
	// reads, next to the usual spec output on stdout.
	if timings := os.Getenv("TCLAUDE_JS_TEST_TIMINGS"); timings != "" {
		args = append(args,
			"--test-reporter=spec", "--test-reporter-destination=stdout",
			"--test-reporter=./file-timings-reporter.mjs", "--test-reporter-destination="+timings)
	}
	args = append(args, files...)
	// Read before the run starts: an invalid limit fails the test here, rather
	// than leaving node --test running behind a t.Fatalf.
	limitKB := suiteMemoryLimitKB(t)
	var output bytes.Buffer
	cmd := exec.Command(node, args...)
	// See no-compile-cache.mjs; this spares each suite the restart there.
	cmd.Env = append(os.Environ(), "NODE_DISABLE_COMPILE_CACHE=1")
	cmd.Stdout = &output
	cmd.Stderr = &output
	err = cmd.Start()
	if err == nil {
		stopGuard := guardSuiteMemory(cmd.Process.Pid, limitKB)
		err = cmd.Wait()
		for _, suite := range stopGuard() {
			t.Errorf("killed %s: it passed the per-suite memory limit (TCLAUDE_JS_TEST_SUITE_MAX_MB)", suite)
		}
	}
	out := output.Bytes()
	if err != nil {
		// A non-zero Node exit means the suite ran and failed. Preserve its output
		// so CI failures identify the actual assertion instead of looking like an
		// unavailable runtime.
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			t.Fatalf("dashboard JS unit tests failed: %v\n%s", err, out)
		}
		if ci {
			t.Fatal("node not runnable in CI — JS unit tests did not run "+
				"(the Test job is expected to run actions/setup-node)", err)
		}
		t.Skip("unable to run node — skipping JS unit tests (install node to run them)", err)
	}
	t.Logf("node %v:\n%s", args, out)
}

// suiteMemoryLimitKB is the resident size past which a suite is killed. The
// largest suites stay under 1 GB; one that allocates without bound would
// otherwise take the whole machine.
func suiteMemoryLimitKB(t *testing.T) int64 {
	t.Helper()
	mb := int64(3072)
	if env := os.Getenv("TCLAUDE_JS_TEST_SUITE_MAX_MB"); env != "" {
		parsed, err := strconv.ParseInt(env, 10, 64)
		if err != nil || parsed < 1 {
			t.Fatalf("invalid TCLAUDE_JS_TEST_SUITE_MAX_MB %q (want a positive integer)", env)
		}
		mb = parsed
	}
	return mb * 1024
}

// recordNodeInputs hashes the runtime input set for diagnostics. nodeTestInputs
// and the dashboard import above make those bytes content-addressed build inputs;
// the direct dashboard reads also expose their paths in Go's test-cache trace.
func recordNodeInputs(t *testing.T) {
	t.Helper()

	hash := sha256.New()
	fileCount := 0
	recordData := func(path string, data []byte) {
		_, _ = hash.Write([]byte(path))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(data)
		fileCount++
	}
	recordFile := func(path string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		recordData(path, data)
		return nil
	}
	recordTree := func(root string) error {
		return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			return recordFile(path)
		})
	}

	if err := recordTree("../dashboard"); err != nil {
		t.Fatalf("recording dashboard test inputs: %v", err)
	}
	if err := fs.WalkDir(nodeTestInputs, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, err := nodeTestInputs.ReadFile(path)
		if err != nil {
			return err
		}
		recordData(path, data)
		return nil
	}); err != nil {
		t.Fatalf("recording embedded Node test inputs: %v", err)
	}
	if fileCount == 0 {
		t.Fatal("no Node test inputs found")
	}
	t.Logf("Node test inputs: %d files, sha256 %x", fileCount, hash.Sum(nil))
}
