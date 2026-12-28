package agentd_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// TestMain governs the whole test binary, the inner tests of package agentd included.
func TestMain(m *testing.M) {
	if os.Getenv(agentd.SwipeTUIEnvForTest) != "" {
		agentd.RunSwipeTUIForTest()
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == confine.HelperMode { // a git of the daemon's, about to be confined
		fmt.Fprintln(os.Stderr, confine.RunHelper(os.Args[2:]))
		os.Exit(1)
	}
	flowtest.Main(m)
}

func TestMainIsolatesTmuxServer(t *testing.T) { flowtest.MainIsolatesTmuxServer(t) }

func TestMainIsolatesHome(t *testing.T) { flowtest.MainIsolatesHome(t) }

func TestMainReplacesAmbientTmuxBase(t *testing.T) { flowtest.MainReplacesAmbientTmuxBase(t) }
