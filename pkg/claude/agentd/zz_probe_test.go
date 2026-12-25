package agentd

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Temporary: reports what a process's first snapshot leaves running, then fails
// so that CI prints it. Run in a child, so no earlier test has used the catalog.
func TestZZProbeHomeWriter(t *testing.T) {
	if os.Getenv("ZZ_PROBE_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestZZProbeHomeWriter$", "-test.v")
		cmd.Env = append(os.Environ(), "ZZ_PROBE_CHILD=1")
		out, _ := cmd.CombinedOutput()
		t.Fatalf("probe result, not a real failure:\n%s", out)
	}
	setupTestDB(t)
	withDashboardAuth(t)
	for _, name := range []string{"opencode", "pi", "claude", "codex", "copilot", "gemini"} {
		p, err := exec.LookPath(name)
		t.Logf("LookPath %s = %q err=%v", name, p, err)
	}
	p, err := harness.OpenCodeExecutable()
	t.Logf("OpenCodeExecutable = %q err=%v", p, err)
	handleDashboardSnapshot(httptest.NewRecorder(), dashboardRequest(http.MethodGet, "/api/snapshot", ""))
	WaitForBackgroundForTest()
	end := time.Now()
	re := regexp.MustCompile(`created by (github.com/tofutools/tclaude\S+)[^\n]*\n\t(\S+)`)
	buf := make([]byte, 1<<22)
	for _, m := range re.FindAllStringSubmatch(string(buf[:runtime.Stack(buf, true)]), -1) {
		t.Logf("STILL RUNNING after the drain: %s %s", m[1], filepath.Base(m[2]))
	}
	time.Sleep(12 * time.Second)
	n := 0
	_ = filepath.WalkDir(os.Getenv("HOME"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && n < 25 {
			if i, e := d.Info(); e == nil && i.ModTime().After(end) {
				rel, _ := filepath.Rel(os.Getenv("HOME"), p)
				t.Logf("WRITTEN AFTER the drain: +%s %s", i.ModTime().Sub(end).Round(time.Millisecond), rel)
				n++
			}
		}
		return nil
	})
}
