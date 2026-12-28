package taskboard_test

import (
	"testing"

	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// TestMain governs the whole test binary, the inner tests of package taskboard included.
func TestMain(m *testing.M) { flowtest.Main(m) }

func TestMainIsolatesTmuxServer(t *testing.T) { flowtest.MainIsolatesTmuxServer(t) }

func TestMainIsolatesHome(t *testing.T) { flowtest.MainIsolatesHome(t) }

func TestMainReplacesAmbientTmuxBase(t *testing.T) { flowtest.MainReplacesAmbientTmuxBase(t) }
