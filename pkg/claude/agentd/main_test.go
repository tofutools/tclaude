package agentd_test

import (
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
	confine.Main(os.Args) // a git of the daemon's, about to be confined
	flowtest.Main(m)
}

func TestMainIsolatesTmuxServer(t *testing.T) { flowtest.MainIsolatesTmuxServer(t) }

func TestMainIsolatesHome(t *testing.T) { flowtest.MainIsolatesHome(t) }

func TestMainReplacesAmbientTmuxBase(t *testing.T) { flowtest.MainReplacesAmbientTmuxBase(t) }
