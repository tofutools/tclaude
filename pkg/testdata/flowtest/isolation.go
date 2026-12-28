package flowtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/testhome"
)

// MainIsolatesTmuxServer checks that Main keeps tests away from the tmux server of whoever runs them.
func MainIsolatesTmuxServer(t *testing.T) {
	if TmuxBase == "" {
		t.Fatal("TestMain did not install a throwaway tmux base; tests can reach the operator's live server")
	}
	if got := os.Getenv("TMUX_TMPDIR"); got != TmuxBase {
		t.Fatalf("TMUX_TMPDIR = %q, want TestMain's throwaway base %q; tests can reach another tmux server", got, TmuxBase)
	}
	got, err := clcommon.TclaudeTmuxSocketDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(TmuxBase, fmt.Sprintf("tmux-%d", os.Getuid()))
	if got != want {
		t.Fatalf("tclaude tmux socket directory = %q, want isolated directory %q", got, want)
	}
}

// MainIsolatesHome checks that Main keeps tests out of the HOME of whoever runs them.
func MainIsolatesHome(t *testing.T) {
	if testhome.IsAccountHome(os.Getenv("HOME")) {
		t.Fatal("the tests have the HOME of the account that runs them")
	}
}

// MainReplacesAmbientTmuxBase checks that Main takes over no tmux folder from outside. It starts
// the test program again, for a test of the name TestMainReplacesAmbientTmuxBase that calls it.
func MainReplacesAmbientTmuxBase(t *testing.T) {
	const childEnv = "TCLAUDE_AGENTD_TEST_AMBIENT_BASE_CHILD"
	if ambient := os.Getenv(childEnv); ambient != "" {
		if TmuxBase == ambient || os.Getenv("TMUX_TMPDIR") == ambient {
			t.Fatalf("TestMain retained ambient tmux base %q; tests can reach that server", ambient)
		}
		return
	}

	for _, ambient := range []string{"/tmp", t.TempDir()} {
		ambient := ambient
		t.Run(filepath.Base(ambient), func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestMainReplacesAmbientTmuxBase$", "-test.count=1")
			cmd.Env = append(os.Environ(),
				childEnv+"="+ambient,
				"TMUX_TMPDIR="+ambient,
				// Regression for the discarded inheritance design: this private-looking
				// marker must not make an arbitrary live base trustworthy.
				"TCLAUDE_AGENTD_TEST_TMUX_BASE="+ambient,
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("child with ambient tmux base %q failed: %v\n%s", ambient, err, out)
			}
		})
	}
}
