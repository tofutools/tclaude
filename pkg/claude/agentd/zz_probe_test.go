package agentd_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// Temporary: repeats the flaky test beside the rest of the suite, then fails so
// that CI prints what it saw.
func TestZZProbeJobFollow(t *testing.T) {
	if os.Getenv("ZZ_CHILD") != "" {
		t.Skip()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 85*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	runs, fails := 0, 0
	for range 8 {
		wg.Go(func() {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFederation_JobsLiveFollowEncryptedReconnectDoesNotRerun$", "-test.v", "-test.count=9")
			cmd.Env = append(os.Environ(), "ZZ_CHILD=1")
			out, _ := cmd.CombinedOutput()
			mu.Lock()
			defer mu.Unlock()
			text := string(out)
			runs += strings.Count(text, "--- PASS") + strings.Count(text, "--- FAIL")
			fails += strings.Count(text, "--- FAIL")
			if i := strings.Index(text, "=== RUN"); i >= 0 && strings.Contains(text, "--- FAIL") {
				t.Logf("FAILED RUN:\n%s", text[i:])
			}
		})
	}
	wg.Wait()
	t.Fatalf("probe result, not a real failure: %d of %d runs failed", fails, runs)
}
